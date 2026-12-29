package release

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/git"
	"github.com/pedromvgomes/toleo/internal/git/gittest"
	"github.com/pedromvgomes/toleo/internal/gosum"
	"github.com/pedromvgomes/toleo/internal/guard"
	"github.com/pedromvgomes/toleo/internal/language"
	"github.com/pedromvgomes/toleo/internal/language/golang"
	"github.com/pedromvgomes/toleo/internal/language/languagetest"
	"github.com/pedromvgomes/toleo/internal/output"
	"github.com/pedromvgomes/toleo/internal/planfile"
	"github.com/pedromvgomes/toleo/internal/workspace"
)

// The release repository: b requires a, and c requires b alone, so c reaches a only through
// b. Every module is tagged v0.1.0, and a already has a changelog.
const writeConfig = `version: 1
modules:
  - path: libs/a
    language: go
    tag_prefix: libs/a/
  - path: libs/b
    language: go
    tag_prefix: libs/b/
  - path: libs/c
    language: go
    tag_prefix: libs/c/
`

const (
	sumA1 = "example.com/a v0.1.0 h1:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa=\n" +
		"example.com/a v0.1.0/go.mod h1:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=\n"
	sumB1 = "example.com/b v0.1.0 h1:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb=\n" +
		"example.com/b v0.1.0/go.mod h1:BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB=\n"
	sumExt = "example.org/ext v1.0.0/go.mod h1:EEEEEEEEEEEEEEEEEEEEEEEEEEEEEEEEEEEEEEEEEEE=\n"
)

func releaseRepo(t *testing.T) *gittest.Repo {
	t.Helper()
	r := gittest.NewRepo(t)
	r.Write(".toleo.yaml", writeConfig)
	r.Write("LICENSE", "the licence\n")
	r.Write("libs/a/go.mod", "module example.com/a\n\ngo 1.22\n")
	r.Write("libs/a/a.go", "package a\n")
	r.Write("libs/a/CHANGELOG.md", "# Changelog\n\n## v0.1.0 - 2026-01-01\n\n- first\n")
	r.Write("libs/b/go.mod", "module example.com/b\n\ngo 1.22\n\nrequire example.com/a v0.1.0\n")
	r.Write("libs/b/go.sum", sumA1)
	r.Write("libs/b/b.go", "package b\n")
	r.Write("libs/c/go.mod", "module example.com/c\n\ngo 1.22\n\nrequire example.com/b v0.1.0\n")
	r.Write("libs/c/go.sum", "example.com/a v0.1.0/go.mod h1:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=\n"+sumB1+sumExt)
	r.Write("libs/c/c.go", "package c\n")
	r.Commit("chore: start", ".")
	for _, m := range []string{"a", "b", "c"} {
		r.Tag("libs/" + m + "/v0.1.0")
	}
	return r
}

// releases are a release of every module of releaseRepo at v0.2.0.
func releases() []Release {
	return []Release{
		{Dir: "libs/a", Module: "example.com/a", Previous: "v0.1.0", Version: "v0.2.0", Level: 0,
			Reason: planfile.ReasonChanged, Notes: "## v0.2.0 - 2026-12-01\n\n### Features\n\n- add thing (abc1234)\n"},
		{Dir: "libs/b", Module: "example.com/b", Previous: "v0.1.0", Version: "v0.2.0", Level: 1,
			Reason: planfile.ReasonCascade, Notes: "## v0.2.0 - 2026-12-01\n\n### Other changes\n\n- Require example.com/a v0.2.0"},
		{Dir: "libs/c", Module: "example.com/c", Previous: "v0.1.0", Version: "v0.2.0", Level: 2,
			Reason: planfile.ReasonCascade, Notes: "## v0.2.0 - 2026-12-01\n\n### Other changes\n\n- Require example.com/b v0.2.0\n"},
	}
}

func preparedAt(t *testing.T, r *gittest.Repo, rels []Release) Prepared {
	t.Helper()
	fsys := os.DirFS(r.Path())
	cfg, err := config.Load(fsys)
	if err != nil {
		t.Fatal(err)
	}
	ws, err := workspace.Load(fsys, cfg)
	if err != nil {
		t.Fatal(err)
	}
	return Prepared{Config: cfg, Workspace: ws, Result: Result{Head: r.Run("rev-parse", "HEAD"), Releases: rels}}
}

var errInjected = errors.New("injected")

// gitRunner runs the git binary, failing every command fail matches.
func gitRunner(fail func(cmd string) bool) git.Runner {
	return func(dir string, args ...string) ([]byte, error) {
		if fail != nil && fail(strings.Join(args, " ")) {
			return nil, errInjected
		}
		return git.RunGit(dir, args...)
	}
}

// faults is the OS file system, except that each operation named in fail fails for every
// path ending in the suffix it maps to, and WriteFile silently writes nothing to a path
// ending in drop.
type faults struct {
	osFiles
	fail map[string]string
	drop string
}

func (f *faults) hit(op, name string) error {
	if suffix, ok := f.fail[op]; ok && strings.HasSuffix(filepath.ToSlash(name), suffix) {
		return errInjected
	}
	return nil
}

func (f *faults) WriteFile(name string, data []byte, perm fs.FileMode) error {
	if f.drop != "" && strings.HasSuffix(name, f.drop) {
		return nil
	}
	if err := f.hit("WriteFile", name); err != nil {
		return err
	}
	return f.osFiles.WriteFile(name, data, perm)
}

func (f *faults) CreateFile(name string, data []byte, perm fs.FileMode) error {
	if err := f.hit("CreateFile", name); err != nil {
		return err
	}
	return f.osFiles.CreateFile(name, data, perm)
}

func (f *faults) Rename(oldpath, newpath string) error {
	if err := f.hit("Rename", newpath); err != nil {
		return err
	}
	return f.osFiles.Rename(oldpath, newpath)
}

func (f *faults) Remove(name string) error {
	if err := f.hit("Remove", name); err != nil {
		return err
	}
	return f.osFiles.Remove(name)
}

func (f *faults) Mkdir(name string, perm fs.FileMode) error {
	if err := f.hit("Mkdir", name); err != nil {
		return err
	}
	return f.osFiles.Mkdir(name, perm)
}

func (f *faults) MkdirTemp(dir, pattern string) (string, error) {
	if err := f.hit("MkdirTemp", pattern); err != nil {
		return "", err
	}
	return f.osFiles.MkdirTemp(dir, pattern)
}

func (f *faults) RemoveAll(path string) error {
	if err := f.hit("RemoveAll", path); err != nil {
		return errors.Join(err, f.osFiles.RemoveAll(path))
	}
	return f.osFiles.RemoveAll(path)
}

func newTestWriter(r *gittest.Repo, fail func(string) bool, f files, fx output.Effects) *Writer {
	w := NewWriter(r.Path(), gitRunner(fail), languagetest.SumTidyRunner, fx)
	if f != nil {
		w.files = f
	}
	return w
}

func readFile(t *testing.T, r *gittest.Repo, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(r.Path(), filepath.FromSlash(name)))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// assertUntouched fails unless the working tree is HEAD's, with no file added or left over.
func assertUntouched(t *testing.T, r *gittest.Repo) {
	t.Helper()
	if status := r.Run("status", "--porcelain", "--untracked-files=all", "--ignored"); status != "" {
		t.Errorf("working tree changed:\n%s", status)
	}
}

