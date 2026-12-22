package golang

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/language"
	"github.com/pedromvgomes/toleo/internal/language/languagetest"
)

// noEnv is an environment that sets nothing.
func noEnv(string) string { return "" }

func prepare(t *testing.T, fsys fs.FS, cfg config.Config, us []language.Unit) language.Session {
	t.Helper()
	s, err := Stages{}.Prepare(language.PrepareRequest{FS: fsys, Config: cfg, Units: us, Run: languagetest.TidyRunner, Getenv: noEnv})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestPinSetsTheRequiresOfReleasingModulesToTheirPlannedVersions(t *testing.T) {
	fsys := tree()
	changes, err := prepare(t, fsys, treeConfig(), units()).Pin(fsys)
	if err != nil {
		t.Fatal(err)
	}
	if len(changes) != 2 || changes[0].File != "b/go.mod" || changes[1].File != "c/go.mod" {
		t.Fatalf("changes = %+v, want b/go.mod and c/go.mod", changes)
	}
	if !strings.Contains(string(changes[0].After), "example.com/a v0.2.0") || string(changes[0].Before) != string(fsys["b/go.mod"].Data) {
		t.Errorf("b/go.mod change = %+v", changes[0])
	}
	if got := string(changes[1].After); !strings.Contains(got, "example.com/a v0.2.0") || !strings.Contains(got, "example.com/b v0.2.0") {
		t.Errorf("c/go.mod after = %q", got)
	}
}

// pinWork pins units over a tree holding the go.work content (absent when nil) with tracked
// reporting whether go.work is tracked, and returns the change to go.work, nil when there is none.
func pinWork(t *testing.T, work []byte, tracked func(string) bool, us []language.Unit) (*language.Change, error) {
	t.Helper()
	fsys := tree()
	if work != nil {
		fsys["go.work"] = &fstest.MapFile{Data: work}
	}
	s, err := Stages{}.Prepare(language.PrepareRequest{FS: fsys, Config: treeConfig(), Units: us, Run: languagetest.TidyRunner, Getenv: noEnv, Tracked: tracked})
	if err != nil {
		t.Fatal(err)
	}
	changes, err := s.Pin(fsys)
	if err != nil {
		return nil, err
	}
	for i := range changes {
		if changes[i].File == "go.work" {
			return &changes[i], nil
		}
	}
	return nil, nil
}

func trackedWork(p string) bool { return p == "go.work" }

const workFile = "go 1.26\n\nuse (\n\t./a\n\t./b\n\t./c\n)\n"

func TestPinAddsVersionedReplacesToATrackedGoWork(t *testing.T) {
	c, err := pinWork(t, []byte(workFile), trackedWork, units())
	if err != nil || c == nil {
		t.Fatalf("change = %v, err = %v", c, err)
	}
	if string(c.Before) != workFile {
		t.Errorf("before = %q", c.Before)
	}
	for _, d := range []string{"a", "b", "c"} {
		if want := "example.com/" + d + " v0.2.0 => ./" + d; !strings.Contains(string(c.After), want) {
			t.Errorf("after = %q, want %q", c.After, want)
		}
	}
}

func TestPinLeavesAGoWorkThatHoldsTheReplacesAlone(t *testing.T) {
	c, err := pinWork(t, []byte(workFile), trackedWork, units())
	if err != nil || c == nil {
		t.Fatalf("change = %v, err = %v", c, err)
	}
	if again, err := pinWork(t, c.After, trackedWork, units()); err != nil || again != nil {
		t.Errorf("change = %v, err = %v, want none", again, err)
	}
}

func TestPinLeavesAGoWorkThatIsNotTrackedAlone(t *testing.T) {
	for name, tracked := range map[string]func(string) bool{"nil": nil, "untracked": func(string) bool { return false }} {
		if c, err := pinWork(t, []byte(workFile), tracked, units()); err != nil || c != nil {
			t.Errorf("%s: change = %v, err = %v, want none", name, c, err)
		}
	}
}

func TestPinLeavesAnAbsentGoWorkAlone(t *testing.T) {
	if c, err := pinWork(t, nil, trackedWork, units()); err != nil || c != nil {
		t.Errorf("change = %v, err = %v, want none", c, err)
	}
}

func TestPinSkipsAModuleDistributedAsAssetsInGoWork(t *testing.T) {
	us := units()
	us[0].Distribution = config.DistributionAssets
	c, err := pinWork(t, []byte(workFile), trackedWork, us)
	if err != nil || c == nil {
		t.Fatalf("change = %v, err = %v", c, err)
	}
	if strings.Contains(string(c.After), "example.com/a v0.2.0") || !strings.Contains(string(c.After), "example.com/b v0.2.0 => ./b") {
		t.Errorf("after = %q", c.After)
	}
}

func TestPinFailsOnAGoWorkItCannotParse(t *testing.T) {
	if _, err := pinWork(t, []byte("use (\n"), trackedWork, units()); err == nil || !strings.Contains(err.Error(), "go.work") {
		t.Errorf("err = %v", err)
	}
}

func TestPinFailsWhenGoWorkCannotBeRead(t *testing.T) {
	fsys := tree()
	fsys["go.work/x"] = &fstest.MapFile{}
	s := prepare(t, fsys, treeConfig(), units()).(*session)
	s.tracked = trackedWork
	if _, err := s.Pin(fsys); err == nil {
		t.Error("want an error")
	}
}

func TestPinFailsWhenTheStagedTreeCannotBeLoaded(t *testing.T) {
	_, err := prepare(t, tree(), treeConfig(), units()).Pin(fstest.MapFS{})
	if err == nil || !strings.Contains(err.Error(), "go.mod not found") {
		t.Errorf("err = %v", err)
	}
}

func TestPinFailsWhenAReleasingGoModCannotBeReadAgain(t *testing.T) {
	staged := &flaky{MapFS: tree(), fail: "b/go.mod"}
	if _, err := prepare(t, staged, treeConfig(), units()).Pin(staged); err == nil || !strings.Contains(err.Error(), "module example.com/b") {
		t.Errorf("err = %v", err)
	}
}

// flaky is a tree whose file fail can be read once, and then is unreadable.
type flaky struct {
	fstest.MapFS
	fail  string
	reads int
}

func (f *flaky) ReadFile(name string) ([]byte, error) {
	if name == f.fail {
		if f.reads++; f.reads > 1 {
			return nil, errors.New("disk failure")
		}
	}
	return f.MapFS.ReadFile(name)
}

func (f *flaky) Open(name string) (fs.File, error) { return f.MapFS.Open(name) }

// fakeSnapshot is a snapshot over an archive of the files of dirs.
type fakeSnapshot struct {
	t          *testing.T
	archive    fstest.MapFS
	scratchDir string
	readErr    error
	writeErr   error
	badScratch bool
}

func (s *fakeSnapshot) Archive() fs.FS { return s.archive }

func (s *fakeSnapshot) ReadFile(name string) ([]byte, error) {
	if s.readErr != nil {
		return nil, s.readErr
	}
	return fs.ReadFile(s.archive, name)
}

func (s *fakeSnapshot) WriteScratch(name string, data []byte) (string, error) {
	if s.writeErr != nil {
		return "", s.writeErr
	}
	file := filepath.Join(s.scratchDir, name)
	if s.badScratch {
		return file, nil
	}
	return file, os.WriteFile(file, data, 0o600)
}

// fakeTree records the snapshots a session takes.
type fakeTree struct {
	snap    *fakeSnapshot
	err     error
	changes [][]language.Change
	paths   [][]string
}

func (f *fakeTree) Snapshot(changes []language.Change, paths []string) (language.Snapshot, error) {
	f.changes = append(f.changes, changes)
	f.paths = append(f.paths, paths)
	if f.err != nil {
		return nil, f.err
	}
	return f.snap, nil
}

func newFakeTree(t *testing.T) *fakeTree {
	t.Helper()
	archive := fstest.MapFS{}
	for name, f := range tree() {
		archive[name] = f
		archive[strings.TrimSuffix(name, "go.mod")+"x.go"] = &fstest.MapFile{Data: []byte("package x\n")}
	}
	return &fakeTree{snap: &fakeSnapshot{t: t, archive: archive, scratchDir: t.TempDir()}}
}

// pin pins the release of session over fsys, leaving fsys as it is.
func pin(t *testing.T, session language.Session, fsys fs.FS) {
	t.Helper()
	if _, err := session.Pin(fsys); err != nil {
		t.Fatal(err)
	}
}

// pinned prepares a release of units over fsys and pins it in place, as the staged tree of a
// release is when its levels are sealed.
func pinned(t *testing.T, fsys fstest.MapFS, cfg config.Config, us []language.Unit) language.Session {
	t.Helper()
	s := prepare(t, fsys, cfg, us)
	s.(*session).run = languagetest.SumTidyRunner
	changes, err := s.Pin(fsys)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range changes {
		fsys[c.File] = &fstest.MapFile{Data: c.After}
	}
	return s
}

func TestSealRewritesTheGoSumOfEachLevelWithTheHashesOfTheLevelsBelow(t *testing.T) {
	fsys := tree()
	ft := newFakeTree(t)
	session := pinned(t, fsys, treeConfig(), units())

	for level, us := range [][]language.Unit{units()[:1], units()[1:2], units()[2:]} {
		changes, err := session.Seal(us, ft)
		if err != nil {
			t.Fatalf("level %d: %v", level, err)
		}
		if level == 0 {
			if len(changes) != 0 {
				t.Errorf("a has no go.sum, but changes = %+v", changes)
			}
		} else if len(changes) != 1 || changes[0].File != us[0].Dir+"/go.sum" || strings.Contains(string(changes[0].After), "placeholder") ||
			strings.Count(string(changes[0].After), "\n") != 2*level {
			t.Errorf("level %d go.sum change = %+v", level, changes)
		}
		if got := ft.paths[level]; len(got) != 1 || got[0] != us[0].Dir {
			t.Errorf("level %d snapshot paths = %v", level, got)
		}
	}
}

// A go.sum can hold a line of a sealed module no require of its go.mod leads to.
func TestSealRewritesOnlyTheLinesThatAreThere(t *testing.T) {
	const other = "example.com/other v1.0.0 h1:keep=\n"
	fsys := tree()
	ft := newFakeTree(t)
	fsys["a/go.sum"] = &fstest.MapFile{Data: []byte(other)}
	fsys["b/go.mod"] = &fstest.MapFile{Data: []byte("module example.com/b\n\ngo 1.26\n")}
	session := tidyPrepare(t, fsys, treeConfig(), units(), &fakeTidy{tidy: func(dir string) ([]byte, error) {
		if filepath.Base(dir) != "b" {
			return nil, nil
		}
		return appendTo("go.sum", staleSum+other)(dir)
	}}, t.TempDir(), nil)
	pin(t, session, fsys)
	if changes, err := session.Seal(units()[:1], ft); err != nil || len(changes) != 0 {
		t.Fatalf("Seal of a = %+v, %v, want no changes", changes, err)
	}
	changes, err := session.Seal(units()[1:2], ft)
	if err != nil || len(changes) != 1 {
		t.Fatalf("Seal = %+v, %v", changes, err)
	}
	got := string(changes[0].After)
	if !strings.HasPrefix(got, "example.com/a v0.2.0/go.mod h1:") || strings.Contains(got, "stale") ||
		!strings.HasSuffix(got, other) || strings.Count(got, "\n") != 2 {
		t.Errorf("after = %q, want only the hash of the /go.mod line rewritten", got)
	}
}

// The hashes tidy records are those of the release commit when the module has a LICENSE of its own.
func TestSealLeavesAGoSumWhoseHashesAreTheReleaseCommitsAlone(t *testing.T) {
	sum := staleSum
	for _, changed := range []int{1, 0} {
		fsys := tree()
		ft := newFakeTree(t)
		session := tidyPrepare(t, fsys, treeConfig(), units()[:2], &fakeTidy{tidy: func(dir string) ([]byte, error) {
			if filepath.Base(dir) != "b" {
				return nil, nil
			}
			return appendTo("go.sum", sum)(dir)
		}}, t.TempDir(), nil)
		pin(t, session, fsys)
		if _, err := session.Seal(units()[:1], ft); err != nil {
			t.Fatal(err)
		}
		changes, err := session.Seal(units()[1:2], ft)
		if err != nil || len(changes) != changed {
			t.Fatalf("Seal of b with go.sum %q = %+v, %v, want %d changes", sum, changes, err, changed)
		}
		for _, c := range changes {
			sum = string(c.After)
		}
	}
}

// A go.sum holds lines of modules its go.mod reaches only through another requirement.
func TestSealRewritesTheLinesOfAModuleRequiredOnlyTransitively(t *testing.T) {
	fsys := tree()
	fsys["c/go.mod"] = &fstest.MapFile{Data: []byte("module example.com/c\n\ngo 1.26\n\nrequire example.com/b v0.1.0\n")}
	ft := newFakeTree(t)
	session := tidyPrepare(t, fsys, treeConfig(), units(), &fakeTidy{tidy: func(dir string) ([]byte, error) {
		if filepath.Base(dir) == "a" {
			return nil, nil
		}
		return appendTo("go.sum", staleSum)(dir)
	}}, t.TempDir(), nil)
	pin(t, session, fsys)

	after := map[string]string{}
	for _, u := range units() {
		changes, err := session.Seal([]language.Unit{u}, ft)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range changes {
			after[c.File] = string(c.After)
		}
	}
	if want := after["b/go.sum"]; want == "" || after["c/go.sum"] != want {
		t.Errorf("c/go.sum = %q, want the hash of a in b/go.sum %q", after["c/go.sum"], want)
	}
}

func TestSealSkipsTheHashesOfAModuleDistributedAsAssets(t *testing.T) {
	ft := newFakeTree(t)
	us := units()[:2]
	us[0].Distribution = config.DistributionAssets
	fsys := tree()
	fsys["b/go.mod"] = &fstest.MapFile{Data: []byte("module example.com/b\n\ngo 1.26\n")}
	fsys["b/go.sum"] = &fstest.MapFile{Data: []byte("example.com/a v0.2.0 h1:keep=\n")}
	session := prepare(t, fsys, treeConfig(), us)
	pin(t, session, fsys)
	if _, err := session.Seal(us[:1], ft); err != nil {
		t.Fatal(err)
	}
	if changes, err := session.Seal(us[1:2], ft); err != nil || len(changes) != 0 {
		t.Errorf("Seal = %+v, %v; a has no hashes", changes, err)
	}
}

func TestSealTakesNoSnapshotOfALevelDistributedAsAssets(t *testing.T) {
	ft := newFakeTree(t)
	us := units()[:1]
	us[0].Distribution = config.DistributionAssets
	if _, err := prepare(t, tree(), treeConfig(), us).Seal(us, ft); err != nil {
		t.Fatal(err)
	}
	if len(ft.paths) != 0 {
		t.Errorf("snapshot paths = %v, want no snapshot", ft.paths)
	}
}

func TestSealSnapshotsOnlyTheRegistryModulesOfALevel(t *testing.T) {
	ft := newFakeTree(t)
	us := units()[:2]
	us[0].Distribution = config.DistributionAssets
	if _, err := prepare(t, tree(), treeConfig(), us).Seal(us, ft); err != nil {
		t.Fatal(err)
	}
	if len(ft.paths) != 1 || !slices.Equal(ft.paths[0], []string{"b"}) {
		t.Errorf("snapshot paths = %v, want [[b]]", ft.paths)
	}
}

func TestSealFailures(t *testing.T) {
	boom := errors.New("boom")
	tests := []struct {
		name  string
		setup func(*fakeTree)
		level int
		want  string
	}{
		{"snapshot fails", func(ft *fakeTree) { ft.err = boom }, 0, "boom"},
		{"zip cannot be built", func(ft *fakeTree) {
			ft.snap.archive = fstest.MapFS{}
		}, 0, "a"},
		{"scratch cannot be written", func(ft *fakeTree) { ft.snap.writeErr = boom }, 0, "boom"},
		{"go.mod cannot be read", func(ft *fakeTree) { ft.snap.readErr = boom }, 0, "boom"},
		{"zip cannot be hashed", func(ft *fakeTree) { ft.snap.badScratch = true }, 0, "module.zip"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ft := newFakeTree(t)
			tt.setup(ft)
			session := prepare(t, tree(), treeConfig(), units())
			_, err := session.Seal(units()[:1], ft)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %v, want it to contain %q", err, tt.want)
			}
		})
	}
}

