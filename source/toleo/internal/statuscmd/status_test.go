package statuscmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	cli "go.vipengele.org/cli/core"
	"go.vipengele.org/cli/spec"

	"github.com/pedromvgomes/toleo/internal/git"
	"github.com/pedromvgomes/toleo/internal/git/gittest"
	"github.com/pedromvgomes/toleo/internal/history"
)

var update = flag.Bool("update", false, "rewrite the golden files")

const toleoYAML = `version: 1
modules:
  - path: libs/a
    language: go
    tag_prefix: libs/a/
  - path: libs/b
    language: go
    tag_prefix: libs/b/
    bump_on: [libs/a]
  - path: libs/c
    language: go
    tag_prefix: libs/c/
`

var modules = map[string]string{
	".toleo.yaml":   toleoYAML,
	"libs/a/go.mod": "module example.com/a\n\ngo 1.22\n",
	"libs/b/go.mod": "module example.com/b\n\ngo 1.22\n\nrequire example.com/a v0.1.0\n",
	"libs/c/go.mod": "module example.com/c\n\ngo 1.22\n\nrequire example.com/a v0.1.0\n",
}

type result struct {
	code           int
	stdout, stderr string
}

func execute(t *testing.T, dir string, args ...string) result {
	t.Helper()
	var stdout, stderr bytes.Buffer
	env := &spec.Env{
		WorkDir:  dir,
		Stdout:   &stdout,
		Stderr:   &stderr,
		Terminal: func(spec.Stream) bool { return false },
	}
	app := cli.New(spec.Identity{Name: "toleo", Owner: "toleo", Repo: "toleo", EnvPrefix: "TOLEO", DirName: "toleo"})
	app.Add(Command())
	code := app.ExecuteArgs(env, append([]string{Name}, args...))
	return result{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

// released returns a repository whose modules are all tagged v0.1.0 and whose
// libs/a then gains a feat and a fix. second is the feat's SHA.
func released(t *testing.T) (dir, second string) {
	t.Helper()
	r := gittest.NewRepo(t)
	for name, content := range modules {
		r.Write(name, content)
	}
	r.Commit("chore: start", ".")
	for _, p := range []string{"libs/a/", "libs/b/", "libs/c/"} {
		r.Tag(p + "v0.1.0")
	}
	r.Write("libs/a/a.go", "package a\n")
	second = r.Commit("feat: add a", "libs/a")
	r.Write("libs/a/b.go", "package a\n")
	r.Commit("fix(a)!: repair b", "libs/a")
	return r.Path(), second
}

func golden(t *testing.T, name, got string) {
	t.Helper()
	p := filepath.Join("testdata", name)
	if *update {
		if err := os.WriteFile(p, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Errorf("output differs from %s:\n%s", p, got)
	}
}

func TestHumanTableShowsChangedCascadeAndAffectedModules(t *testing.T) {
	dir, _ := released(t)
	r := execute(t, dir)
	if r.code != 0 {
		t.Fatalf("exit %d, stderr %q", r.code, r.stderr)
	}
	for _, want := range []string{
		"MODULE", "CURRENT", "NEXT", "BUMP", "LEVEL", "STATE",
		"libs/a", "v0.1.0", "v0.2.0", "major", "changed",
		"cascade (libs/a)", "v0.1.1", "patch",
		"affected (libs/a)",
	} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("stdout lacks %q:\n%s", want, r.stdout)
		}
	}
	if strings.Contains(r.stdout, "repair b") {
		t.Errorf("commits listed without -v:\n%s", r.stdout)
	}
}

func TestFeatCommitBumpsMinorAndCascadesToTheBumpOnModule(t *testing.T) {
	r := gittest.NewRepo(t)
	for name, content := range modules {
		r.Write(name, content)
	}
	r.Commit("chore: start", ".")
	for _, p := range []string{"libs/a/", "libs/b/", "libs/c/"} {
		r.Tag(p + "v0.1.0")
	}
	r.Write("libs/a/a.go", "package a\n")
	r.Commit("feat: add a", "libs/a")
	got := execute(t, r.Path())
	if got.code != 0 {
		t.Fatalf("exit %d, stderr %q", got.code, got.stderr)
	}
	var rows []string
	for _, line := range strings.Split(got.stdout, "\n") {
		rows = append(rows, strings.Join(strings.Fields(line), " "))
	}
	for _, want := range []string{
		"libs/a v0.1.0 v0.2.0 minor 0 changed",
		"libs/b v0.1.0 v0.1.1 patch 1 cascade (libs/a)",
		"libs/c v0.1.0 - none 1 affected (libs/a)",
	} {
		if !slices.Contains(rows, want) {
			t.Errorf("rows lack %q:\n%s", want, got.stdout)
		}
	}
}

func TestJSONOutputMatchesTheSchema(t *testing.T) {
	dir, _ := released(t)
	r := execute(t, dir, "--json")
	if r.code != 0 {
		t.Fatalf("exit %d, stderr %q", r.code, r.stderr)
	}
	golden(t, "status.json", r.stdout)
}

func TestMajorMigrationIsReportedInJSONAndHumanOutput(t *testing.T) {
	r := gittest.NewRepo(t)
	r.Write(".toleo.yaml", "version: 1\nmodules:\n  - path: a\n    language: go\n    tag_prefix: a/\n  - path: b\n    language: go\n    tag_prefix: b/\n")
	r.Write("a/go.mod", "module example.com/a\n")
	r.Write("b/go.mod", "module example.com/b\n")
	r.Commit("chore: start", ".")
	r.Tag("a/v1.2.0")
	r.Tag("b/v1.0.0")
	r.Write("a/a.go", "package a\n")
	r.Commit("feat!: break a", "a")
	r.Write("b/b.go", "package b\n")
	r.Commit("fix: repair b", "b")

	js := execute(t, r.Path(), "--json")
	var env struct {
		Data Result `json:"data"`
	}
	if err := json.Unmarshal([]byte(js.stdout), &env); err != nil {
		t.Fatal(err)
	}
	a, b := env.Data.Modules[0], env.Data.Modules[1]
	if a.Next != "v2.0.0" || a.MajorMigration == nil || *a.MajorMigration != (MajorMigration{From: 1, To: 2}) {
		t.Errorf("a = %+v, want v2.0.0 migrating 1 -> 2", a)
	}
	if b.MajorMigration != nil || !strings.Contains(js.stdout, `"major_migration": null`) {
		t.Errorf("b = %+v, want no migration, null in %s", b, js.stdout)
	}

	human := execute(t, r.Path())
	if !strings.Contains(human.stdout, "changed, major migration v1 -> v2") {
		t.Errorf("stdout lacks the migration:\n%s", human.stdout)
	}
	if strings.Count(human.stdout, "major migration") != 1 {
		t.Errorf("stdout marks more than one module:\n%s", human.stdout)
	}
}

func TestSinceRestrictsCommitsForEveryModule(t *testing.T) {
	dir, second := released(t)
	r := execute(t, dir, "--json", "--since", second)
	if r.code != 0 {
		t.Fatalf("exit %d, stderr %q", r.code, r.stderr)
	}
	var env struct {
		Data Result `json:"data"`
	}
	if err := json.Unmarshal([]byte(r.stdout), &env); err != nil {
		t.Fatal(err)
	}
	a := env.Data.Modules[0]
	if len(a.Commits) != 1 || a.Commits[0].Subject != "fix(a)!: repair b" || !a.Commits[0].Breaking || a.Commits[0].Type != "fix" {
		t.Errorf("libs/a commits = %+v, want only the breaking fix", a.Commits)
	}
	if a.Bump != "major" || a.Next != "v0.2.0" {
		t.Errorf("libs/a = %+v, want a breaking release to v0.2.0", a)
	}
}

func TestSinceHeadLeavesEveryModuleClean(t *testing.T) {
	dir, _ := released(t)
	r := execute(t, dir, "--since", "HEAD")
	if r.code != 0 || strings.Count(r.stdout, "clean") != 3 {
		t.Errorf("exit %d, stdout %q, want three clean modules", r.code, r.stdout)
	}
}

func TestVerboseListsTheCommitsOfChangedModules(t *testing.T) {
	dir, second := released(t)
	r := execute(t, dir, "-v")
	if r.code != 0 {
		t.Fatalf("exit %d, stderr %q", r.code, r.stderr)
	}
	if !strings.Contains(r.stdout, "\nlibs/a\n  ") || !strings.Contains(r.stdout, second[:7]+" feat: add a\n") || !strings.Contains(r.stdout, "repair b") {
		t.Errorf("stdout lacks the commits of libs/a:\n%s", r.stdout)
	}
}

func TestCleanWorkspacePrintsEveryModuleClean(t *testing.T) {
	r := gittest.NewRepo(t)
	for name, content := range modules {
		r.Write(name, content)
	}
	r.Commit("chore: start", ".")
	for _, p := range []string{"libs/a/", "libs/b/", "libs/c/"} {
		r.Tag(p + "v0.1.0")
	}
	got := execute(t, r.Path(), "-v")
	if got.code != 0 || strings.Count(got.stdout, "clean") != 3 || strings.Contains(got.stdout, "\nlibs/a\n") {
		t.Errorf("exit %d, stdout %q, want three clean modules and no commits", got.code, got.stdout)
	}
}

func TestUntaggedModuleShowsDashForItsCurrentVersion(t *testing.T) {
	r := gittest.NewRepo(t)
	r.Write(".toleo.yaml", "version: 1\nmodules:\n  - path: a\n    language: go\n")
	r.Write("a/go.mod", "module example.com/a\n")
	r.Commit("feat: start", ".")
	got := execute(t, r.Path())
	if got.code != 0 || !strings.Contains(got.stdout, "-  ") || !strings.Contains(got.stdout, "v0.1.0") {
		t.Errorf("exit %d, stdout %q", got.code, got.stdout)
	}
}

func TestHeadIsTheNewestCommitEvenWhenItTouchesNothing(t *testing.T) {
	r := gittest.NewRepo(t)
	for name, content := range modules {
		r.Write(name, content)
	}
	r.Commit("chore: start", ".")
	r.Write("libs/a/a.go", "package a\n")
	r.Commit("feat: add a", "libs/a")
	head := r.Commit("fix: force release")
	got := execute(t, r.Path(), "--json")
	if got.code != 0 {
		t.Fatalf("exit %d, stderr %q", got.code, got.stderr)
	}
	var env struct {
		Data Result `json:"data"`
	}
	if err := json.Unmarshal([]byte(got.stdout), &env); err != nil {
		t.Fatal(err)
	}
	if env.Data.Head != head {
		t.Errorf("head = %q, want the empty commit %q", env.Data.Head, head)
	}
}

func TestErrorsExitNonZeroWithTheirCodes(t *testing.T) {
	notRepo := t.TempDir()
	if err := os.WriteFile(filepath.Join(notRepo, ".toleo.yaml"), []byte("version: 1\nmodules: []\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dir, _ := released(t)
	tests := []struct {
		name string
		dir  string
		args []string
		code string
	}{
		{"missing configuration", t.TempDir(), nil, CodeConfig},
		{"missing go.mod", func() string {
			r := gittest.NewRepo(t)
			r.Write(".toleo.yaml", "version: 1\nmodules:\n  - path: a\n    language: go\n")
			return r.Path()
		}(), nil, CodeWorkspace},
		{"not a repository", notRepo, nil, CodeGit},
		{"unknown --since", dir, []string{"--since", "nope"}, CodeGit},
		{"module never committed", func() string {
			r := gittest.NewRepo(t)
			r.Write("README.md", "x\n")
			r.Commit("chore: start", ".")
			r.Write(".toleo.yaml", "version: 1\nmodules:\n  - path: a\n    language: go\n")
			r.Write("a/go.mod", "module example.com/a\n")
			return r.Path()
		}(), nil, CodeGit},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := execute(t, tt.dir, append([]string{"--json"}, tt.args...)...)
			if r.code == 0 {
				t.Fatalf("exit 0, stdout %q", r.stdout)
			}
			var env struct {
				Error struct {
					Code string `json:"code"`
				} `json:"error"`
			}
			if err := json.Unmarshal([]byte(r.stdout), &env); err != nil {
				t.Fatalf("stdout %q is not JSON: %v", r.stdout, err)
			}
			if env.Error.Code != tt.code {
				t.Errorf("error code = %q, want %q; stdout %q", env.Error.Code, tt.code, r.stdout)
			}
		})
	}
}

func TestHumanReportsAFailingWriter(t *testing.T) {
	if err := (Result{}).human(failWriter{}, false); err == nil {
		t.Error("human on a failing writer returned nil")
	}
}

type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, errors.New("disk full") }