// goSumLines returns the two go.sum lines the go command records for dir's module at
// version, read off the archive of HEAD.
func goSumLines(t *testing.T, r *gittest.Repo, dir, modulePath, version string) string {
	t.Helper()
	tree, err := gosum.Archive(r.Path(), "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	zipPath := filepath.Join(t.TempDir(), "m.zip")
	f, err := os.Create(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := gosum.ModuleZip(tree, dir, modulePath, version, f); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	zipHash, modHash, err := gosum.Hashes(zipPath, []byte(r.Run("cat-file", "blob", "HEAD:"+dir+"/go.mod")+"\n"))
	if err != nil {
		t.Fatal(err)
	}
	return modulePath + " " + version + " " + zipHash + "\n" + modulePath + " " + version + "/go.mod " + modHash + "\n"
}

func TestWriteProducesTheReleaseCommitsTreesAndGoSums(t *testing.T) {
	r := releaseRepo(t)
	w := newTestWriter(r, nil, nil, output.Real{})
	if err := w.Write(preparedAt(t, r, releases())); err != nil {
		t.Fatal(err)
	}
	r.Commit("chore: release", ".")

	plan, err := planfile.Read(os.DirFS(r.Path()))
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Releases) != 3 {
		t.Fatalf("plan releases = %+v", plan.Releases)
	}
	for _, rel := range plan.Releases {
		if want := r.Run("rev-parse", "HEAD:"+rel.Path); rel.Tree != want {
			t.Errorf("tree of %s = %q, want %q as committed", rel.Path, rel.Tree, want)
		}
	}

	lineA, lineB := goSumLines(t, r, "libs/a", "example.com/a", "v0.2.0"), goSumLines(t, r, "libs/b", "example.com/b", "v0.2.0")
	if got := readFile(t, r, "libs/b/go.sum"); got != lineA {
		t.Errorf("libs/b/go.sum =\n%s\nwant the replaced a v0.1.0 lines gone and\n%s", got, lineA)
	}
	oldA := strings.SplitAfter(sumA1, "\n")[1]
	if got, want := readFile(t, r, "libs/c/go.sum"), oldA+lineB+sumExt; got != want {
		t.Errorf("libs/c/go.sum =\n%s\nwant\n%s", got, want)
	}
	if got, want := readFile(t, r, "libs/b/go.mod"), "module example.com/b\n\ngo 1.22\n\nrequire example.com/a v0.2.0\n"; got != want {
		t.Errorf("libs/b/go.mod =\n%s\nwant\n%s", got, want)
	}
	wantA := "# Changelog\n\n## v0.2.0 - 2026-12-01\n\n### Features\n\n- add thing (abc1234)\n\n## v0.1.0 - 2026-01-01\n\n- first\n"
	if got := readFile(t, r, "libs/a/CHANGELOG.md"); got != wantA {
		t.Errorf("libs/a/CHANGELOG.md =\n%s\nwant\n%s", got, wantA)
	}
	wantB := "# Changelog\n\n## v0.2.0 - 2026-12-01\n\n### Other changes\n\n- Require example.com/a v0.2.0\n"
	if got := readFile(t, r, "libs/b/CHANGELOG.md"); got != wantB {
		t.Errorf("libs/b/CHANGELOG.md =\n%s\nwant\n%s", got, wantB)
	}
	var files []string
	for _, c := range w.Changes() {
		files = append(files, c.File)
	}
	want := "libs/a/CHANGELOG.md libs/b/CHANGELOG.md libs/c/CHANGELOG.md libs/b/go.mod libs/c/go.mod libs/b/go.sum libs/c/go.sum .toleo/release.yaml"
	if got := strings.Join(files, " "); got != want {
		t.Errorf("changes = %s, want %s", got, want)
	}
}

const workFile = "go 1.22\n\nuse (\n\t./libs/a\n\t./libs/b\n\t./libs/c\n)\n"

func TestWriteAddsAVersionedReplaceForEachPlannedModuleToATrackedGoWork(t *testing.T) {
	r := releaseRepo(t)
	r.Write("go.work", workFile)
	r.Commit("chore: track go.work", "go.work")
	if err := newTestWriter(r, nil, nil, output.Real{}).Write(preparedAt(t, r, releases())); err != nil {
		t.Fatal(err)
	}
	got := readFile(t, r, "go.work")
	for _, want := range []string{
		"example.com/a v0.2.0 => ./libs/a",
		"example.com/b v0.2.0 => ./libs/b",
		"example.com/c v0.2.0 => ./libs/c",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("go.work =\n%s\nwant a replace %q", got, want)
		}
	}
	r.Run("add", "go.work")
	assertWritten(t, r, planfile.Written{Path: "go.work", Blob: r.Run("rev-parse", ":go.work")})
}

// assertWritten requires the plan in the working tree to record want.
func assertWritten(t *testing.T, r *gittest.Repo, want ...planfile.Written) {
	t.Helper()
	f, err := planfile.Read(os.DirFS(r.Path()))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(f.Written, want) {
		t.Errorf("written = %+v, want %+v", f.Written, want)
	}
}

func TestWriteFailsWhenTheBlobOfAFileOutsideTheReleasingModulesCannotBeRead(t *testing.T) {
	r := releaseRepo(t)
	r.Write("go.work", workFile)
	r.Commit("chore: track go.work", "go.work")
	w := newTestWriter(r, func(cmd string) bool {
		return strings.HasPrefix(cmd, "rev-parse --verify") && strings.HasSuffix(cmd, ":go.work")
	}, nil, output.Real{})
	if err := w.Write(preparedAt(t, r, releases())); !errors.Is(err, errInjected) {
		t.Errorf("err = %v, want the injected failure", err)
	}
	assertUntouched(t, r)
}

func TestWriteLeavesAnUntrackedGoWorkAlone(t *testing.T) {
	r := releaseRepo(t)
	r.Write("go.work", workFile)
	if err := newTestWriter(r, nil, nil, output.Real{}).Write(preparedAt(t, r, releases())); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, r, "go.work"); got != workFile {
		t.Errorf("go.work =\n%s\nwant it unchanged", got)
	}
	assertWritten(t, r)
}

func TestWriteRefusesAReleasingDependentOfAModuleDistributedAsAssets(t *testing.T) {
	r := releaseRepo(t)
	r.Write(".toleo.yaml", strings.Replace(writeConfig, "    tag_prefix: libs/a/\n", "    tag_prefix: libs/a/\n    distribution: assets\n", 1))
	r.Commit("chore: a is distributed as assets", ".")
	err := newTestWriter(r, nil, nil, output.Real{}).Write(preparedAt(t, r, releases()))
	var oe *output.Error
	if !errors.As(err, &oe) || oe.Code != golang.CodeTidy || !strings.Contains(err.Error(), "libs/b") || !strings.Contains(err.Error(), "example.com/a") {
		t.Errorf("err = %v, want a tidy error naming libs/b and example.com/a", err)
	}
	assertUntouched(t, r)
}

func TestWriteTakesTheGoModAndGoSumGoModTidyLeaves(t *testing.T) {
	r := releaseRepo(t)
	w := NewWriter(r.Path(), r.Runner(), func(_ context.Context, c language.Cmd) ([]byte, error) {
		f, err := os.OpenFile(filepath.Join(c.Dir, "go.mod"), os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			return nil, err
		}
		_, err = f.WriteString("\nrequire example.com/ext v1.0.0 // indirect\n")
		return nil, errors.Join(err, f.Close())
	}, output.Real{})
	if err := w.Write(preparedAt(t, r, releases())); err != nil {
		t.Fatal(err)
	}
	if got, want := readFile(t, r, "libs/b/go.mod"), "module example.com/b\n\ngo 1.22\n\nrequire example.com/a v0.2.0\n\nrequire example.com/ext v1.0.0 // indirect\n"; got != want {
		t.Errorf("libs/b/go.mod =\n%s\nwant\n%s", got, want)
	}
	if got := readFile(t, r, "libs/a/go.mod"); !strings.Contains(got, "example.com/ext") {
		t.Errorf("libs/a/go.mod =\n%s\nwant it tidied too", got)
	}
}

func TestWriteTidiesOnlyTheFilesTheReleaseCommitHolds(t *testing.T) {
	r := releaseRepo(t)
	r.Write(".gitignore", "ignored.go\n")
	r.Commit("chore: ignore", ".gitignore")
	r.Write("libs/a/ignored.go", "package a\n\nimport _ \"example.org/ext\"\n")
	r.Write("libs/a/untracked.go", "package a\n\nimport _ \"example.org/ext\"\n")
	r.Write("libs/b/CHANGELOG.md", "# Changelog\n")
	seen := map[string][]string{}
	w := NewWriter(r.Path(), r.Runner(), func(_ context.Context, c language.Cmd) ([]byte, error) {
		entries, err := os.ReadDir(c.Dir)
		for _, e := range entries {
			seen[filepath.Base(c.Dir)] = append(seen[filepath.Base(c.Dir)], e.Name())
		}
		return nil, err
	}, output.Real{})
	if err := w.Write(preparedAt(t, r, releases())); err != nil {
		t.Fatal(err)
	}
	if got, want := seen["a"], []string{"CHANGELOG.md", "a.go", "go.mod"}; !slices.Equal(got, want) {
		t.Errorf("tidy of libs/a saw %q, want %q, the files HEAD tracks", got, want)
	}
	if got, want := seen["b"], []string{"CHANGELOG.md", "b.go", "go.mod", "go.sum"}; !slices.Equal(got, want) {
		t.Errorf("tidy of libs/b saw %q, want %q, the files HEAD tracks and the changelog the release writes", got, want)
	}
}

