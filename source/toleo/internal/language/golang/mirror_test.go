package golang

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"hash/crc32"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"golang.org/x/mod/sumdb/dirhash"

	cli "go.vipengele.org/cli/core"
	"go.vipengele.org/cli/spec"

	"github.com/pedromvgomes/toleo/internal/git"
	"github.com/pedromvgomes/toleo/internal/git/gittest"
	"github.com/pedromvgomes/toleo/internal/gosum"
	"github.com/pedromvgomes/toleo/internal/language"
	"github.com/pedromvgomes/toleo/internal/language/generic"
	"github.com/pedromvgomes/toleo/internal/language/gomod"
	"github.com/pedromvgomes/toleo/internal/language/languagetest"
	"github.com/pedromvgomes/toleo/internal/output"
	"github.com/pedromvgomes/toleo/internal/planfile"
)

// mirrorConfig holds a and b, Go modules the plan releases, c, a Go module
// distributed as assets, d, a generic folder, and e, a Go module the plan
// does not release.
const mirrorConfig = `version: 1
modules:
  - path: a
    language: go
  - path: b
    language: go
  - path: c
    language: go
    distribution: assets
  - path: d
    language: generic
  - path: e
    language: go
`

// mirrorFiles are the files of the repository before the plan is committed.
// a has no LICENSE of its own; b has one.
func mirrorFiles() map[string]string {
	return map[string]string{
		".toleo.yaml": mirrorConfig,
		"LICENSE":     "the root license\n",
		"a/go.mod":    "module example.com/a\n\ngo 1.26\n",
		"a/a.go":      "package a\n",
		"a/sub/x.go":  "package sub\n",
		"b/go.mod":    "module example.com/b\n\ngo 1.26\n",
		"b/b.go":      "package b\n",
		"b/LICENSE":   "b's own license\n",
		"c/go.mod":    "module example.com/c\n\ngo 1.26\n",
		"d/README.md": "a folder\n",
		"e/go.mod":    "module example.com/e\n\ngo 1.26\n",
	}
}

// mirrorRepo is a repository whose release plan releases a and b at v0.2.0,
// committed at commit, with a later commit at HEAD that does not touch the
// plan.
type mirrorRepo struct {
	repo   *gittest.Repo
	git    git.Git
	commit string
}

// mirrorOptions change the repository newMirrorRepo builds.
type mirrorOptions struct {
	// files change the files before the first commit.
	files func(map[string]string)
	// plan changes the plan before it is committed. Its trees are the trees
	// of a and b at the first commit.
	plan func(*string)
	// noPlan commits no plan.
	noPlan bool
}

func newMirrorRepo(t *testing.T, o mirrorOptions) mirrorRepo {
	t.Helper()
	languagetest.Use(t, gomod.Loader{}, generic.Loader{})
	files := mirrorFiles()
	if o.files != nil {
		o.files(files)
	}
	r := gittest.NewRepo(t)
	for _, name := range slices.Sorted(maps.Keys(files)) {
		r.Write(name, files[name])
	}
	r.Commit("feat: modules", ".")
	commit := ""
	if !o.noPlan {
		plan := "version: 1\nreleases:\n" +
			"  - path: a\n    module: example.com/a\n    version: v0.2.0\n    level: 0\n    tree: " + r.Run("rev-parse", "HEAD:a") + "\n    reason: changed\n" +
			"  - path: b\n    module: example.com/b\n    version: v0.2.0\n    level: 0\n    tree: " + r.Run("rev-parse", "HEAD:b") + "\n    reason: changed\n"
		if o.plan != nil {
			o.plan(&plan)
		}
		r.Write(planfile.FileName, plan)
		commit = r.Commit("chore(release): a and b", ".")
	}
	r.Write("e/e.go", "package e\n")
	r.Commit("feat(e): after the release", ".")
	return mirrorRepo{repo: r, git: r.Git(), commit: commit}
}

// export exports module into out, a directory that does not exist yet.
func (m mirrorRepo) export(t *testing.T, module string, eff output.Effects) (Export, string, error) {
	t.Helper()
	return m.exportAt(t, module, "", eff)
}