func TestWithoutAWorkDirItRunsInTheProcessDirectory(t *testing.T) {
	t.Chdir(t.TempDir())
	if r := execute(t, ""); r.code == 0 || !strings.Contains(r.stderr, ".toleo.yaml") {
		t.Errorf("exit %d, stderr %q, want the missing configuration reported", r.code, r.stderr)
	}
}

func TestWorkDirDefaultsToTheCurrentDirectory(t *testing.T) {
	if got := workDir(&spec.Invocation{Env: &spec.Env{}}); got != "." {
		t.Errorf("workDir = %q, want %q", got, ".")
	}
	if got := workDir(&spec.Invocation{Env: &spec.Env{WorkDir: "/x"}}); got != "/x" {
		t.Errorf("workDir = %q, want /x", got)
	}
}

// logRecorder records the paths each Log call is limited to.
type logRecorder struct {
	git.Git
	paths [][]string
}

func (l *logRecorder) Log(_, _ string, paths []string) ([]git.Commit, error) {
	l.paths = append(l.paths, paths)
	return nil, nil
}

func TestSinceLimitsASubModuleToItsDirectoryAndTheRootModuleToNothing(t *testing.T) {
	rec := &logRecorder{}
	hist := history.History{Head: "head", Modules: []history.Module{{Dir: "."}, {Dir: "sub"}}}
	if err := restart(rec, hist, "base"); err != nil {
		t.Fatal(err)
	}
	if len(rec.paths) != 2 || rec.paths[0] != nil || !slices.Equal(rec.paths[1], []string{"sub"}) {
		t.Errorf("Log paths = %q, want nil for the root module and [sub] for sub", rec.paths)
	}
}