// assertNoGoSumChange seals a and then b, and fails when sealing b changes a file.
func assertNoGoSumChange(t *testing.T, session language.Session) {
	t.Helper()
	ft := newFakeTree(t)
	if _, err := session.Seal(units()[:1], ft); err != nil {
		t.Fatal(err)
	}
	if changes, err := session.Seal(units()[1:2], ft); err != nil || len(changes) != 0 {
		t.Errorf("Seal of b = %+v, %v, want no changes", changes, err)
	}
}

const staleSum = "example.com/a v0.2.0/go.mod h1:stale=\n"

func TestSealLeavesAGoSumTheReleaseCommitDoesNotHoldAlone(t *testing.T) {
	fsys := tree()
	fsys["b/go.sum"] = &fstest.MapFile{Data: []byte(staleSum)}
	session, err := Stages{}.Prepare(language.PrepareRequest{FS: fsys, Config: treeConfig(), Units: units(), Run: languagetest.TidyRunner, Getenv: noEnv,
		Files: func(dir string) ([]string, error) { return []string{dir + "/go.mod"}, nil }})
	if err != nil {
		t.Fatal(err)
	}
	pin(t, session, fsys)
	assertNoGoSumChange(t, session)
}

func TestSealDoesNotFollowAGoSumLinkOutOfTheCheckout(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "go.sum")
	if err := os.WriteFile(outside, []byte(staleSum), 0o600); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for name, f := range tree() {
		file := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(file), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, f.Data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(outside, filepath.Join(dir, "b", "go.sum")); err != nil {
		t.Fatal(err)
	}
	fsys := os.DirFS(dir)
	session := prepare(t, fsys, treeConfig(), units())
	pin(t, session, fsys)
	assertNoGoSumChange(t, session)
}

// failingRead is a tree in which one file cannot be read.
type failingRead struct {
	fstest.MapFS
	name string
}

func (f *failingRead) ReadFile(name string) ([]byte, error) {
	if name == f.name {
		return nil, errors.New("disk failure")
	}
	return f.MapFS.ReadFile(name)
}