// exportAt is export from the release commit rev, "" for the last commit
// that touched the plan.
func (m mirrorRepo) exportAt(t *testing.T, module, rev string, eff output.Effects) (Export, string, error) {
	t.Helper()
	out := filepath.Join(t.TempDir(), "mirror")
	rep, err := export(m.git, m.repo.Runner(), exportOptions{Dir: m.repo.Path(), Module: module, Out: out, Commit: rev, Effects: eff})
	return rep, out, err
}

// readTree returns every file under dir, by slash-separated path relative to
// it.
func readTree(t *testing.T, dir string) map[string]string {
	t.Helper()
	got := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(p)
		rel, _ := filepath.Rel(dir, p)
		got[filepath.ToSlash(rel)] = string(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// commitSnapshot is the snapshot of a commit of a real repository, as the
// release flow hands one to Seal.
type commitSnapshot struct {
	archive fs.FS
	git     git.Git
	commit  string
	scratch string
}

func (s commitSnapshot) Archive() fs.FS { return s.archive }

func (s commitSnapshot) ReadFile(name string) ([]byte, error) { return s.git.ShowFile(s.commit, name) }

func (s commitSnapshot) WriteScratch(name string, data []byte) (string, error) {
	p := filepath.Join(s.scratch, name)
	return p, os.WriteFile(p, data, 0o600)
}

func TestExportWritesTheFilesOfTheHashedModuleZip(t *testing.T) {
	m := newMirrorRepo(t, mirrorOptions{})
	rep, out, err := m.export(t, "./a/", output.Real{})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"go.mod":   "module example.com/a\n\ngo 1.26\n",
		"a.go":     "package a\n",
		"sub/x.go": "package sub\n",
		"LICENSE":  "the root license\n",
	}
	if got := readTree(t, out); !maps.Equal(got, want) {
		t.Errorf("files = %v, want %v", got, want)
	}
	if rep.Path != "a" || rep.Module != "example.com/a" || rep.Version != "v0.2.0" || rep.Commit != m.commit ||
		rep.Out != out || !rep.Released || rep.DryRun {
		t.Errorf("report = %+v", rep)
	}

	dirSum, err := dirhash.HashDir(out, "example.com/a@v0.2.0", dirhash.Hash1)
	if err != nil {
		t.Fatal(err)
	}
	if dirSum != rep.Sum {
		t.Errorf("the written files hash to %s, the report says %s", dirSum, rep.Sum)
	}

	archive, err := gosum.ArchiveWithRunner(m.repo.Runner(), m.repo.Path(), m.commit)
	if err != nil {
		t.Fatal(err)
	}
	snap := commitSnapshot{archive: archive, git: m.git, commit: m.commit, scratch: t.TempDir()}
	sealed, err := entry(snap, language.Unit{Dir: "a", Name: "example.com/a", Version: "v0.2.0"})
	if err != nil {
		t.Fatal(err)
	}
	if sealed.ZipHash != rep.Sum || sealed.ModHash != rep.GoModSum {
		t.Errorf("export reports %s and %s, a release seals %s and %s", rep.Sum, rep.GoModSum, sealed.ZipHash, sealed.ModHash)
	}
}

func TestExportKeepsTheModulesOwnLICENSE(t *testing.T) {
	m := newMirrorRepo(t, mirrorOptions{})
	_, out, err := m.export(t, "b", output.Real{})
	if err != nil {
		t.Fatal(err)
	}
	if got := readTree(t, out)["LICENSE"]; got != "b's own license\n" {
		t.Errorf("LICENSE = %q, want b's own", got)
	}
}

func TestExportWritesIntoAnEmptyDirectory(t *testing.T) {
	m := newMirrorRepo(t, mirrorOptions{})
	out := t.TempDir()
	if _, err := export(m.git, m.repo.Runner(), exportOptions{Dir: m.repo.Path(), Module: "a", Out: out, Effects: output.Real{}}); err != nil {
		t.Fatal(err)
	}
	if len(readTree(t, out)) != 4 {
		t.Errorf("files = %v", readTree(t, out))
	}
}

func TestExportExportsAModuleWhoseTagExists(t *testing.T) {
	m := newMirrorRepo(t, mirrorOptions{})
	m.repo.Run("tag", "a/v0.2.0", m.commit)
	rep, out, err := m.export(t, "a", output.Real{})
	if err != nil || !rep.Released || len(readTree(t, out)) != 4 {
		t.Errorf("export = %+v, %v", rep, err)
	}
}

func TestExportRefusesATreeThatDriftedFromThePlan(t *testing.T) {
	m := newMirrorRepo(t, mirrorOptions{plan: func(p *string) {
		*p = strings.Replace(*p, "tree: ", "tree: 0000000000000000000000000000000000000000\n    #", 1)
	}})
	m.repo.Run("tag", "a/v0.2.0", m.commit)
	_, out, err := m.export(t, "a", output.Real{})
	wantCode(t, err, CodeDrift, "a has tree", "the plan recorded 0000000000000000000000000000000000000000")
	if _, err := os.Stat(out); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("out exists after a refusal: %v", err)
	}
}

