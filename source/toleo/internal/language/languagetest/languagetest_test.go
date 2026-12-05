package languagetest

import (
	"errors"
	"fmt"
	"io/fs"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/language"
)

// recorder is a testing.TB that records failures instead of failing the test
// that runs the suite.
type recorder struct {
	testing.TB
	failures []string
	helpers  int
	cleanups []func()
}

func (r *recorder) Helper() { r.helpers++ }

func (r *recorder) Cleanup(f func()) { r.cleanups = append(r.cleanups, f) }

func (r *recorder) Errorf(format string, args ...any) {
	r.failures = append(r.failures, fmt.Sprintf(format, args...))
}

func (r *recorder) Fatalf(format string, args ...any) {
	r.Errorf(format, args...)
	runtime.Goexit()
}

// record runs Run on the fixture and returns the recorder it ran on.
func record(f Fixture) *recorder {
	r := &recorder{}
	done := make(chan struct{})
	go func() {
		defer close(done)
		Run(r, f)
	}()
	<-done
	return r
}

// failures runs Run on the fixture and returns what it reported.
func failures(f Fixture) []string { return record(f).failures }

// scripted is a loader whose behaviour each test sets.
type scripted struct {
	name   string
	dist   config.DistributionSet
	load   func(call int) (language.Loaded, error)
	called *int
}

func (s scripted) Name() string                          { return s.name }
func (s scripted) Distributions() config.DistributionSet { return s.dist }
func (s scripted) Load(fs.FS, config.Module) (language.Loaded, error) {
	*s.called++
	return s.load(*s.called)
}

func newScripted(load func(call int) (language.Loaded, error)) scripted {
	return scripted{name: config.LanguageGo, dist: config.Distributions[config.LanguageGo], load: load, called: new(int)}
}

func TestRunPassesAConformingLoader(t *testing.T) {
	l := newScripted(func(int) (language.Loaded, error) {
		return language.Loaded{Requires: []language.Require{{Name: "x"}}}, nil
	})
	if got := failures(Fixture{Loader: l, Requires: []string{"x"}}); len(got) != 0 {
		t.Errorf("failures = %v", got)
	}
	withTool := newScripted(func(int) (language.Loaded, error) {
		return language.Loaded{Toolchain: &language.Toolchain{Name: "go", Version: "1.22"}}, nil
	})
	if got := failures(Fixture{Loader: withTool, Toolchain: &language.Toolchain{Name: "go", Version: "1.22"}}); len(got) != 0 {
		t.Errorf("failures = %v", got)
	}
	none := newScripted(func(int) (language.Loaded, error) { return language.Loaded{}, nil })
	if got := failures(Fixture{Loader: none}); len(got) != 0 {
		t.Errorf("failures = %v", got)
	}
}

func TestRunReportsEachBreachOfTheContract(t *testing.T) {
	boom := errors.New("boom")
	tests := []struct {
		name string
		l    scripted
		f    Fixture
		want string
	}{
		{"first load fails", newScripted(func(int) (language.Loaded, error) { return language.Loaded{}, boom }), Fixture{}, "Load: boom"},
		{"second load fails", newScripted(func(call int) (language.Loaded, error) {
			if call == 2 {
				return language.Loaded{}, boom
			}
			return language.Loaded{}, nil
		}), Fixture{}, "second Load: boom"},
		{"Load is not deterministic", newScripted(func(call int) (language.Loaded, error) {
			return language.Loaded{Name: fmt.Sprint(call)}, nil
		}), Fixture{}, "Load is not deterministic"},
		{"requirements differ", newScripted(func(int) (language.Loaded, error) { return language.Loaded{}, nil }), Fixture{Requires: []string{"x"}}, "Load names requirements"},
		{"toolchain differs", newScripted(func(int) (language.Loaded, error) {
			return language.Loaded{Toolchain: &language.Toolchain{Name: "go", Version: "1.22"}}, nil
		}), Fixture{}, "Load reports toolchain"},
		{"toolchain has no name", newScripted(func(int) (language.Loaded, error) {
			return language.Loaded{Toolchain: &language.Toolchain{Version: "1.22"}}, nil
		}), Fixture{Toolchain: &language.Toolchain{Version: "1.22"}}, "Load reports a toolchain without a name"},
		{"distributions differ", func() scripted {
			l := newScripted(func(int) (language.Loaded, error) { return language.Loaded{}, nil })
			l.dist = config.DistributionSet{Default: config.DistributionTag}
			return l
		}(), Fixture{}, "Distributions()"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.f.Loader = tt.l
			got := failures(tt.f)
			if len(got) != 1 || !strings.HasPrefix(got[0], tt.want) {
				t.Errorf("failures = %v, want exactly one, starting %q", got, tt.want)
			}
		})
	}
}