func TestGenericModuleShowsWithItsLanguageAndNextVersion(t *testing.T) {
	r := gittest.NewRepo(t)
	r.Write(".toleo.yaml", "version: 1\nmodules:\n  - path: a\n    language: go\n    tag_prefix: a/\n  - path: docs\n    language: generic\n    tag_prefix: docs/\n")
	r.Write("a/go.mod", "module example.com/a\n")
	r.Write("docs/readme.md", "hi\n")
	r.Commit("chore: start", ".")
	r.Tag("a/v0.1.0")
	r.Tag("docs/v2.0.0")
	r.Write("docs/more.md", "more\n")
	r.Commit("feat: more docs", "docs")

	js := execute(t, r.Path(), "--json")
	if js.code != 0 {
		t.Fatalf("exit %d, stderr %q", js.code, js.stderr)
	}
	var env struct {
		Data Result `json:"data"`
	}
	if err := json.Unmarshal([]byte(js.stdout), &env); err != nil {
		t.Fatal(err)
	}
	var docs Module
	for _, m := range env.Data.Modules {
		if m.Path == "docs" {
			docs = m
		}
	}
	if docs.Language != "generic" || docs.Distribution != "tag" {
		t.Errorf("docs = %+v, want language generic and distribution tag", docs)
	}
	if docs.Current != "v2.0.0" || docs.Next != "v2.1.0" || docs.MajorMigration != nil {
		t.Errorf("docs = %+v, want v2.0.0 to v2.1.0 with no migration", docs)
	}
	if !strings.Contains(js.stdout, `"language": "generic"`) || !strings.Contains(js.stdout, `"distribution": "tag"`) {
		t.Errorf("stdout lacks the language and distribution:\n%s", js.stdout)
	}

	r.Write("docs/break.md", "break\n")
	r.Commit("feat!: break the docs", "docs")
	js = execute(t, r.Path(), "--json")
	if err := json.Unmarshal([]byte(js.stdout), &env); err != nil {
		t.Fatal(err)
	}
	for _, m := range env.Data.Modules {
		if m.Path == "docs" && (m.Next != "v3.0.0" || m.MajorMigration != nil) {
			t.Errorf("docs = %+v, want v3.0.0 with no migration", m)
		}
	}
}

