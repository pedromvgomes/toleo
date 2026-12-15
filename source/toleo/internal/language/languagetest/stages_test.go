package languagetest

import (
	"context"
	"errors"
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/pedromvgomes/toleo/internal/language"
)

// scriptedStages is a set of stages whose behaviour each test sets. A stage
// without a script does nothing.
type scriptedStages struct {
	prepare func(language.PrepareRequest) (language.Session, error)
	pin     func(staged fs.FS, calls int) ([]language.Change, error)
	seal    func(level []language.Unit, tree language.Tree) ([]language.Change, error)
	resolve func(language.ResolveRequest) ([]language.EnvVar, error)
	verify  func(language.VerifyRequest) ([]language.Verified, error)
	check   func(language.CheckRequest) []language.Violation
	calls   *int
}

func (s scriptedStages) Prepare(req language.PrepareRequest) (language.Session, error) {
	if s.prepare != nil {
		return s.prepare(req)
	}
	return scriptedSession{s}, nil
}

func (s scriptedStages) Resolve(req language.ResolveRequest) ([]language.EnvVar, error) {
	if s.resolve != nil {
		return s.resolve(req)
	}
	return nil, nil
}

func (s scriptedStages) Verify(_ context.Context, req language.VerifyRequest) ([]language.Verified, error) {
	if s.verify != nil {
		return s.verify(req)
	}
	return nil, nil
}

func (s scriptedStages) Check(req language.CheckRequest) []language.Violation {
	if s.check != nil {
		return s.check(req)
	}
	return nil
}

type scriptedSession struct{ s scriptedStages }

func (ss scriptedSession) Pin(staged fs.FS) ([]language.Change, error) {
	if ss.s.pin != nil {
		*ss.s.calls++
		return ss.s.pin(staged, *ss.s.calls)
	}
	return nil, nil
}

func (ss scriptedSession) Seal(level []language.Unit, tree language.Tree) ([]language.Change, error) {
	if ss.s.seal != nil {
		return ss.s.seal(level, tree)
	}
	return nil, nil
}

// stageFailures runs RunStages on the fixture and returns what it reported.
func stageFailures(f StagesFixture) []string {
	r := &recorder{}
	done := make(chan struct{})
	go func() {
		defer close(done)
		RunStages(r, f)
	}()
	<-done
	return r.failures
}

func newStages() scriptedStages { return scriptedStages{calls: new(int)} }

func fixtureOf(s scriptedStages) StagesFixture {
	return StagesFixture{Stages: s, FS: fstest.MapFS{}, Unserved: language.Unit{Dir: "x", Distribution: "bogus"}}
}

func TestRunStagesPassesTheStub(t *testing.T) {
	f := StagesFixture{Stages: Stub{}, FS: fstest.MapFS{}, Unserved: language.Unit{Dir: "x", Distribution: "bogus"}}
	if got := stageFailures(f); len(got) != 0 {
		t.Errorf("failures = %v", got)
	}
}

func TestRunStagesReportsEachBreachOfTheContract(t *testing.T) {
	boom := errors.New("boom")
	change := []language.Change{{File: "f", After: []byte("x")}}
	tests := []struct {
		name  string
		build func(*scriptedStages)
		want  string
	}{
		{"prepare of nothing fails", func(s *scriptedStages) {
			s.prepare = func(language.PrepareRequest) (language.Session, error) { return nil, boom }
		}, "Prepare of nothing: boom"},
		{"pin of nothing changes something", func(s *scriptedStages) {
			s.pin = func(fs.FS, int) ([]language.Change, error) { return change, nil }
		}, "Pin of nothing"},
		{"seal of an empty level changes something", func(s *scriptedStages) {
			s.seal = func([]language.Unit, language.Tree) ([]language.Change, error) { return change, nil }
		}, "Seal of an empty level"},
		{"second prepare fails", func(s *scriptedStages) {
			n := 0
			s.prepare = func(language.PrepareRequest) (language.Session, error) {
				if n++; n == 2 {
					return nil, boom
				}
				return scriptedSession{*s}, nil
			}
		}, "Prepare: boom"},
		{"pin fails", func(s *scriptedStages) {
			s.pin = func(_ fs.FS, calls int) ([]language.Change, error) {
				if calls == 2 {
					return nil, boom
				}
				return nil, nil
			}
		}, "Pin: boom"},
		{"pin is not idempotent", func(s *scriptedStages) {
			s.pin = func(_ fs.FS, calls int) ([]language.Change, error) {
				if calls == 2 || calls == 3 {
					return change, nil
				}
				return nil, nil
			}
		}, "Pin of a pinned tree"},
		{"prepare of an unserved distribution fails", func(s *scriptedStages) {
			n := 0
			s.prepare = func(language.PrepareRequest) (language.Session, error) {
				if n++; n == 3 {
					return nil, boom
				}
				return scriptedSession{*s}, nil
			}
		}, "Prepare of an unserved distribution: boom"},
		{"pin changes an unserved distribution", func(s *scriptedStages) {
			s.pin = func(_ fs.FS, calls int) ([]language.Change, error) {
				if calls == 4 {
					return change, nil
				}
				return nil, nil
			}
		}, "Pin of an unserved distribution"},
		{"seal changes an unserved distribution", func(s *scriptedStages) {
			s.seal = func(level []language.Unit, _ language.Tree) ([]language.Change, error) {
				if len(level) > 0 {
					return change, nil
				}
				return nil, nil
			}
		}, "Seal of an unserved distribution"},
		{"resolve serves an unserved distribution", func(s *scriptedStages) {
			s.resolve = func(req language.ResolveRequest) ([]language.EnvVar, error) {
				req.Serve(language.Served{}, "")
				return nil, nil
			}
		}, "Resolve of an unserved distribution"},
		{"check judges an unserved distribution", func(s *scriptedStages) {
			s.check = func(language.CheckRequest) []language.Violation { return []language.Violation{{ID: "x"}} }
		}, "Check of an unserved distribution"},
		{"verify verifies an unserved distribution", func(s *scriptedStages) {
			s.verify = func(req language.VerifyRequest) ([]language.Verified, error) {
				return []language.Verified{{Tag: "v1.0.0"}}, nil
			}
		}, "Verify of an unserved distribution"},
		{"verify of nothing fails", func(s *scriptedStages) {
			s.verify = func(req language.VerifyRequest) ([]language.Verified, error) {
				if len(req.Targets) == 0 {
					return nil, boom
				}
				return nil, nil
			}
		}, "Verify of nothing"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s := newStages()
			tt.build(&s)
			got := stageFailures(fixtureOf(s))
			if len(got) == 0 || !strings.HasPrefix(got[0], tt.want) {
				t.Errorf("failures = %v, want the first to start %q", got, tt.want)
			}
		})
	}
}

func TestNoTreeRefusesToSnapshot(t *testing.T) {
	if _, err := (noTree{}).Snapshot(nil, nil); !errors.Is(err, errTreeUsed) {
		t.Errorf("err = %v", err)
	}
}

func TestTidyRunnerAcceptsOnlyGoModTidy(t *testing.T) {
	if _, err := TidyRunner(t.Context(), language.Cmd{Args: []string{"mod", "tidy"}}); err != nil {
		t.Errorf("go mod tidy: %v", err)
	}
	if _, err := TidyRunner(t.Context(), language.Cmd{Args: []string{"build"}}); err == nil {
		t.Error("go build succeeded")
	}
}