func TestExportRefusesAGoModTheArchiveConverts(t *testing.T) {
	m := newMirrorRepo(t, mirrorOptions{files: func(f map[string]string) { f[".gitattributes"] = "*.mod text eol=crlf\n" }})
	_, _, err := m.export(t, "a", output.Real{})
	wantCode(t, err, CodeDrift, "a/go.mod", ".gitattributes")
}

func TestExportOfAModuleThePlanDoesNotReleaseWritesNothing(t *testing.T) {
	m := newMirrorRepo(t, mirrorOptions{})
	rep, out, err := m.export(t, "e", output.Real{})
	if err != nil {
		t.Fatal(err)
	}
	if rep.Released || rep.Module != "example.com/e" || rep.Version != "" || rep.Sum != "" || rep.Commit != m.commit {
		t.Errorf("report = %+v", rep)
	}
	if _, err := os.Stat(out); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("out exists: %v", err)
	}
}

// laterRelease commits a plan that releases only b, as a release that merged
// after the one in m.commit does.
func (m mirrorRepo) laterRelease(t *testing.T) {
	t.Helper()
	m.repo.Write(planfile.FileName, "version: 1\nreleases:\n"+
		"  - path: b\n    module: example.com/b\n    version: v0.3.0\n    level: 0\n    tree: "+m.repo.Run("rev-parse", "HEAD:b")+"\n    reason: changed\n")
	m.repo.Commit("chore(release): b", ".")
}

func TestExportWithACommitReadsThatReleaseAfterALaterOneMerged(t *testing.T) {
	m := newMirrorRepo(t, mirrorOptions{})
	m.laterRelease(t)
	rep, out, err := m.exportAt(t, "a", m.commit, output.Real{})
	if err != nil || !rep.Released || rep.Commit != m.commit || rep.Version != "v0.2.0" || len(readTree(t, out)) == 0 {
		t.Errorf("report = %+v, %v; want a written from %s", rep, err, m.commit)
	}
}

func TestExportWithoutACommitReadsTheLatestRelease(t *testing.T) {
	m := newMirrorRepo(t, mirrorOptions{})
	m.laterRelease(t)
	rep, _, err := m.export(t, "a", output.Real{})
	if err != nil || rep.Released {
		t.Errorf("report = %+v, %v; want nothing exported for a module the latest plan does not release", rep, err)
	}
}

func TestExportWithACommitRefusesAPlanThatDoesNotReleaseTheModule(t *testing.T) {
	m := newMirrorRepo(t, mirrorOptions{})
	_, out, err := m.exportAt(t, "e", m.commit, output.Real{})
	wantCode(t, err, CodePlan, "does not release e")
	if _, err := os.Stat(out); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("out exists: %v", err)
	}
}

func TestExportWithACommitRefusesACommitThatIsNotAReleaseCommit(t *testing.T) {
	m := newMirrorRepo(t, mirrorOptions{})
	_, out, err := m.exportAt(t, "a", "HEAD", output.Real{})
	wantCode(t, err, CodePlan, "not a release commit", m.commit)
	wantNoPlan(t, m.git, "HEAD")
	if _, err := os.Stat(out); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("out exists: %v", err)
	}
}