func TestTypeScriptPackageShowsItsNextVersionAndAffectsItsDependents(t *testing.T) {
	r := gittest.NewRepo(t)
	r.Write(".toleo.yaml", "version: 1\nmodules:\n  - path: packages/a\n    language: typescript\n    tag_prefix: packages/a/\n"+
		"  - path: packages/b\n    language: typescript\n    tag_prefix: packages/b/\n    bump_on: [packages/a]\n")
	r.Write("package.json", `{"name":"root","private":true,"workspaces":["packages/*"]}`)
	r.Write("package-lock.json", "{}\n")
	r.Write("packages/a/package.json", `{"name":"@acme/a","version":"1.2.0"}`)
	r.Write("packages/b/package.json", `{"name":"@acme/b","private":true,"dependencies":{"@acme/a":"^1.2.0"}}`)
	r.Commit("chore: start", ".")
	r.Tag("packages/a/v1.2.0")
	r.Tag("packages/b/v0.4.0")
	r.Write("packages/a/index.ts", "export {}\n")
	r.Commit("feat: add an index", "packages/a")

	js := execute(t, r.Path(), "--json")
	if js.code != 0 {
		t.Fatalf("exit %d, stderr %q", js.code, js.stderr)
	}
	var env struct {
		Data Result `json:"data"`
	}
	if err := json.Unmarshal([]byte(js.stdout), &env); err != nil {
		t.Fatal(err)
	}
	got := map[string]Module{}
	for _, m := range env.Data.Modules {
		got[m.Path] = m
	}
	a, b := got["packages/a"], got["packages/b"]
	if a.Language != "typescript" || a.Distribution != "registry" || a.Current != "v1.2.0" || a.Next != "v1.3.0" {
		t.Errorf("a = %+v, want a registry package going from v1.2.0 to v1.3.0", a)
	}
	if b.Distribution != "tag" || b.Current != "v0.4.0" || b.Next != "v0.4.1" || !b.Cascade {
		t.Errorf("b = %+v, want a tag-distributed package cascading to v0.4.1", b)
	}
}