func TestRunAndUseMarkThemselvesAsHelpers(t *testing.T) {
	l := newScripted(func(int) (language.Loaded, error) { return language.Loaded{}, nil })
	if r := record(Fixture{Loader: l}); r.helpers == 0 {
		t.Error("Run did not mark itself as a helper")
	}
	r := &recorder{}
	Use(r, Stub{})
	for _, f := range r.cleanups {
		f()
	}
	if r.helpers == 0 {
		t.Error("Use did not mark itself as a helper")
	}
}

func TestUseRegistersForOneTestAndRestores(t *testing.T) {
	original := Stub{Requires: []string{"original"}}
	language.RegisterLoader(original)
	t.Cleanup(func() { language.UnregisterLoader(StubName) })

	t.Run("replaces", func(t *testing.T) {
		Use(t, Stub{Requires: []string{"replacement"}})
		l, _ := language.LoaderFor(StubName)
		if got, _ := l.Load(nil, config.Module{}); got.Requires[0].Name != "replacement" {
			t.Errorf("registered loader = %+v", got)
		}
	})
	l, ok := language.LoaderFor(StubName)
	if !ok {
		t.Fatal("the original loader was not restored")
	}
	if got, _ := l.Load(nil, config.Module{}); got.Requires[0].Name != "original" {
		t.Errorf("restored loader = %+v", got)
	}

	language.UnregisterLoader(StubName)
	t.Run("adds", func(t *testing.T) {
		Use(t, Stub{})
		if _, ok := language.LoaderFor(StubName); !ok {
			t.Error("loader not registered")
		}
	})
	if _, ok := language.LoaderFor(StubName); ok {
		t.Error("loader still registered after the test")
	}
}

func TestUseListsAnUnlistedLanguageForTheTest(t *testing.T) {
	t.Run("stub", func(t *testing.T) {
		Use(t, Stub{})
		if got, ok := config.Distributions[StubName]; !ok || got.Default != config.DistributionTag {
			t.Errorf("Distributions[%q] = %+v, %v", StubName, got, ok)
		}
	})
	if _, ok := config.Distributions[StubName]; ok {
		t.Error("the stub's distributions outlive the test")
	}
	t.Run("listed language", func(t *testing.T) {
		before := config.Distributions[config.LanguageGo]
		Use(t, scripted{name: config.LanguageGo, called: new(int)})
		if got := config.Distributions[config.LanguageGo]; !reflect.DeepEqual(got, before) {
			t.Errorf("Distributions[go] = %+v, want it untouched", got)
		}
	})
}

func TestStubHasNoManifestAndPinsNoMajor(t *testing.T) {
	s := Stub{Requires: []string{"b"}}
	got, err := s.Load(fstest.MapFS{}, config.Module{Path: "libs/a"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "libs/a" || got.Major != 0 || got.ManifestPath != "" ||
		got.Distribution != config.DistributionTag || len(got.Requires) != 1 || got.Requires[0].Name != "b" {
		t.Errorf("got %+v", got)
	}
	if s.Name() != StubName || s.Distributions().Default != config.DistributionTag {
		t.Errorf("name %q, distributions %+v", s.Name(), s.Distributions())
	}
}

func TestUseRegistersStagesForOneTestAndRestores(t *testing.T) {
	t.Cleanup(func() { language.UnregisterStages(StubName) })
	t.Run("adds", func(t *testing.T) {
		Use(t, Stub{})
		if _, ok := language.StagesFor(StubName); !ok {
			t.Error("stages not registered")
		}
	})
	if _, ok := language.StagesFor(StubName); ok {
		t.Error("stages still registered after the test")
	}
	original := Stub{Requires: []string{"original"}}
	language.RegisterStages(StubName, original)
	t.Run("replaces", func(t *testing.T) {
		Use(t, Stub{Requires: []string{"replacement"}})
	})
	if got, ok := language.StagesFor(StubName); !ok || got.(Stub).Requires[0] != "original" {
		t.Errorf("stages = %v, %v; want the original restored", got, ok)
	}
}