func TestReleaseFilesAddTheStagedFilesUnderTheDirectory(t *testing.T) {
	r := releaseRepo(t)
	w := NewWriter(r.Path(), r.Runner(), nil, output.Real{})
	s := &staging{changes: []Change{{File: "libs/a/new.go"}, {File: "libs/b/CHANGELOG.md"}}}
	head := r.Run("rev-parse", "HEAD")
	for _, tt := range []struct {
		dir       string
		in, notIn []string
	}{
		{dir: ".", in: []string{"libs/a/new.go", "libs/b/CHANGELOG.md"}},
		{dir: "libs/a", in: []string{"libs/a/new.go"}, notIn: []string{"libs/b/CHANGELOG.md"}},
	} {
		files, err := w.releaseFiles(s, head, tt.dir)
		if err != nil {
			t.Fatal(err)
		}
		for _, f := range tt.in {
			if !slices.Contains(files, f) {
				t.Errorf("releaseFiles(%s) = %q, want %s", tt.dir, files, f)
			}
		}
		for _, f := range tt.notIn {
			if slices.Contains(files, f) {
				t.Errorf("releaseFiles(%s) = %q, want no %s", tt.dir, files, f)
			}
		}
	}
}

func TestTrackedReportsOnlyTheFilesHeadTracks(t *testing.T) {
	r := releaseRepo(t)
	tracked, err := trackedAt(git.NewWithRunner(r.Path(), r.Runner()), r.Run("rev-parse", "HEAD"))
	if err != nil {
		t.Fatal(err)
	}
	if !tracked("libs/a/go.mod") {
		t.Error("libs/a/go.mod is tracked, want true")
	}
	if tracked("go.work") {
		t.Error("go.work is absent, want false")
	}
}

func TestReleaseFilesFailsWhenTheDirectoryCannotBeListed(t *testing.T) {
	r := releaseRepo(t)
	w := newTestWriter(r, regexp.MustCompile(`^ls-tree`).MatchString, nil, output.Real{})
	if files, err := w.releaseFiles(&staging{}, r.Run("rev-parse", "HEAD"), "libs/a"); err == nil {
		t.Errorf("releaseFiles = %v, want an error", files)
	}
}

func TestWriteFailsWhenTheTrackedFilesCannotBeListed(t *testing.T) {
	r := releaseRepo(t)
	w := newTestWriter(r, regexp.MustCompile(`^ls-tree`).MatchString, nil, output.Real{})
	if err := w.Write(preparedAt(t, r, releases())); err == nil || len(w.Changes()) != 0 {
		t.Errorf("Write = %v, changes %v", err, w.Changes())
	}
	assertUntouched(t, r)
}

// execGo is a [language.CmdRunner] of the go binary on PATH.
func execGo(ctx context.Context, c language.Cmd) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "go", c.Args...)
	cmd.Dir = c.Dir
	cmd.Env = append(os.Environ(), c.Env...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return out, errors.New(err.Error() + ": " + string(out))
	}
	return out, nil
}

// TestWriteLeavesGoModsThatGoModTidyAccepts releases two modules with the go binary, in which b
// imports a but records it as an indirect requirement. The released tree must pass
// `go mod tidy -diff` with GOWORK=off, and its tree hashes and go.sum lines must be the ones
// computed from the commit.
func TestWriteLeavesGoModsThatGoModTidyAccepts(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("no go binary on PATH")
	}
	r := gittest.NewRepo(t)
	r.Write(".toleo.yaml", "version: 1\nmodules:\n  - path: libs/a\n    language: go\n    tag_prefix: libs/a/\n  - path: libs/b\n    language: go\n    tag_prefix: libs/b/\n")
	r.Write("libs/a/go.mod", "module example.com/a\n\ngo 1.22\n")
	r.Write("libs/a/a.go", "package a\n\n// Answer is the answer.\nfunc Answer() int { return 42 }\n")
	r.Write("libs/b/go.mod", "module example.com/b\n\ngo 1.22\n\nrequire example.com/a v0.1.0 // indirect\n")
	r.Write("libs/b/b.go", "package b\n\nimport \"example.com/a\"\n\n// Answer is a's answer.\nfunc Answer() int { return a.Answer() }\n")
	r.Commit("chore: start", ".")
	r.Tag("libs/a/v0.1.0")
	r.Tag("libs/b/v0.1.0")

	rels := releases()[:2]
	if err := NewWriter(r.Path(), r.Runner(), execGo, output.Real{}).Write(preparedAt(t, r, rels)); err != nil {
		t.Fatal(err)
	}
	r.Commit("chore: release", ".")

	plan, err := planfile.Read(os.DirFS(r.Path()))
	if err != nil {
		t.Fatal(err)
	}
	for _, rel := range plan.Releases {
		if want := r.Run("rev-parse", "HEAD:"+rel.Path); rel.Tree != want {
			t.Errorf("tree of %s = %q, want %q as committed", rel.Path, rel.Tree, want)
		}
	}
	if got, want := readFile(t, r, "libs/b/go.mod"), "module example.com/b\n\ngo 1.22\n\nrequire example.com/a v0.2.0\n"; got != want {
		t.Errorf("libs/b/go.mod =\n%s\nwant\n%s", got, want)
	}
	lineA := goSumLines(t, r, "libs/a", "example.com/a", "v0.2.0")
	if got := readFile(t, r, "libs/b/go.sum"); got != lineA {
		t.Errorf("libs/b/go.sum =\n%s\nwant\n%s", got, lineA)
	}

	proxy := t.TempDir()
	tree, err := gosum.Archive(r.Path(), "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	planned := []gosum.Planned{{Path: "example.com/a", Version: "v0.2.0", Dir: "libs/a", Time: time.Unix(0, 0).UTC(), GoMod: []byte(readFile(t, r, "libs/a/go.mod"))}}
	if err := gosum.SeedProxy(proxy, planned, tree); err != nil {
		t.Fatal(err)
	}
	out, err := execGo(t.Context(), language.Cmd{Dir: filepath.Join(r.Path(), "libs/b"), Args: []string{"mod", "tidy", "-diff"}, Env: []string{
		"GOWORK=off", "GOFLAGS=-mod=mod", "GOPROXY=file://" + filepath.ToSlash(proxy), "GONOSUMDB=example.com/a", "GOTOOLCHAIN=local"}})
	if err != nil {
		t.Errorf("go mod tidy -diff: %v\n%s", err, out)
	}
}