func TestAModuleOnABetaShowsWhatItPromotesToAndItsNextBeta(t *testing.T) {
	r := gittest.NewRepo(t)
	for name, content := range modules {
		r.Write(name, content)
	}
	r.Commit("chore: start", ".")
	for _, p := range []string{"libs/a/", "libs/b/", "libs/c/"} {
		r.Tag(p + "v0.1.0")
	}
	r.Write("libs/a/a.go", "package a\n")
	r.Commit("feat: add a", "libs/a")
	r.Tag("libs/a/v0.2.0-beta.1")

	rows := func() ([]string, Result) {
		t.Helper()
		var rows []string
		for _, line := range strings.Split(execute(t, r.Path()).stdout, "\n") {
			rows = append(rows, strings.Join(strings.Fields(line), " "))
		}
		var env struct {
			Data Result `json:"data"`
		}
		if err := json.Unmarshal([]byte(execute(t, r.Path(), "--json").stdout), &env); err != nil {
			t.Fatal(err)
		}
		return rows, env.Data
	}

	got, res := rows()
	for _, want := range []string{
		"libs/a v0.2.0-beta.1 v0.2.0 minor 0 beta, promotes to v0.2.0",
		"libs/b v0.1.0 v0.1.1 patch 1 cascade",
		"libs/c v0.1.0 - none 1 clean",
	} {
		if !slices.Contains(got, want) {
			t.Errorf("rows lack %q: %q", want, got)
		}
	}
	a, b := res.Modules[0], res.Modules[1]
	if a.Stable != "v0.1.0" || a.Next != "v0.2.0" || a.NextBeta != "" || !a.Promotes || a.Changed {
		t.Errorf("libs/a = %+v, want an unchanged beta promoting to v0.2.0", a)
	}
	if b.Stable != "v0.1.0" || b.NextBeta != "" || b.Promotes {
		t.Errorf("libs/b = %+v, want a cascade with no beta", b)
	}

	r.Write("libs/a/b.go", "package a\n")
	r.Commit("fix: repair a", "libs/a")
	got, res = rows()
	if want := "libs/a v0.2.0-beta.1 v0.2.0 minor 0 changed, beta, promotes to v0.2.0"; !slices.Contains(got, want) {
		t.Errorf("rows lack %q: %q", want, got)
	}
	if a := res.Modules[0]; a.NextBeta != "v0.2.0-beta.2" {
		t.Errorf("libs/a next_beta = %q, want v0.2.0-beta.2", a.NextBeta)
	}
}

func TestSinceDecidesTheBumpOfAModuleWithoutBetas(t *testing.T) {
	r := gittest.NewRepo(t)
	for name, content := range modules {
		r.Write(name, content)
	}
	r.Commit("chore: start", ".")
	for _, p := range []string{"libs/a/", "libs/b/", "libs/c/"} {
		r.Tag(p + "v1.0.0")
	}
	r.Write("libs/a/a.go", "package a\n")
	feat := r.Commit("feat: add a", "libs/a")
	r.Write("libs/a/b.go", "package a\n")
	r.Commit("fix: repair b", "libs/a")

	var env struct {
		Data Result `json:"data"`
	}
	if err := json.Unmarshal([]byte(execute(t, r.Path(), "--json", "--since", feat).stdout), &env); err != nil {
		t.Fatal(err)
	}
	if a := env.Data.Modules[0]; a.Bump != "patch" || a.Next != "v1.0.1" {
		t.Errorf("libs/a = %+v, want the patch of the commits after --since", a)
	}
}