func TestExportWithACommitReportsItAsAFullRevision(t *testing.T) {
	m := newMirrorRepo(t, mirrorOptions{})
	rep, _, err := m.exportAt(t, "a", m.commit[:10], output.Real{})
	if err != nil || rep.Commit != m.commit {
		t.Errorf("report = %+v, %v; want commit %s", rep, err, m.commit)
	}
}

func TestExportWithACommitRefusesACommitWhosePlanHistoryAShallowCheckoutCutsOff(t *testing.T) {
	m := newMirrorRepo(t, mirrorOptions{})
	clone := filepath.Join(t.TempDir(), "clone")
	if out, err := exec.Command("git", "clone", "-q", "--depth", "2", "file://"+m.repo.Path(), clone).CombinedOutput(); err != nil {
		t.Fatalf("git clone: %v: %s", err, out)
	}
	g := git.NewWithRunner(clone, git.RunGit)
	for _, rev := range []string{m.commit, "HEAD"} {
		_, _, _, err := releasePlan(g, rev)
		wantCode(t, err, CodeGit, "cut off by a shallow checkout", "--commit "+rev)
		wantNoPlan(t, g, rev)
	}
}

func TestExportWithACommitRefusesAnUnknownRevision(t *testing.T) {
	m := newMirrorRepo(t, mirrorOptions{})
	_, _, err := m.exportAt(t, "a", "nowhere", output.Real{})
	wantCode(t, err, CodeGit, "resolve --commit nowhere")
	wantNoPlan(t, m.git, "nowhere")
}

func TestExportWithACommitRefusesACommitWithoutAPlan(t *testing.T) {
	m := newMirrorRepo(t, mirrorOptions{})
	first := m.repo.Run("rev-list", "--max-parents=0", "HEAD")
	_, _, err := m.exportAt(t, "a", strings.TrimSpace(first), output.Real{})
	wantCode(t, err, CodePlan, "no "+planfile.FileName)
}

func TestExportDryRunWritesNothingAndReportsTheHashes(t *testing.T) {
	m := newMirrorRepo(t, mirrorOptions{})
	written, _, err := m.export(t, "a", output.Real{})
	if err != nil {
		t.Fatal(err)
	}
	var printed bytes.Buffer
	dry := output.NewDryRun(&printed)
	rep, out, err := m.export(t, "a", dry)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(out); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a dry run created out: %v", err)
	}
	if !rep.DryRun || rep.Sum != written.Sum || rep.GoModSum != written.GoModSum {
		t.Errorf("dry run = %+v, want the hashes %s and %s", rep, written.Sum, written.GoModSum)
	}
	if got := dry.Descriptions(); len(got) != 1 || !strings.Contains(got[0], "example.com/a@v0.2.0") {
		t.Errorf("planned = %v", got)
	}
}