// TestWriteLeavesGoSumsThatGoModTidyAccepts releases three modules with the go binary: a
// imports b's root package, which imports nothing, and only b/other imports c. Module graph
// pruning leaves c out of a's go.sum when b is at go 1.17 or later, and keeps only its go.mod
// hash below that.
func TestWriteLeavesGoSumsThatGoModTidyAccepts(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("no go binary on PATH")
	}
	for _, tc := range []struct {
		name, goB, distribution string
	}{
		{name: "pruned graph", goB: "1.22"},
		{name: "unpruned dependency", goB: "1.16"},
		{name: "dependent distributed as assets", goB: "1.22", distribution: "    distribution: assets\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := gittest.NewRepo(t)
			config := "version: 1\nmodules:\n"
			for _, m := range []string{"a", "b", "c"} {
				config += "  - path: libs/" + m + "\n    language: go\n    tag_prefix: libs/" + m + "/\n"
				if m == "a" {
					config += tc.distribution
				}
			}
			r.Write(".toleo.yaml", config)
			r.Write("libs/c/go.mod", "module example.com/c\n\ngo 1.16\n")
			r.Write("libs/c/c.go", "package c\n")
			r.Write("libs/b/go.mod", "module example.com/b\n\ngo "+tc.goB+"\n\nrequire example.com/c v0.1.0\n")
			r.Write("libs/b/b.go", "package b\n")
			r.Write("libs/b/other/other.go", "package other\n\nimport _ \"example.com/c\"\n")
			r.Write("libs/a/go.mod", "module example.com/a\n\ngo 1.22\n\nrequire example.com/b v0.1.0\n")
			r.Write("libs/a/a.go", "package a\n\nimport _ \"example.com/b\"\n")
			r.Commit("chore: start", ".")
			for _, m := range []string{"a", "b", "c"} {
				r.Tag("libs/" + m + "/v0.1.0")
			}

			var rels []Release
			for level, m := range []string{"c", "b", "a"} {
				rels = append(rels, Release{Dir: "libs/" + m, Module: "example.com/" + m, Previous: "v0.1.0",
					Version: "v0.2.0", Level: level, Reason: planfile.ReasonChanged, Notes: "## v0.2.0 - 2026-12-01\n"})
			}
			if err := NewWriter(r.Path(), r.Runner(), execGo, output.Real{}).Write(preparedAt(t, r, rels)); err != nil {
				t.Fatal(err)
			}
			r.Commit("chore: release", ".")

			sealed := map[string]bool{}
			var planned []gosum.Planned
			for _, m := range []string{"b", "c"} {
				dir, path := "libs/"+m, "example.com/"+m
				for _, line := range strings.Split(strings.TrimSpace(goSumLines(t, r, dir, path, "v0.2.0")), "\n") {
					sealed[line] = true
				}
				planned = append(planned, gosum.Planned{Path: path, Version: "v0.2.0", Dir: dir,
					Time: time.Unix(0, 0).UTC(), GoMod: []byte(readFile(t, r, dir+"/go.mod"))})
			}
			for _, name := range []string{"libs/a/go.sum", "libs/b/go.sum"} {
				for _, line := range strings.Split(strings.TrimSpace(readFile(t, r, name)), "\n") {
					if !sealed[line] {
						t.Errorf("%s holds %q, which is not a sealed line", name, line)
					}
				}
			}

			proxy := t.TempDir()
			tree, err := gosum.Archive(r.Path(), "HEAD")
			if err != nil {
				t.Fatal(err)
			}
			if err := gosum.SeedProxy(proxy, planned, tree); err != nil {
				t.Fatal(err)
			}
			out, err := execGo(t.Context(), language.Cmd{Dir: filepath.Join(r.Path(), "libs/a"), Args: []string{"mod", "tidy", "-diff"}, Env: []string{
				"GOWORK=off", "GOFLAGS=-mod=mod -modcacherw", "GOPROXY=file://" + filepath.ToSlash(proxy),
				"GONOSUMDB=example.com/b,example.com/c", "GOTOOLCHAIN=local", "GOMODCACHE=" + t.TempDir()}})
			if err != nil {
				t.Errorf("go mod tidy -diff: %v\n%s", err, out)
			}
		})
	}
}

func TestWriteFailsWithATidyErrorAndWritesNothingWhenGoModTidyFails(t *testing.T) {
	r := releaseRepo(t)
	w := NewWriter(r.Path(), r.Runner(), func(context.Context, language.Cmd) ([]byte, error) {
		return nil, errors.New("go: example.com/ext: no such host")
	}, output.Real{})
	err := w.Write(preparedAt(t, r, releases()))
	if got := classify(err); errorCodeOf(got) != CodeTidy || !strings.Contains(err.Error(), "libs/a") || !strings.Contains(err.Error(), "no such host") {
		t.Errorf("err = %v (%v), want a tidy error naming libs/a with go's output", err, got)
	}
	assertUntouched(t, r)
}

func TestWriteWithoutARunnerForTheGoCommandFails(t *testing.T) {
	r := releaseRepo(t)
	err := NewWriter(r.Path(), r.Runner(), nil, output.Real{}).Write(preparedAt(t, r, releases()))
	if err == nil || !strings.Contains(err.Error(), "no runner") {
		t.Errorf("err = %v", err)
	}
	assertUntouched(t, r)
}

func TestTheTidyCodeIsTheGoStagesOwn(t *testing.T) {
	if CodeTidy != golang.CodeTidy {
		t.Errorf("CodeTidy = %q, golang.CodeTidy = %q", CodeTidy, golang.CodeTidy)
	}
}

// errorCodeOf returns the code of err, an [output.Error], or "".
func errorCodeOf(err error) string {
	var oe *output.Error
	if errors.As(err, &oe) {
		return oe.Code
	}
	return ""
}

func TestWriteStillGuardsTheGoModOfAReleasedModuleDistributedAsAssets(t *testing.T) {
	r := releaseRepo(t)
	r.Write(".toleo.yaml", strings.Replace(writeConfig, "    tag_prefix: libs/a/\n", "    tag_prefix: libs/a/\n    distribution: assets\n", 1))
	r.Write("libs/a/go.mod", "module example.com/a\n\ngo 1.22\n\nreplace example.com/x => ../x\n")
	r.Commit("chore: a is distributed as assets and replaces", ".")
	err := newTestWriter(r, nil, nil, output.Real{}).Write(preparedAt(t, r, releases()[:1]))
	var ge *GuardError
	if !errors.As(err, &ge) {
		t.Fatalf("err = %v, want a GuardError", err)
	}
	for _, v := range ge.Violations {
		if v.Module != "libs/a" {
			t.Errorf("violation %+v, want only libs/a's", v)
		}
	}
	if len(ge.Violations) != 2 {
		t.Errorf("violations = %+v, want local-path and replace-directive", ge.Violations)
	}
}

func TestWriteHashesEveryModuleOfALevelAndEachPlannedVersionOnce(t *testing.T) {
	r := releaseRepo(t)
	r.Write(".toleo.yaml", writeConfig+"  - path: libs/d\n    language: go\n    tag_prefix: libs/d/\n")
	r.Write("libs/d/go.mod", "module example.com/d\n\ngo 1.22\n")
	r.Write("libs/c/go.mod", "module example.com/c\n\ngo 1.22\n\nrequire (\n\texample.com/a v0.1.0\n\texample.com/b v0.1.0\n\texample.com/d v0.1.0\n)\n")
	r.Commit("chore: add d", ".")
	r.Tag("libs/d/v0.1.0")
	rels := releases()
	rels = append(rels[:1], append([]Release{{Dir: "libs/d", Module: "example.com/d", Previous: "v0.1.0", Version: "v0.1.1",
		Reason: planfile.ReasonChanged, Notes: "## v0.1.1 - 2026-12-01\n"}}, rels[1:]...)...)
	if err := newTestWriter(r, nil, nil, output.Real{}).Write(preparedAt(t, r, rels)); err != nil {
		t.Fatal(err)
	}
	r.Commit("chore: release", ".")
	plan, err := planfile.Read(os.DirFS(r.Path()))
	if err != nil {
		t.Fatal(err)
	}
	for _, rel := range plan.Releases {
		if want := r.Run("rev-parse", "HEAD:"+rel.Path); rel.Tree != want {
			t.Errorf("tree of %s = %q, want %q as committed", rel.Path, rel.Tree, want)
		}
	}
	want := goSumLines(t, r, "libs/a", "example.com/a", "v0.2.0") + goSumLines(t, r, "libs/b", "example.com/b", "v0.2.0") +
		goSumLines(t, r, "libs/d", "example.com/d", "v0.1.1") + sumExt
	if got := readFile(t, r, "libs/c/go.sum"); got != want {
		t.Errorf("libs/c/go.sum =\n%s\nwant\n%s", got, want)
	}
}

func TestWriteArchivesOnlyTheReleasingModulesAndTheRootLicense(t *testing.T) {
	for _, tc := range []struct {
		name    string
		licence bool
		want    []string
	}{
		{name: "with a root LICENSE", licence: true, want: []string{
			"archive --format=zip --end-of-options <commit> :(literal)libs/a :(literal)LICENSE",
			"archive --format=zip --end-of-options <commit> :(literal)libs/b :(literal)LICENSE",
			"archive --format=zip --end-of-options <commit> :(literal)libs/c :(literal)LICENSE",
		}},
		{name: "without a root LICENSE", want: []string{
			"archive --format=zip --end-of-options <commit> :(literal)libs/a",
			"archive --format=zip --end-of-options <commit> :(literal)libs/b",
			"archive --format=zip --end-of-options <commit> :(literal)libs/c",
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := releaseRepo(t)
			if !tc.licence {
				r.Run("rm", "-q", "LICENSE")
				r.Commit("chore: drop the licence", ".")
			}
			var archives []string
			w := newTestWriter(r, func(cmd string) bool {
				if _, rest, ok := strings.Cut(cmd, " archive "); ok {
					f := strings.Fields(rest)
					f[2] = "<commit>"
					archives = append(archives, "archive "+strings.Join(f, " "))
				}
				return false
			}, nil, output.Real{})
			if err := w.Write(preparedAt(t, r, releases())); err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(archives, tc.want) {
				t.Errorf("archives = %q, want %q", archives, tc.want)
			}
			r.Commit("chore: release", ".")
			if got, want := readFile(t, r, "libs/b/go.sum"), goSumLines(t, r, "libs/a", "example.com/a", "v0.2.0"); got != want {
				t.Errorf("libs/b/go.sum =\n%s\nwant\n%s", got, want)
			}
		})
	}
}

