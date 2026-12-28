package release

import (
	"errors"
	"io/fs"
	"reflect"
	"strings"
	"testing"

	"github.com/pedromvgomes/toleo/internal/git/gittest"
	"github.com/pedromvgomes/toleo/internal/language"
	"github.com/pedromvgomes/toleo/internal/language/languagetest"
	"github.com/pedromvgomes/toleo/internal/output"
	"github.com/pedromvgomes/toleo/internal/planfile"
)

// stubSession is a session whose Pin and Seal each return what the test sets.
type stubSession struct {
	pin       []language.Change
	pinErr    error
	seal      []language.Change
	sealErr   error
	sealed    [][]language.Unit
	snapshots bool
}

func (s *stubSession) Pin(fs.FS) ([]language.Change, error) { return s.pin, s.pinErr }

func (s *stubSession) Seal(level []language.Unit, tree language.Tree) ([]language.Change, error) {
	s.sealed = append(s.sealed, level)
	if s.snapshots {
		if _, err := tree.Snapshot(s.seal, []string{level[0].Dir}); err != nil {
			return nil, err
		}
	}
	return s.seal, s.sealErr
}

// stubLang is the stub language with a session of the test's own.
type stubLang struct {
	languagetest.Stub
	session    *stubSession
	prepareErr error
}

func (l stubLang) Prepare(language.PrepareRequest) (language.Session, error) {
	return l.session, l.prepareErr
}

// stubRelease is the release of libs/a, libs/b, libs/c and a stub module that sits at the
// level of libs/b.
func stubRelease(t *testing.T) (*gittest.Repo, Prepared) {
	t.Helper()
	r := releaseRepo(t)
	r.Write(".toleo.yaml", writeConfig+"  - path: stubs/s\n    language: stub\n    tag_prefix: stubs/s/\n")
	r.Write("stubs/s/README.md", "stub\n")
	r.Commit("chore: add the stub", ".")
	base := releases()
	stub := Release{Dir: "stubs/s", Module: "stubs/s", Previous: "v0.1.0", Version: "v0.2.0", Level: 1,
		Reason: planfile.ReasonChanged, Notes: "## v0.2.0 - 2026-12-01\n\n- stub\n"}
	return r, preparedAt(t, r, []Release{base[0], base[1], stub, base[2]})
}

func TestWriteSealsEachLevelOfEveryLanguageAndKeepsTheirChanges(t *testing.T) {
	session := &stubSession{
		pin:       []language.Change{{File: "stubs/s/manifest", After: []byte("pinned\n")}},
		seal:      []language.Change{{File: "stubs/s/lock", After: []byte("sealed\n")}},
		snapshots: true,
	}
	languagetest.Use(t, stubLang{session: session})
	r, p := stubRelease(t)
	w := newTestWriter(r, nil, nil, output.Real{})
	if err := w.Write(p); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, r, "stubs/s/manifest"); got != "pinned\n" {
		t.Errorf("manifest = %q", got)
	}
	if got := readFile(t, r, "stubs/s/lock"); got != "sealed\n" {
		t.Errorf("lock = %q", got)
	}
	if len(session.sealed) != 1 || session.sealed[0][0].Dir != "stubs/s" || session.sealed[0][0].Level != 1 {
		t.Errorf("sealed = %+v, want the stub's level alone", session.sealed)
	}
	// The stub's lock was committed before the Go levels took their snapshots.
	if got := readFile(t, r, "libs/c/go.sum"); !strings.Contains(got, "example.com/b v0.2.0 h1:") {
		t.Errorf("libs/c/go.sum = %q", got)
	}
}

func TestSealPassesEachLevelWholeAndInOrder(t *testing.T) {
	a, b, c := language.Unit{Dir: "a"}, language.Unit{Dir: "b"}, language.Unit{Dir: "c", Level: 1}
	session := &stubSession{}
	if err := (preparation{session: session, units: []language.Unit{a, b, c}}).seal(&staging{}, nil); err != nil {
		t.Fatal(err)
	}
	if want := [][]language.Unit{{a, b}, {c}}; !reflect.DeepEqual(session.sealed, want) {
		t.Errorf("sealed = %+v, want %+v", session.sealed, want)
	}
}

func TestWriteFailsWhenALanguageHasNoStages(t *testing.T) {
	languagetest.Use(t, stubLang{session: &stubSession{}})
	r, p := stubRelease(t)
	language.UnregisterStages(languagetest.StubName)
	err := newTestWriter(r, nil, nil, output.Real{}).Write(p)
	if err == nil || !strings.Contains(err.Error(), `no stages registered for language "stub"`) {
		t.Errorf("err = %v", err)
	}
	assertUntouched(t, r)
}

func TestWriteFailsWhenAStageFails(t *testing.T) {
	boom := errors.New("boom")
	tests := map[string]struct {
		lang stubLang
		want string
	}{
		"prepare":  {stubLang{session: &stubSession{}, prepareErr: boom}, "boom"},
		"pin":      {stubLang{session: &stubSession{pinErr: boom}}, "boom"},
		"seal":     {stubLang{session: &stubSession{sealErr: boom}}, "boom"},
		"snapshot": {stubLang{session: &stubSession{snapshots: true}}, "git"},
		"a pin that leaves a manifest the workspace cannot load": {
			stubLang{session: &stubSession{pin: []language.Change{{File: "libs/a/go.mod", After: []byte("not a go.mod")}}}}, "libs/a",
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			languagetest.Use(t, tt.lang)
			r, p := stubRelease(t)
			fail := func(string) bool { return false }
			if name == "snapshot" {
				fail = func(cmd string) bool { return strings.HasPrefix(cmd, "write-tree") }
			}
			err := newTestWriter(r, fail, nil, output.Real{}).Write(p)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %v, want it to contain %q", err, tt.want)
			}
			assertUntouched(t, r)
		})
	}
}

func TestWriteFailsWhenTheFinalCommitFails(t *testing.T) {
	languagetest.Use(t, stubLang{session: &stubSession{}})
	r, p := stubRelease(t)
	// One commit for each level of the Go modules, then the commit the tree hashes are read from.
	commits := 0
	fail := func(cmd string) bool {
		if strings.HasPrefix(cmd, "write-tree") {
			commits++
			return commits == 4
		}
		return false
	}
	err := newTestWriter(r, fail, nil, output.Real{}).Write(p)
	if err == nil || !strings.Contains(err.Error(), "write-tree") {
		t.Errorf("err = %v", err)
	}
	assertUntouched(t, r)
}

func TestWriteReportsTheViolationsOfEveryLanguage(t *testing.T) {
	languagetest.Use(t, stubLang{session: &stubSession{}})
	r, p := stubRelease(t)
	r.Write("libs/b/go.mod", "module example.com/b\n\ngo 1.22\n\nrequire example.com/a v0.1.0\n\nreplace example.com/a => ../a\n")
	r.Commit("fix: replace", ".")
	p = preparedAt(t, r, p.Result.Releases)
	err := newTestWriter(r, nil, nil, output.Real{}).Write(p)
	var ge *GuardError
	if !errors.As(err, &ge) || len(ge.Violations) == 0 {
		t.Fatalf("err = %v, want a GuardError", err)
	}
}