func TestExportUsageErrors(t *testing.T) {
	m := newMirrorRepo(t, mirrorOptions{})
	full := t.TempDir()
	if err := os.WriteFile(filepath.Join(full, "stale"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	tests := map[string]struct {
		module, out string
		want        string
	}{
		"no module":             {"", "out", "required"},
		"no out":                {"a", "", "required"},
		"module at the root":    {".", "out", "repository root"},
		"module at ./":          {"./", "out", "repository root"},
		"out not empty":         {"a", full, "not empty"},
		"out a file":            {"a", file, "not a directory"},
		"not a module":          {"nowhere", "out", "nowhere, which is not a module"},
		"not a Go module":       {"d", "out", "d is a generic module"},
		"distributed as assets": {"c", "out", "c is distributed as assets"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			out := tt.out
			if out == "out" {
				out = filepath.Join(t.TempDir(), "out")
			}
			_, err := export(m.git, m.repo.Runner(), exportOptions{Dir: m.repo.Path(), Module: tt.module, Out: out, Effects: output.Real{}})
			wantCode(t, err, CodeUsage, tt.want)
		})
	}
}

func TestExportRefusesARepositoryWithoutAPlan(t *testing.T) {
	m := newMirrorRepo(t, mirrorOptions{noPlan: true})
	_, _, err := m.export(t, "a", output.Real{})
	wantCode(t, err, CodePlan, "no "+planfile.FileName)
	wantNoPlan(t, m.git, "")
}

// wantNoPlan checks that releasePlan, which fails on g for rev, returns no release commit.
func wantNoPlan(t *testing.T, g git.Git, rev string) {
	t.Helper()
	commit, f, ws, err := releasePlan(g, rev)
	if err == nil || commit != "" || len(f.Releases) != 0 || ws != nil {
		t.Errorf("releasePlan = %q, %+v, %v, %v; want only an error", commit, f, ws, err)
	}
}

func TestExportRefusesAPlanThatDoesNotFitTheReleaseCommit(t *testing.T) {
	tests := map[string]struct {
		o    mirrorOptions
		want string
	}{
		"plan does not parse": {mirrorOptions{plan: func(p *string) { *p = "version: [\n" }}, "parse"},
		"plan names another module": {mirrorOptions{plan: func(p *string) {
			*p = strings.Replace(*p, "module: example.com/a", "module: example.com/other", 1)
		}}, "example.com/other"},
		"configuration does not parse": {mirrorOptions{files: func(f map[string]string) { f[".toleo.yaml"] = "nonsense: true\n" }}, ".toleo.yaml"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			m := newMirrorRepo(t, tt.o)
			_, _, err := m.export(t, "a", output.Real{})
			wantCode(t, err, CodePlan, tt.want)
			wantNoPlan(t, m.git, "")
		})
	}
}

// brokenGit is a git one of whose queries fails when fail says so.
type brokenGit struct {
	git.Git
	fail func(method, arg string) bool
}

func (b brokenGit) ListTree(rev, dir string) ([]string, error) {
	if b.fail("ListTree", dir) {
		return nil, errors.New("ls-tree failed")
	}
	return b.Git.ListTree(rev, dir)
}

func (b brokenGit) ResolveRev(rev string) (string, error) {
	if b.fail("ResolveRev", rev) {
		return "", errors.New("rev-parse failed")
	}
	return b.Git.ResolveRev(rev)
}

func (b brokenGit) LastCommitTouching(name, rev string) (string, error) {
	if b.fail("LastCommitTouching", name) {
		return "", errors.New("log failed")
	}
	return b.Git.LastCommitTouching(name, rev)
}

func (b brokenGit) ShowFile(rev, name string) ([]byte, error) {
	if b.fail("ShowFile", name) {
		return nil, errors.New("cat-file failed")
	}
	return b.Git.ShowFile(rev, name)
}

func (b brokenGit) TreeHash(rev, dir string) (string, error) {
	if b.fail("TreeHash", dir) {
		return "", errors.New("rev-parse failed")
	}
	return b.Git.TreeHash(rev, dir)
}

// failAfter fails method for arg, after skip calls for it have succeeded.
func failAfter(method, arg string, skip int) func(string, string) bool {
	calls := 0
	return func(m, a string) bool {
		if m != method || a != arg {
			return false
		}
		calls++
		return calls > skip
	}
}

func TestExportFailsWhenGitFails(t *testing.T) {
	tests := map[string]struct {
		method, arg string
		skip        int
		want        string
	}{
		"plan cannot be looked for":      {"ListTree", ".toleo", 0, "look for"},
		"release commit cannot be found": {"LastCommitTouching", planfile.FileName, 0, "find the release commit"},
		"plan cannot be read":            {"ShowFile", planfile.FileName, 0, "read " + planfile.FileName},
		"configuration cannot be read":   {"ShowFile", ".toleo.yaml", 0, "read .toleo.yaml"},
		"tree cannot be read":            {"TreeHash", "a", 0, "read the tree of a"},
		// The workspace reads a/go.mod once before the module zip does.
		"go.mod cannot be read":   {"ShowFile", "a/go.mod", 1, "read a/go.mod"},
		"LICENSE cannot be found": {"ListTree", "LICENSE", 0, "list LICENSE"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			m := newMirrorRepo(t, mirrorOptions{})
			out := filepath.Join(t.TempDir(), "out")
			g := brokenGit{Git: m.git, fail: failAfter(tt.method, tt.arg, tt.skip)}
			_, err := export(g, m.repo.Runner(), exportOptions{Dir: m.repo.Path(), Module: "a", Out: out, Effects: output.Real{}})
			wantCode(t, err, CodeGit, tt.want)
			if tt.arg == ".toleo" || tt.arg == planfile.FileName || tt.arg == ".toleo.yaml" || tt.method == "LastCommitTouching" {
				g.fail = failAfter(tt.method, tt.arg, tt.skip)
				wantNoPlan(t, g, "")
			}
		})
	}
}