func TestWriteKeepsTheModeOfAFileTheTreeHolds(t *testing.T) {
	r := releaseRepo(t)
	if err := os.Chmod(filepath.Join(r.Path(), "libs", "a", "CHANGELOG.md"), 0o700); err != nil {
		t.Fatal(err)
	}
	r.Commit("chore: executable changelog", ".")
	if mode := r.Run("ls-files", "--stage", "libs/a/CHANGELOG.md"); !strings.HasPrefix(mode, "100755 ") {
		t.Fatalf("changelog staged as %s", mode)
	}
	w := newTestWriter(r, nil, nil, output.Real{})
	if err := w.Write(preparedAt(t, r, releases()[:1])); err != nil {
		t.Fatal(err)
	}
	plan, err := planfile.Read(os.DirFS(r.Path()))
	if err != nil {
		t.Fatal(err)
	}
	r.Commit("chore: release", ".")
	if want := r.Run("rev-parse", "HEAD:libs/a"); plan.Releases[0].Tree != want {
		t.Errorf("tree = %q, want %q", plan.Releases[0].Tree, want)
	}
}

// linkTo replaces name in r's working tree with a symbolic link to target.
func linkTo(t *testing.T, r *gittest.Repo, name, target string) {
	t.Helper()
	link := filepath.Join(r.Path(), filepath.FromSlash(name))
	if err := os.RemoveAll(link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

// assertLink fails unless name in r's working tree is a symbolic link to target.
func assertLink(t *testing.T, r *gittest.Repo, name, target string) {
	t.Helper()
	if got, err := os.Readlink(filepath.Join(r.Path(), filepath.FromSlash(name))); err != nil || got != target {
		t.Errorf("%s links to %q, %v, want %q", name, got, err, target)
	}
}

func TestWriteRefusesASymlinkAndLeavesIt(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "go.sum")
	if err := os.WriteFile(outside, []byte(sumA1), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, tt := range map[string]struct{ file, target string }{
		"changelog inside the checkout": {"libs/a/CHANGELOG.md", "NOTES.md"},
		"dangling changelog":            {"libs/a/CHANGELOG.md", "missing.md"},
		"pinned file outside":           {"libs/b/go.sum", outside},
	} {
		t.Run(name, func(t *testing.T) {
			r := releaseRepo(t)
			r.Write("libs/a/NOTES.md", "# Changelog\n")
			linkTo(t, r, tt.file, tt.target)
			r.Commit("chore: link", ".")
			w := newTestWriter(r, nil, nil, output.Real{})
			err := w.Write(preparedAt(t, r, releases()))
			if want := tt.file + ": " + tt.file + " is a symbolic link"; err == nil || !strings.HasPrefix(err.Error(), want) {
				t.Errorf("err = %v, want %q", err, want)
			}
			if len(w.Changes()) != 0 {
				t.Errorf("changes = %+v, want none", w.Changes())
			}
			assertLink(t, r, tt.file, tt.target)
			assertUntouched(t, r)
		})
	}
	if data, err := os.ReadFile(outside); err != nil || string(data) != sumA1 {
		t.Errorf("outside file = %q, %v, want it unchanged", data, err)
	}
}

func TestWriteRefusesAnIgnoredSymlinkedModuleDirectory(t *testing.T) {
	r := releaseRepo(t)
	outside := t.TempDir()
	files := map[string]string{"go.mod": "module example.com/a\n\ngo 1.22\n", "CHANGELOG.md": "# Changelog\n"}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(outside, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	linkTo(t, r, "libs/a", outside)
	r.Write(".gitignore", "/libs/a\n")
	r.Run("rm", "-r", "-q", "--cached", "libs/a")
	r.Commit("chore: ignore a", ".gitignore")

	err := newTestWriter(r, nil, nil, output.Real{}).Write(preparedAt(t, r, releases()))
	if want := "libs/a/CHANGELOG.md: libs/a is a symbolic link"; err == nil || !strings.HasPrefix(err.Error(), want) {
		t.Errorf("err = %v, want %q", err, want)
	}
	assertLink(t, r, "libs/a", outside)
	entries, err := os.ReadDir(outside)
	if err != nil || len(entries) != len(files) {
		t.Errorf("outside directory = %v, %v, want its %d files", entries, err, len(files))
	}
	for name, content := range files {
		if data, err := os.ReadFile(filepath.Join(outside, name)); err != nil || string(data) != content {
			t.Errorf("outside %s = %q, %v, want it unchanged", name, data, err)
		}
	}
}

func TestRefuseSymlinkReportsAPathItCannotExamine(t *testing.T) {
	r := releaseRepo(t)
	if err := refuseSymlink(os.DirFS(r.Path()), "LICENSE/CHANGELOG.md"); err == nil || errors.Is(err, fs.ErrNotExist) {
		t.Errorf("err = %v, want the failure to examine a path under a file", err)
	}
}

func TestWriteOfAWrittenReleaseChangesNothing(t *testing.T) {
	r := releaseRepo(t)
	if err := newTestWriter(r, nil, nil, output.Real{}).Write(preparedAt(t, r, releases())); err != nil {
		t.Fatal(err)
	}
	r.Commit("chore: release", ".")
	w := newTestWriter(r, nil, nil, output.Real{})
	if err := w.Write(preparedAt(t, r, releases())); err != nil {
		t.Fatal(err)
	}
	if got := w.Changes(); len(got) != 0 {
		t.Errorf("changes = %+v, want none", got)
	}
	assertUntouched(t, r)
}

// TestWriteAgainOverAWrittenReleaseSucceedsWithTheGoCommand releases a and b, which imports a,
// over a base that holds the same release. The only LICENSE is the root one, which the hashes
// in b's go.sum take in and the zips tidy resolves a from do not.
func TestWriteAgainOverAWrittenReleaseSucceedsWithTheGoCommand(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("no go binary on PATH")
	}
	for _, tc := range []struct {
		name, source string
	}{
		{name: "identical"},
		{name: "changed dependency", source: "package a\n\n// Answer is another answer.\nfunc Answer() int { return 43 }\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := gittest.NewRepo(t)
			r.Write(".toleo.yaml", "version: 1\nmodules:\n  - path: libs/a\n    language: go\n    tag_prefix: libs/a/\n  - path: libs/b\n    language: go\n    tag_prefix: libs/b/\n")
			r.Write("LICENSE", "the licence\n")
			r.Write("libs/a/go.mod", "module example.com/a\n\ngo 1.22\n")
			r.Write("libs/a/a.go", "package a\n\n// Answer is the answer.\nfunc Answer() int { return 42 }\n")
			r.Write("libs/b/go.mod", "module example.com/b\n\ngo 1.22\n\nrequire example.com/a v0.1.0\n")
			r.Write("libs/b/b.go", "package b\n\nimport \"example.com/a\"\n\n// Answer is a's answer.\nfunc Answer() int { return a.Answer() }\n")
			r.Commit("chore: start", ".")
			r.Tag("libs/a/v0.1.0")
			r.Tag("libs/b/v0.1.0")

			write := func() []Change {
				t.Helper()
				w := NewWriter(r.Path(), r.Runner(), execGo, output.Real{})
				if err := w.Write(preparedAt(t, r, releases()[:2])); err != nil {
					t.Fatal(err)
				}
				return w.Changes()
			}
			write()
			r.Commit("chore: release", ".")
			first := readFile(t, r, "libs/b/go.sum")

			if tc.source == "" {
				if got := write(); len(got) != 0 {
					t.Errorf("changes = %+v, want none", got)
				}
				assertUntouched(t, r)
				return
			}
			r.Write("libs/a/a.go", tc.source)
			r.Commit("fix: answer", ".")
			write()
			r.Commit("chore: release again", ".")
			got := readFile(t, r, "libs/b/go.sum")
			if want := goSumLines(t, r, "libs/a", "example.com/a", "v0.2.0"); got != want || got == first {
				t.Errorf("libs/b/go.sum =\n%s\nwant a's new hashes\n%s", got, want)
			}
		})
	}
}

func TestWriteInADryRunWritesNothingAndReportsEveryChange(t *testing.T) {
	r := releaseRepo(t)
	var out bytes.Buffer
	w := newTestWriter(r, nil, nil, output.NewDryRun(&out))
	if err := w.Write(preparedAt(t, r, releases())); err != nil {
		t.Fatal(err)
	}
	assertUntouched(t, r)
	changes := w.Changes()
	if len(changes) != 8 {
		t.Fatalf("changes = %d, want 8", len(changes))
	}
	if c := changes[0]; c.File != "libs/a/CHANGELOG.md" || !strings.HasPrefix(string(c.Before), "# Changelog\n\n## v0.1.0") ||
		!strings.Contains(string(c.After), "## v0.2.0") {
		t.Errorf("first change = %s\n%s\n%s", c.File, c.Before, c.After)
	}
	if c := changes[7]; c.File != planfile.FileName || c.Before != nil {
		t.Errorf("last change = %s, before %q", c.File, c.Before)
	}
	if !strings.HasPrefix(out.String(), "would write libs/a/CHANGELOG.md\n") || !strings.HasSuffix(out.String(), "would write .toleo/release.yaml\n") {
		t.Errorf("dry run printed:\n%s", out.String())
	}
}

func TestWriteRefusesAGoModTheGuardRejectsAndWritesNothing(t *testing.T) {
	r := releaseRepo(t)
	r.Write("libs/c/go.mod", "module example.com/c\n\ngo 1.22\n\nrequire example.com/b v0.1.0\n\nreplace example.com/x => ../x\n")
	r.Commit("chore: replace", ".")
	w := newTestWriter(r, nil, nil, output.Real{})
	err := w.Write(preparedAt(t, r, releases()))
	var ge *GuardError
	if !errors.As(err, &ge) {
		t.Fatalf("err = %v, want a GuardError", err)
	}
	want := "the release is not fit to be tagged:\n" +
		"  libs/c: local-path: replace example.com/x => ../x\n" +
		"  libs/c: replace-directive: replace example.com/x => ../x"
	if err.Error() != want {
		t.Errorf("err =\n%s\nwant\n%s", err, want)
	}
	if ge.Violations[0].ID != guard.LocalPath {
		t.Errorf("violations = %+v", ge.Violations)
	}
	if len(w.Changes()) != 0 {
		t.Errorf("changes = %+v, want none", w.Changes())
	}
	assertUntouched(t, r)
}

func TestWriteReportsTheGuardNotTidyForAReplaceDirectiveTidyCannotResolve(t *testing.T) {
	r := releaseRepo(t)
	r.Write("libs/c/go.mod", "module example.com/c\n\ngo 1.22\n\nrequire example.com/b v0.1.0\n\nreplace example.com/x => ../x\n")
	r.Commit("chore: replace", ".")
	w := NewWriter(r.Path(), r.Runner(), func(context.Context, language.Cmd) ([]byte, error) {
		return nil, errors.New("go: example.com/x: no such directory")
	}, output.Real{})
	err := w.Write(preparedAt(t, r, releases()))
	var ge *GuardError
	if !errors.As(err, &ge) {
		t.Fatalf("err = %v, want a GuardError and not a tidy error", err)
	}
	assertUntouched(t, r)
}

func TestWriteFailsWhenGitFails(t *testing.T) {
	for _, step := range []string{
		`^tag --list libs/b/`,
		`^rev-parse --path-format=absolute`,
		`^init -q --bare`,
		`^read-tree`,
		`^hash-object`,
		`^--literal-pathspecs ls-files`,
		`^update-index`,
		`^write-tree`,
		`commit-tree`,
		`^ls-tree -r`,
		`^ls-tree --name-only`,
		`archive`,
		`^cat-file blob`,
		`^rev-parse --verify \w+:libs/c$`,
	} {
		t.Run(step, func(t *testing.T) {
			r := releaseRepo(t)
			w := newTestWriter(r, regexp.MustCompile(step).MatchString, nil, output.Real{})
			if err := w.Write(preparedAt(t, r, releases())); !errors.Is(err, errInjected) {
				t.Errorf("err = %v, want the injected failure", err)
			}
			if len(w.Changes()) != 0 {
				t.Errorf("changes = %+v, want none", w.Changes())
			}
			assertUntouched(t, r)
		})
	}
}

func TestWriteFailsWhenTheScratchRepositoryFails(t *testing.T) {
	for name, fail := range map[string]map[string]string{
		"temporary directory": {"MkdirTemp": "toleo-release-"},
		"alternates":          {"WriteFile": "alternates"},
		"blob":                {"WriteFile": "/blob"},
		"module zip":          {"WriteFile": "module.zip"},
		"clean up":            {"RemoveAll": ""},
	} {
		t.Run(name, func(t *testing.T) {
			f := &faults{fail: fail}
			r := releaseRepo(t)
			w := newTestWriter(r, nil, f, output.Real{})
			if err := w.Write(preparedAt(t, r, releases())); !errors.Is(err, errInjected) {
				t.Errorf("err = %v, want the injected failure", err)
			}
			assertUntouched(t, r)
		})
	}
}

func TestWriteFailsWhenTheModuleHashesCannotBeRead(t *testing.T) {
	r := releaseRepo(t)
	w := newTestWriter(r, nil, &faults{drop: "module.zip"}, output.Real{})
	if err := w.Write(preparedAt(t, r, releases())); err == nil {
		t.Error("Write succeeded without the module zip")
	}
	assertUntouched(t, r)
}

func TestWriteFailsWhenAModuleZipCannotBeBuilt(t *testing.T) {
	r := releaseRepo(t)
	rels := releases()[:1]
	rels[0].Version = "not-a-version"
	if err := newTestWriter(r, nil, nil, output.Real{}).Write(preparedAt(t, r, rels)); err == nil {
		t.Error("Write succeeded with an invalid version")
	}
	assertUntouched(t, r)
}

func TestWriteFailsOnAReleaseOutsideTheWorkspace(t *testing.T) {
	r := releaseRepo(t)
	rels := []Release{{Dir: "libs/z", Module: "example.com/z", Version: "v0.1.0", Notes: "## v0.1.0 - 2026-12-01\n"}}
	err := newTestWriter(r, nil, nil, output.Real{}).Write(preparedAt(t, r, rels))
	if err == nil || err.Error() != "release libs/z: not a workspace module" {
		t.Errorf("err = %v", err)
	}
	assertUntouched(t, r)
}

func TestWriteFailsWhenAGoModCannotBeRead(t *testing.T) {
	r := releaseRepo(t)
	p := preparedAt(t, r, releases())
	ws, err := workspace.Load(fstest.MapFS{"libs/x/go.mod": {Data: []byte("module example.com/x\n")}},
		config.Config{Modules: []config.Module{{Path: "libs/x"}}})
	if err != nil {
		t.Fatal(err)
	}
	p.Workspace = ws
	p.Result.Releases = []Release{{Dir: "libs/x", Module: "example.com/x", Version: "v0.1.0"}}
	if err := newTestWriter(r, nil, nil, output.Real{}).Write(p); err == nil {
		t.Error("Write succeeded without the go.mod")
	}
}

func TestWriteFailsWhenTheRewrittenWorkspaceCannotBeLoaded(t *testing.T) {
	r := releaseRepo(t)
	p := preparedAt(t, r, releases())
	p.Config.Modules = append(p.Config.Modules, config.Module{Path: "libs/missing"})
	if err := newTestWriter(r, nil, nil, output.Real{}).Write(p); err == nil {
		t.Error("Write succeeded with a module without a go.mod")
	}
}

func TestWriteFailsWhenAWorkingTreeFileCannotBeRead(t *testing.T) {
	for _, name := range []string{"libs/a/CHANGELOG.md", "libs/b/go.sum", planfile.FileName} {
		t.Run(name, func(t *testing.T) {
			r := releaseRepo(t)
			full := filepath.Join(r.Path(), filepath.FromSlash(name))
			if err := os.RemoveAll(full); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(full, 0o750); err != nil {
				t.Fatal(err)
			}
			if err := newTestWriter(r, nil, nil, output.Real{}).Write(preparedAt(t, r, releases())); err == nil {
				t.Errorf("Write succeeded with %s a directory", name)
			}
		})
	}
}

func TestWriteLeavesNothingBehindWhenAFileCannotBeWritten(t *testing.T) {
	for name, fail := range map[string]map[string]string{
		"go.mod":         {"CreateFile": "libs/c/go.mod" + tempSuffix},
		"plan":           {"CreateFile": "release.yaml" + tempSuffix},
		"plan directory": {"Mkdir": ".toleo"},
	} {
		t.Run(name, func(t *testing.T) {
			f := &faults{fail: fail}
			r := releaseRepo(t)
			w := newTestWriter(r, nil, f, output.Real{})
			if err := w.Write(preparedAt(t, r, releases())); !errors.Is(err, errInjected) {
				t.Errorf("err = %v, want the injected failure", err)
			}
			if len(w.Changes()) != 8 {
				t.Errorf("changes = %d, want the 8 computed", len(w.Changes()))
			}
			assertUntouched(t, r)
			// git status does not list an empty directory.
			if _, err := os.Stat(filepath.Join(r.Path(), ".toleo")); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("plan directory left behind: %v", err)
			}
		})
	}
}