func TestExportFailsWhenTheModuleCannotBeArchived(t *testing.T) {
	m := newMirrorRepo(t, mirrorOptions{})
	run := func(dir string, args ...string) ([]byte, error) {
		if slices.Contains(args, "archive") {
			return nil, errors.New("archive failed")
		}
		return m.repo.Runner()(dir, args...)
	}
	_, err := export(m.git, run, exportOptions{Dir: m.repo.Path(), Module: "a", Out: filepath.Join(t.TempDir(), "out"), Effects: output.Real{}})
	wantCode(t, err, CodeGit, "archive a")
}

func TestExportFailsWhenTheModuleZipCannotBeBuilt(t *testing.T) {
	m := newMirrorRepo(t, mirrorOptions{files: func(f map[string]string) { f[`a/bad"name.go`] = "package a\n" }})
	_, _, err := m.export(t, "a", output.Real{})
	if err == nil || !strings.Contains(err.Error(), "build the module zip of example.com/a@v0.2.0") {
		t.Errorf("err = %v", err)
	}
}

func TestExportFailsWithoutAScratchDirectory(t *testing.T) {
	m := newMirrorRepo(t, mirrorOptions{})
	t.Setenv("TMPDIR", filepath.Join(t.TempDir(), "missing"))
	_, _, err := m.export(t, "a", output.Real{})
	if err == nil || !strings.Contains(err.Error(), "create a scratch directory") {
		t.Errorf("err = %v", err)
	}
}

// stepFailure is the effects whose every step fails.
type stepFailure struct{}

func (stepFailure) Do(string, func() error) error { return errors.New("step failed") }

func TestExportFailsWhenTheFilesCannotBeWritten(t *testing.T) {
	m := newMirrorRepo(t, mirrorOptions{})
	if _, _, err := m.export(t, "a", stepFailure{}); err == nil || err.Error() != "step failed" {
		t.Errorf("err = %v", err)
	}
}

// zipEntry is one entry of a crafted zip. A raw entry is written as it is,
// with its CRC and method.
type zipEntry struct {
	name   string
	data   string
	method uint16
	crc    uint32
	raw    bool
}

func craftZip(t *testing.T, entries ...zipEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range entries {
		if e.raw {
			w, err := zw.CreateRaw(&zip.FileHeader{Name: e.name, Method: e.method, CRC32: e.crc,
				CompressedSize64: uint64(len(e.data)), UncompressedSize64: uint64(len(e.data))})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := w.Write([]byte(e.data)); err != nil {
				t.Fatal(err)
			}
			continue
		}
		w, err := zw.Create(e.name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(e.data)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

const zipPrefix = "example.com/a@v0.2.0/"

func TestUnpackRefusesAnEntryOutsideTheModuleAndRemovesWhatItWrote(t *testing.T) {
	good := zipEntry{name: zipPrefix + "sub/a.go", data: "package sub\n"}
	tests := map[string]struct {
		entry zipEntry
		want  string
	}{
		"entry escaping out":               {zipEntry{name: zipPrefix + "../../escape.go", data: "x"}, "escape.go, which is not a file under"},
		"entry without a prefix":           {zipEntry{name: "elsewhere/a.go", data: "x"}, "elsewhere/a.go, which is not a file under"},
		"duplicate entry":                  {good, "write sub/a.go"},
		"file in the place of a directory": {zipEntry{name: zipPrefix + "sub/a.go/b.go", data: "x"}, "write sub/a.go/b.go"},
		"unsupported method":               {zipEntry{name: zipPrefix + "m.go", data: "x", method: 99, raw: true}, "write m.go"},
		"corrupt entry":                    {zipEntry{name: zipPrefix + "c.go", data: "x", crc: crc32.ChecksumIEEE([]byte("y")), raw: true}, "write c.go"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			data := craftZip(t, good, tt.entry)
			t.Run("out exists", func(t *testing.T) {
				parent := t.TempDir()
				out := filepath.Join(parent, "out")
				if err := os.Mkdir(out, 0o750); err != nil {
					t.Fatal(err)
				}
				err := unpack(data, zipPrefix, out)
				if err == nil || !strings.Contains(err.Error(), tt.want) {
					t.Errorf("err = %v, want it to contain %q", err, tt.want)
				}
				if entries, err := os.ReadDir(out); err != nil || len(entries) != 0 {
					t.Errorf("out holds %v, %v after a failure; want it empty", entries, err)
				}
				if _, err := os.Stat(filepath.Join(parent, "escape.go")); !errors.Is(err, fs.ErrNotExist) {
					t.Errorf("an entry escaped out: %v", err)
				}
			})
			t.Run("out created", func(t *testing.T) {
				parent := t.TempDir()
				if err := unpack(data, zipPrefix, filepath.Join(parent, "new", "out")); err == nil {
					t.Fatal("unpack succeeded")
				}
				if entries, err := os.ReadDir(parent); err != nil || len(entries) != 0 {
					t.Errorf("the parent of out holds %v, %v after a failure; want what unpack created removed", entries, err)
				}
			})
		})
	}
}

func TestUnpackFailsOnSomethingThatIsNotAZip(t *testing.T) {
	if err := unpack([]byte("not a zip"), zipPrefix, t.TempDir()); err == nil || !strings.Contains(err.Error(), "read the module zip") {
		t.Errorf("err = %v", err)
	}
}

func TestUnpackFailsWhenOutCannotBeCreated(t *testing.T) {
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	err := unpack(craftZip(t), zipPrefix, filepath.Join(file, "out"))
	if err == nil || !strings.Contains(err.Error(), "create ") {
		t.Errorf("err = %v", err)
	}
	if _, err := os.Stat(file); err != nil {
		t.Errorf("the file in the way was removed: %v", err)
	}
}

type commandResult struct {
	code           int
	stdout, stderr string
}

func runExport(t *testing.T, dir string, args ...string) commandResult {
	t.Helper()
	var stdout, stderr bytes.Buffer
	env := &spec.Env{WorkDir: dir, Stdout: &stdout, Stderr: &stderr, Terminal: func(spec.Stream) bool { return false }}
	app := cli.New(spec.Identity{Name: "toleo", Owner: "toleo", Repo: "toleo", EnvPrefix: "TOLEO", DirName: "toleo"})
	for _, c := range Commands() {
		app.Add(c)
	}
	code := app.ExecuteArgs(env, append([]string{"go", "mirror", "export"}, args...))
	return commandResult{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

func TestCommandsAreTheGoGroupHoldingTheMirrorGroup(t *testing.T) {
	cmds := Commands()
	if len(cmds) != 1 || cmds[0].Name != "go" || cmds[0].Run != nil {
		t.Fatalf("commands = %+v, want the go group alone", cmds)
	}
	mirror := cmds[0].Commands
	if len(mirror) != 1 || mirror[0].Name != "mirror" || mirror[0].Run != nil {
		t.Fatalf("go holds %+v, want the mirror group", mirror)
	}
	if sub := mirror[0].Commands; len(sub) != 1 || sub[0].Name != "export" || sub[0].Run == nil {
		t.Fatalf("mirror holds %+v, want export", sub)
	}
}

func TestExportCommandPrintsTheEnvelope(t *testing.T) {
	m := newMirrorRepo(t, mirrorOptions{})
	res := runExport(t, m.repo.Path(), "--module", "a", "--out", "exported", "--json")
	if res.code != 0 {
		t.Fatalf("exit %d: %s%s", res.code, res.stdout, res.stderr)
	}
	var env struct {
		Command string
		Data    Export
	}
	if err := json.Unmarshal([]byte(res.stdout), &env); err != nil {
		t.Fatal(err)
	}
	if env.Command != ExportName || env.Data.Out != "exported" || !env.Data.Released || !strings.HasPrefix(env.Data.Sum, "h1:") ||
		!strings.HasPrefix(env.Data.GoModSum, "h1:") {
		t.Errorf("envelope = %+v", env)
	}
	if got := readTree(t, filepath.Join(m.repo.Path(), "exported")); len(got) != 4 {
		t.Errorf("files = %v", got)
	}
}

func TestExportCommandPrintsTheGoSumLines(t *testing.T) {
	m := newMirrorRepo(t, mirrorOptions{})
	out := filepath.Join(t.TempDir(), "out")
	res := runExport(t, m.repo.Path(), "--module", "a", "--out", out)
	if res.code != 0 || !strings.HasPrefix(res.stdout, "Wrote example.com/a@v0.2.0 to "+out+"\n") ||
		!strings.Contains(res.stdout, "  example.com/a v0.2.0 h1:") || !strings.Contains(res.stdout, "  example.com/a v0.2.0/go.mod h1:") {
		t.Errorf("exit %d: %q %q", res.code, res.stdout, res.stderr)
	}
}

func TestExportCommandDryRunSaysWhatItWouldWrite(t *testing.T) {
	m := newMirrorRepo(t, mirrorOptions{})
	out := filepath.Join(t.TempDir(), "out")
	res := runExport(t, m.repo.Path(), "--module", "a", "--out", out, "--dry-run")
	if res.code != 0 || !strings.Contains(res.stdout, "would write the files of example.com/a@v0.2.0") ||
		!strings.Contains(res.stdout, "Would write example.com/a@v0.2.0 to "+out) {
		t.Errorf("exit %d: %q %q", res.code, res.stdout, res.stderr)
	}
	if _, err := os.Stat(out); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("a dry run created out: %v", err)
	}
}

func TestExportCommandSaysWhenThePlanDoesNotReleaseTheModule(t *testing.T) {
	m := newMirrorRepo(t, mirrorOptions{})
	res := runExport(t, m.repo.Path(), "--module", "e", "--out", filepath.Join(t.TempDir(), "out"))
	if res.code != 0 || res.stdout != "The release plan does not release e; nothing written.\n" {
		t.Errorf("exit %d: %q %q", res.code, res.stdout, res.stderr)
	}
}

func TestExportCommandPrintsTheErrorEnvelope(t *testing.T) {
	m := newMirrorRepo(t, mirrorOptions{})
	res := runExport(t, m.repo.Path(), "--module", ".", "--out", "out", "--json")
	var env struct{ Error output.ErrorBody }
	if err := json.Unmarshal([]byte(res.stdout), &env); err != nil {
		t.Fatalf("%v: %q", err, res.stdout)
	}
	if res.code == 0 || env.Error.Code != CodeUsage {
		t.Errorf("exit %d, envelope %+v", res.code, env)
	}
}

func TestExportCommandRunsInTheCurrentDirectoryWithoutAWorkDir(t *testing.T) {
	m := newMirrorRepo(t, mirrorOptions{})
	t.Chdir(m.repo.Path())
	out := filepath.Join(t.TempDir(), "out")
	if res := runExport(t, "", "--module", "a", "--out", out); res.code != 0 {
		t.Errorf("exit %d: %q %q", res.code, res.stdout, res.stderr)
	}
}

func TestWorkDirIsTheInvocationsOrTheCurrentDirectory(t *testing.T) {
	for dir, want := range map[string]string{"": ".", "/repo": "/repo"} {
		inv := &spec.Invocation{Env: &spec.Env{WorkDir: dir}}
		if got := workDir(inv); got != want {
			t.Errorf("workDir with WorkDir %q = %q, want %q", dir, got, want)
		}
	}
}