func TestWriteDoesNotWriteThroughASymlinkAtATemporaryName(t *testing.T) {
	r := releaseRepo(t)
	target := filepath.Join(t.TempDir(), "outside")
	if err := os.WriteFile(target, []byte("keep\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := "libs/a/" + changelogName + tempSuffix
	if err := os.Symlink(target, filepath.Join(r.Path(), filepath.FromSlash(link))); err != nil {
		t.Fatal(err)
	}
	r.Commit("chore: link", ".")

	err := newTestWriter(r, nil, nil, output.Real{}).Write(preparedAt(t, r, releases()))
	if !errors.Is(err, fs.ErrExist) {
		t.Errorf("err = %v, want the temporary name refused", err)
	}
	if data, err := os.ReadFile(target); err != nil || string(data) != "keep\n" {
		t.Errorf("target = %q, %v, want it unchanged", data, err)
	}
	assertUntouched(t, r)
}

type brokenFile struct{}

func (brokenFile) Write([]byte) (int, error) { return 0, errInjected }
func (brokenFile) Close() error              { return nil }

func TestANewFileThatCannotBeFilledIsRemoved(t *testing.T) {
	name := filepath.Join(t.TempDir(), "new")
	if err := os.WriteFile(name, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := fill(brokenFile{}, name, []byte("x")); !errors.Is(err, errInjected) {
		t.Errorf("err = %v, want the injected failure", err)
	}
	if _, err := os.Stat(name); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("file left behind: %v", err)
	}
}

func TestWritePutsBackTheRenamedFilesWhenARenameFails(t *testing.T) {
	r := releaseRepo(t)
	w := newTestWriter(r, nil, &faults{fail: map[string]string{"Rename": "libs/c/go.sum"}}, output.Real{})
	if err := w.Write(preparedAt(t, r, releases())); !errors.Is(err, errInjected) {
		t.Errorf("err = %v, want the injected failure", err)
	}
	assertUntouched(t, r)
}

func TestWriteReportsAFailureToPutBackAFile(t *testing.T) {
	for name, fail := range map[string]map[string]string{
		"rewrite": {"Rename": "libs/c/go.sum", "WriteFile": "libs/a/CHANGELOG.md"},
		"remove":  {"Rename": planfile.FileName, "Remove": "libs/b/CHANGELOG.md"},
	} {
		t.Run(name, func(t *testing.T) {
			r := releaseRepo(t)
			w := newTestWriter(r, nil, &faults{fail: fail}, output.Real{})
			err := w.Write(preparedAt(t, r, releases()))
			if n := strings.Count(err.Error(), errInjected.Error()); n != 2 {
				t.Errorf("err = %v, want the failed rename and the failed put-back", err)
			}
		})
	}
}

func TestStagingOpensTheWorkingTree(t *testing.T) {
	s := &staging{base: fstest.MapFS{"a": {Data: []byte("x")}}, at: map[string]int{}}
	s.add(Change{File: "a", Before: []byte("x"), After: []byte("y")})
	if data, err := fs.ReadFile(s, "a"); err != nil || string(data) != "y" {
		t.Errorf("ReadFile = %q, %v, want the staged content", data, err)
	}
	f, err := s.Open("a")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if info, err := f.Stat(); err != nil || info.Size() != 1 {
		t.Errorf("Stat = %v, %v", info, err)
	}
}

// scriptedGit is a git runner that records each command and answers it from out, keyed by
// an argument of the command. A command with an argument equal to fail fails.
type scriptedGit struct {
	out  map[string]string
	fail string
	cmds []string
}

func (g *scriptedGit) run(_ string, args ...string) ([]byte, error) {
	cmd := strings.Join(args, " ")
	g.cmds = append(g.cmds, cmd)
	if slices.Contains(args, g.fail) {
		return nil, errInjected
	}
	for _, a := range args {
		if out, ok := g.out[a]; ok {
			return []byte(out), nil
		}
	}
	return nil, nil
}

func scratchWith(t *testing.T, g *scriptedGit) *scratch {
	return &scratch{w: &Writer{root: t.TempDir(), fsys: fstest.MapFS{}, run: g.run, files: osFiles{}}, dir: t.TempDir(), staged: map[string][]byte{}}
}

func TestScratchCommitStagesEachChangeOnce(t *testing.T) {
	g := &scriptedGit{out: map[string]string{"hash-object": "blob\n", "write-tree": "tree\n", "commit-tree": "commit\n"}}
	sc := scratchWith(t, g)
	changes := []Change{{File: "x", After: []byte("x")}, {File: "y", After: []byte("y")}}
	for n := 1; n <= len(changes); n++ {
		if got, err := sc.commit(changes[:n]); err != nil || got != "commit" {
			t.Fatalf("commit = %q, %v", got, err)
		}
	}
	var staged []string
	for _, cmd := range g.cmds {
		if strings.HasPrefix(cmd, "update-index") {
			staged = append(staged, cmd[strings.LastIndex(cmd, ",")+1:])
		}
	}
	if !slices.Equal(staged, []string{"x", "y"}) {
		t.Errorf("staged %q, want each change once", staged)
	}
}

func TestScratchCommitRestagesAFileChangedAfterACommit(t *testing.T) {
	g := &scriptedGit{out: map[string]string{"hash-object": "blob\n", "write-tree": "tree\n", "commit-tree": "commit\n"}}
	sc := scratchWith(t, g)
	changes := []Change{{File: "x", After: []byte("x")}, {File: "y", After: []byte("y")}}
	if _, err := sc.commit(changes); err != nil {
		t.Fatal(err)
	}
	changes[0].After = []byte("sealed")
	if _, err := sc.commit(changes); err != nil {
		t.Fatal(err)
	}
	var staged []string
	for _, cmd := range g.cmds {
		if strings.HasPrefix(cmd, "update-index") {
			staged = append(staged, cmd[strings.LastIndex(cmd, ",")+1:])
		}
	}
	if !slices.Equal(staged, []string{"x", "y", "x"}) {
		t.Errorf("staged %q, want x restaged with its new content and y once", staged)
	}
}

func TestScratchCommitReturnsNoCommitOnAFailure(t *testing.T) {
	for _, fail := range []string{"hash-object", "write-tree", "commit-tree"} {
		t.Run(fail, func(t *testing.T) {
			g := &scriptedGit{fail: fail, out: map[string]string{"hash-object": "blob\n", "write-tree": "tree\n", "commit-tree": "commit\n"}}
			got, err := scratchWith(t, g).commit([]Change{{File: "x", After: []byte("x")}})
			if !errors.Is(err, errInjected) || got != "" {
				t.Errorf("commit = %q, %v, want no commit and the injected failure", got, err)
			}
		})
	}
}

func TestScratchHasRootLicenseIsFalseOnAFailure(t *testing.T) {
	g := &scriptedGit{fail: "ls-tree", out: map[string]string{"ls-tree": rootLicense + "\n"}}
	if ok, err := scratchWith(t, g).hasRootLicense("HEAD"); !errors.Is(err, errInjected) || ok {
		t.Errorf("hasRootLicense = %v, %v, want false and the injected failure", ok, err)
	}
}

func TestGenericReleaseWritesOnlyItsChangelogAndThePlan(t *testing.T) {
	r := releaseRepo(t)
	r.Write(".toleo.yaml", writeConfig+"  - path: docs\n    language: generic\n    tag_prefix: docs/\n")
	r.Write("docs/index.md", "hi\n")
	r.Commit("chore: add docs", ".")
	r.Tag("docs/v2.0.0")
	rel := Release{Dir: "docs", Module: "docs", Previous: "v2.0.0", Version: "v2.1.0", Level: 0,
		Reason: planfile.ReasonChanged, Notes: "## v2.1.0 - 2026-12-01\n\n### Features\n\n- add a page (abc1234)\n"}
	p := preparedAt(t, r, []Release{rel})

	if err := newTestWriter(r, nil, nil, output.Real{}).Write(p); err != nil {
		t.Fatal(err)
	}
	var changed []string
	for _, line := range strings.Split(strings.TrimSpace(r.Run("status", "--porcelain", "--untracked-files=all")), "\n") {
		changed = append(changed, strings.TrimSpace(line[2:]))
	}
	slices.Sort(changed)
	if want := []string{".toleo/release.yaml", "docs/CHANGELOG.md"}; !slices.Equal(changed, want) {
		t.Errorf("changed files = %v, want %v", changed, want)
	}
	if got := readFile(t, r, ".toleo/release.yaml"); !strings.Contains(got, "version: v2.1.0") {
		t.Errorf("plan = %q, want the docs release", got)
	}
}

func TestTypeScriptReleaseStagesTheManifestsTheSpecifierAndTheLockfile(t *testing.T) {
	r := releaseRepo(t)
	r.Write(".toleo.yaml", writeConfig+"  - path: packages/a\n    language: typescript\n    tag_prefix: packages/a/\n"+
		"  - path: packages/b\n    language: typescript\n    tag_prefix: packages/b/\n")
	r.Write("package.json", "{\n  \"name\": \"root\",\n  \"private\": true,\n  \"workspaces\": [\"packages/*\"]\n}\n")
	r.Write("package-lock.json", `{
  "name": "root",
  "lockfileVersion": 3,
  "packages": {
    "packages/a": {
      "name": "@acme/a",
      "version": "1.2.0"
    },
    "packages/b": {
      "name": "@acme/b",
      "version": "1.0.0",
      "dependencies": {
        "@acme/a": "^1.2.0"
      }
    }
  }
}
`)
	r.Write("packages/a/package.json", "{\n  \"name\": \"@acme/a\",\n  \"version\": \"1.2.0\"\n}\n")
	r.Write("packages/b/package.json", "{\n  \"name\": \"@acme/b\",\n  \"version\": \"1.0.0\",\n  \"dependencies\": {\n    \"@acme/a\": \"^1.2.0\"\n  }\n}\n")
	r.Commit("chore: add the workspace", ".")
	r.Tag("packages/a/v1.2.0")
	r.Tag("packages/b/v1.0.0")
	rels := []Release{
		{Dir: "packages/a", Module: "@acme/a", Previous: "v1.2.0", Version: "v1.3.0", Level: 0,
			Reason: planfile.ReasonChanged, Notes: "## v1.3.0 - 2026-12-01\n\n### Features\n\n- add thing (abc1234)\n"},
		{Dir: "packages/b", Module: "@acme/b", Previous: "v1.0.0", Version: "v1.0.1", Level: 1,
			Reason: planfile.ReasonCascade, Notes: "## v1.0.1 - 2026-12-01\n\n### Other changes\n\n- Require @acme/a v1.3.0\n"},
	}
	p := preparedAt(t, r, rels)

	if err := newTestWriter(r, nil, nil, output.Real{}).Write(p); err != nil {
		t.Fatal(err)
	}
	var changed []string
	for _, line := range strings.Split(strings.TrimSpace(r.Run("status", "--porcelain", "--untracked-files=all")), "\n") {
		changed = append(changed, strings.TrimSpace(line[2:]))
	}
	slices.Sort(changed)
	want := []string{".toleo/release.yaml", "package-lock.json", "packages/a/CHANGELOG.md", "packages/a/package.json",
		"packages/b/CHANGELOG.md", "packages/b/package.json"}
	if !slices.Equal(changed, want) {
		t.Errorf("changed files = %v, want %v", changed, want)
	}
	if got := readFile(t, r, "packages/a/package.json"); !strings.Contains(got, `"version": "1.3.0"`) {
		t.Errorf("packages/a/package.json = %q", got)
	}
	if got := readFile(t, r, "packages/b/package.json"); !strings.Contains(got, `"version": "1.0.1"`) || !strings.Contains(got, `"@acme/a": "^1.3.0"`) {
		t.Errorf("packages/b/package.json = %q", got)
	}
	lock := readFile(t, r, "package-lock.json")
	for _, s := range []string{`"version": "1.3.0"`, `"version": "1.0.1"`, `"@acme/a": "^1.3.0"`} {
		if !strings.Contains(lock, s) {
			t.Errorf("package-lock.json lacks %s:\n%s", s, lock)
		}
	}
	if strings.Contains(lock, "1.2.0") || strings.Contains(lock, `"version": "1.0.0"`) {
		t.Errorf("package-lock.json keeps a replaced version:\n%s", lock)
	}
	assertWritten(t, r, planfile.Written{Path: "package-lock.json"})
}

func TestTheGoSumOfADependentHashesAGoModuleWithTheLockfileSealedInIt(t *testing.T) {
	tests := map[string]struct {
		level          int
		manifest, lock string
	}{
		"a package at the level of the Go module": {
			manifest: `{"name": "@acme/a", "version": "1.1.0"}`,
			lock:     `{"name": "@acme/a", "version": "1.1.0"}`,
		},
		"a package above the level of the Go module": {
			level:    1,
			manifest: `{"name": "@acme/a", "version": "1.1.0", "dependencies": {"@acme/z": "^1.1.0"}}`,
			lock:     `{"name": "@acme/a", "version": "1.1.0", "dependencies": {"@acme/z": "^1.1.0"}}`,
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			r := gittest.NewRepo(t)
			for name, content := range map[string]string{
				".toleo.yaml": `version: 1
modules:
  - path: svc
    language: go
  - path: web
    language: go
  - path: web/packages/a
    language: typescript
  - path: web/packages/z
    language: typescript
`,
				"svc/go.mod":                  "module example.com/svc\n\ngo 1.22\n\nrequire example.com/web v0.1.0\n",
				"svc/go.sum":                  strings.ReplaceAll(sumA1, "example.com/a", "example.com/web"),
				"web/go.mod":                  "module example.com/web\n\ngo 1.22\n",
				"web/package.json":            `{"name": "root", "private": true, "workspaces": ["packages/*"]}`,
				"web/package-lock.json":       `{"name": "root", "lockfileVersion": 3, "packages": {"": {"name": "root"}, "packages/a": ` + tt.lock + `, "packages/z": {"name": "@acme/z", "version": "1.1.0"}}}`,
				"web/packages/a/package.json": tt.manifest,
				"web/packages/z/package.json": `{"name": "@acme/z", "version": "1.1.0"}`,
			} {
				r.Write(name, content)
			}
			r.Commit("chore: start", ".")
			web := Release{Dir: "web", Module: "example.com/web", Previous: "v0.1.0", Version: "v0.2.0", Level: 0, Reason: planfile.ReasonChanged, Notes: "## v0.2.0\n"}
			svc := Release{Dir: "svc", Module: "example.com/svc", Previous: "v0.1.0", Version: "v0.2.0", Level: 1, Reason: planfile.ReasonCascade, Notes: "## v0.2.0\n"}
			a := Release{Dir: "web/packages/a", Module: "@acme/a", Previous: "v1.1.0", Version: "v1.2.0", Level: tt.level, Reason: planfile.ReasonChanged, Notes: "## v1.2.0\n"}
			rels := []Release{web, a, svc}
			p := preparedAt(t, r, rels)
			levels, err := p.Workspace.Levels()
			if err != nil {
				t.Fatal(err)
			}
			for _, rel := range rels {
				if !slices.Contains(levels[rel.Level], p.Workspace.Module(rel.Dir)) {
					t.Fatalf("%s is not at level %d of the workspace", rel.Dir, rel.Level)
				}
			}
			if err := newTestWriter(r, nil, nil, output.Real{}).Write(p); err != nil {
				t.Fatal(err)
			}
			r.Commit("chore: release", ".")

			if lock := readFile(t, r, "web/package-lock.json"); !strings.Contains(lock, `"version": "1.2.0"`) {
				t.Fatalf("web/package-lock.json is not sealed: %s", lock)
			}
			if got, want := readFile(t, r, "svc/go.sum"), goSumLines(t, r, "web", "example.com/web", "v0.2.0"); got != want {
				t.Errorf("svc/go.sum =\n%s\nwant the hashes of web as committed\n%s", got, want)
			}
		})
	}
}
