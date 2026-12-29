package verifycmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	cli "go.vipengele.org/cli/core"
	"go.vipengele.org/cli/spec"

	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/git"
	"github.com/pedromvgomes/toleo/internal/git/gittest"
	"github.com/pedromvgomes/toleo/internal/language"
	"github.com/pedromvgomes/toleo/internal/language/languagetest"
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
	"libs/c/go.mod": "module example.com/c\n\ngo 1.22\n\nrequire example.com/b v0.1.0\n",
}

type result struct {
	code           int
	stdout, stderr string
}

func executeWith(t *testing.T, d Deps, dir string, args ...string) result {
	t.Helper()
	var stdout, stderr bytes.Buffer
	env := &spec.Env{
		WorkDir:  dir,
		Stdout:   &stdout,
		Stderr:   &stderr,
		Terminal: func(spec.Stream) bool { return false },
	}
	app := cli.New(spec.Identity{Name: "toleo", Owner: "toleo", Repo: "toleo", EnvPrefix: "TOLEO", DirName: "toleo"})
	app.Add(Command(d))
	code := app.ExecuteArgs(env, append([]string{Name}, args...))
	return result{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

func execute(t *testing.T, dir string, args ...string) result {
	t.Helper()
	return executeWith(t, Deps{}, dir, args...)
}

// tagged returns a repository whose modules are all tagged v0.1.0.
func tagged(t *testing.T) *gittest.Repo {
	t.Helper()
	r := gittest.NewRepo(t)
	for name, content := range modules {
		r.Write(name, content)
	}
	r.Commit("chore: start", ".")
	for _, p := range []string{"libs/a/", "libs/b/", "libs/c/"} {
		r.Tag(p + "v0.1.0")
	}
	return r
}

func data(t *testing.T, stdout string) Result {
	t.Helper()
	var env struct {
		Data Result `json:"data"`
	}
	if err := json.Unmarshal([]byte(stdout), &env); err != nil {
		t.Fatalf("stdout %q is not JSON: %v", stdout, err)
	}
	return env.Data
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

func TestCleanTaggedRepositoryPasses(t *testing.T) {
	r := tagged(t)
	got := execute(t, r.Path())
	if got.code != 0 || got.stdout != "ok\n" {
		t.Errorf("exit %d, stdout %q, stderr %q, want a plain ok", got.code, got.stdout, got.stderr)
	}
	res := data(t, execute(t, r.Path(), "--json").stdout)
	if !res.OK || len(res.Order) != 0 || len(res.Violations) != 0 {
		t.Errorf("result = %+v, want ok with nothing to release", res)
	}
	for _, m := range res.Modules {
		if m.ChangedSinceTag || !strings.HasSuffix(m.Tag, "/v0.1.0") {
			t.Errorf("module = %+v, want unchanged at v0.1.0", m)
		}
	}
}

func TestEditedModuleIsChangedSinceItsTagAndOrderedByLevel(t *testing.T) {
	r := tagged(t)
	r.Write("libs/a/a.go", "package a\n")
	r.Commit("feat: add a", "libs/a")
	got := execute(t, r.Path())
	if got.code != 0 {
		t.Fatalf("exit %d, stderr %q", got.code, got.stderr)
	}
	for _, want := range []string{"changed since tag: libs/a\n", "release level 0: libs/a\n", "release level 1: libs/b\n"} {
		if !strings.Contains(got.stdout, want) {
			t.Errorf("stdout lacks %q:\n%s", want, got.stdout)
		}
	}
	res := data(t, execute(t, r.Path(), "--json").stdout)
	want := [][]string{{"libs/a"}, {"libs/b"}}
	if len(res.Order) != 2 || res.Order[0][0] != want[0][0] || res.Order[1][0] != want[1][0] || len(res.Order[0])+len(res.Order[1]) != 2 {
		t.Errorf("order = %v, want %v with libs/c left out", res.Order, want)
	}
	if !res.Modules[0].ChangedSinceTag || res.Modules[1].ChangedSinceTag {
		t.Errorf("modules = %+v, want only libs/a changed", res.Modules)
	}
}

func TestUnresolvedRequireFails(t *testing.T) {
	r := tagged(t)
	r.Write("libs/c/go.mod", "module example.com/c\n\ngo 1.22\n\nrequire example.com/b v0.9.0\n")
	r.Commit("fix: bump b", "libs/c")
	got := execute(t, r.Path())
	if got.code == 0 || !strings.Contains(got.stdout, "unresolved libs/c requires libs/b v0.9.0") {
		t.Errorf("exit %d, stdout %q, want a failure naming the unresolved require", got.code, got.stdout)
	}
	json := execute(t, r.Path(), "--json")
	res := data(t, json.stdout)
	if json.code == 0 || res.OK {
		t.Errorf("exit %d, ok %v, want failure", json.code, res.OK)
	}
	var unresolved int
	for _, q := range res.Requires {
		if !q.Resolved {
			unresolved++
		}
	}
	if unresolved != 1 {
		t.Errorf("requires = %+v, want exactly one unresolved", res.Requires)
	}
}

func TestGuardrailViolationFailsWithItsID(t *testing.T) {
	r := tagged(t)
	r.Write("libs/b/go.mod", "module example.com/b\n\ngo 1.22\n\nrequire example.com/a v0.1.0\n\nreplace example.com/a => ../a\n")
	r.Commit("fix: replace a", "libs/b")
	got := execute(t, r.Path())
	if got.code == 0 || !strings.Contains(got.stdout, "violation [replace-directive] libs/b: replace example.com/a => ../a") {
		t.Errorf("exit %d, stdout %q, want the replace-directive violation", got.code, got.stdout)
	}
}

func TestUntaggedModuleCountsAsChanged(t *testing.T) {
	r := gittest.NewRepo(t)
	r.Write(".toleo.yaml", "version: 1\nmodules:\n  - path: a\n    language: go\n")
	r.Write("a/go.mod", "module example.com/a\n")
	r.Commit("feat: start", ".")
	res := data(t, execute(t, r.Path(), "--json").stdout)
	if len(res.Modules) != 1 || res.Modules[0].Tag != "" || !res.Modules[0].ChangedSinceTag {
		t.Errorf("modules = %+v, want an untagged changed module", res.Modules)
	}
}

func TestJSONOutputMatchesTheGoldenFile(t *testing.T) {
	r := tagged(t)
	r.Write("libs/a/a.go", "package a\n")
	r.Commit("feat: add a", "libs/a")
	r.Write("libs/c/go.mod", "module example.com/c\n\ngo 1.22\n\nrequire example.com/b v0.9.0\n")
	r.Commit("fix: bump b", "libs/c")
	got := execute(t, r.Path(), "--json")
	if got.code == 0 {
		t.Fatalf("exit 0, stdout %q", got.stdout)
	}
	golden(t, "verify.json", got.stdout)
}

func TestOnlyCanonicalVersionTagsResolveRequires(t *testing.T) {
	for _, v := range []string{"v1.0.0+incompatible"} {
		t.Run(v, func(t *testing.T) {
			r := tagged(t)
			r.Write("libs/b/go.mod", "module example.com/b\n\ngo 1.22\n\nrequire example.com/a "+v+"\n")
			r.Commit("fix: require a", "libs/b")
			r.Tag("libs/a/" + v)
			got := execute(t, r.Path(), "--json")
			res := data(t, got.stdout)
			if got.code == 0 || res.OK {
				t.Fatalf("exit %d, ok %v, want failure", got.code, res.OK)
			}
			for _, q := range res.Requires {
				if q.Module == "libs/b" && (q.Version != v || q.Resolved) {
					t.Errorf("require = %+v, want %s unresolved", q, v)
				}
			}
		})
	}
	r := tagged(t)
	r.Write("libs/b/go.mod", "module example.com/b\n\ngo 1.22\n\nrequire example.com/a v1.0.0\n")
	r.Commit("fix: require a", "libs/b")
	r.Tag("libs/a/v1.0.0")
	res := data(t, execute(t, r.Path(), "--json").stdout)
	for _, q := range res.Requires {
		if q.Module == "libs/b" && !q.Resolved {
			t.Errorf("require = %+v, want resolved", q)
		}
	}
}

func TestErrorsExitNonZeroWithTheirCodes(t *testing.T) {
	notRepo := t.TempDir()
	if err := os.WriteFile(filepath.Join(notRepo, ".toleo.yaml"), []byte("version: 1\nmodules: []\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cycle := gittest.NewRepo(t)
	cycle.Write(".toleo.yaml", "version: 1\nmodules:\n  - path: a\n    language: go\n  - path: b\n    language: go\n")
	cycle.Write("a/go.mod", "module example.com/a\n\nrequire example.com/b v0.1.0\n")
	cycle.Write("b/go.mod", "module example.com/b\n\nrequire example.com/a v0.1.0\n")
	missingGoMod := gittest.NewRepo(t)
	missingGoMod.Write(".toleo.yaml", "version: 1\nmodules:\n  - path: a\n    language: go\n")
	neverCommitted := gittest.NewRepo(t)
	neverCommitted.Write("README.md", "x\n")
	neverCommitted.Commit("chore: start", ".")
	neverCommitted.Write(".toleo.yaml", "version: 1\nmodules:\n  - path: a\n    language: go\n")
	neverCommitted.Write("a/go.mod", "module example.com/a\n")
	tests := []struct {
		name string
		dir  string
		code string
	}{
		{"missing configuration", t.TempDir(), CodeConfig},
		{"missing go.mod", missingGoMod.Path(), CodeWorkspace},
		{"dependency cycle", cycle.Path(), CodeWorkspace},
		{"not a repository", notRepo, CodeGit},
		{"module never committed", neverCommitted.Path(), CodeGit},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := execute(t, tt.dir, "--json")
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

// failing makes one method of the embedded git fail.
type failing struct {
	git.Git
	method string
	// after is how many calls of the method succeed first.
	after int
}

func (f *failing) fail(method string) error {
	if method != f.method {
		return nil
	}
	if f.after > 0 {
		f.after--
		return nil
	}
	return errors.New("git failed")
}

func (f *failing) Tags(prefix string) ([]git.Tag, error) {
	if err := f.fail("Tags"); err != nil {
		return nil, err
	}
	return f.Git.Tags(prefix)
}

func (f *failing) TreeHash(rev, dir string) (string, error) {
	if err := f.fail("TreeHash"); err != nil {
		return "", err
	}
	return f.Git.TreeHash(rev, dir)
}

func TestGitFailuresAreReportedWithTheGitCode(t *testing.T) {
	r := tagged(t)
	// Tags runs once per module for the history and once more for the tag
	// list; TreeHash runs for HEAD and then for the tag.
	for _, tt := range []struct {
		method string
		after  int
	}{{"Tags", 3}, {"TreeHash", 0}, {"TreeHash", 1}} {
		d := Deps{Git: func(dir string) git.Git { return &failing{Git: git.New(dir), method: tt.method, after: tt.after} }}
		got := executeWith(t, d, r.Path(), "--json")
		if got.code == 0 || !strings.Contains(got.stdout, `"code": "git"`) && !strings.Contains(got.stdout, `"code":"git"`) {
			t.Errorf("%s after %d: exit %d, stdout %q, want a git error", tt.method, tt.after, got.code, got.stdout)
		}
	}
}

func TestHumanReportsAFailingWriter(t *testing.T) {
	if err := (Result{}).human(failWriter{}); err == nil {
		t.Error("human on a failing writer returned nil")
	}
}

type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, errors.New("disk full") }

func TestJSONReportsAFailingWriter(t *testing.T) {
	r := tagged(t)
	var stderr bytes.Buffer
	env := &spec.Env{WorkDir: r.Path(), Stdout: failWriter{}, Stderr: &stderr, Terminal: func(spec.Stream) bool { return false }}
	app := cli.New(spec.Identity{Name: "toleo", Owner: "toleo", Repo: "toleo", EnvPrefix: "TOLEO", DirName: "toleo"})
	app.Add(Command(Deps{}))
	if code := app.ExecuteArgs(env, []string{Name, "--json"}); code == 0 {
		t.Error("exit 0 with a stdout that fails")
	}
}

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

func TestRequiresOnModulesOutsideTheWorkspaceAreNotListed(t *testing.T) {
	r := tagged(t)
	r.Write("libs/a/go.mod", "module example.com/a\n\ngo 1.22\n\nrequire example.com/external v1.0.0\n")
	r.Commit("fix: depend on external", "libs/a")
	res := data(t, execute(t, r.Path(), "--json").stdout)
	if !res.OK || len(res.Requires) != 2 {
		t.Errorf("result = %+v, want ok with only the two workspace requires", res)
	}
}

func TestViolationsAndRequiresAreSorted(t *testing.T) {
	r := gittest.NewRepo(t)
	r.Write(".toleo.yaml", `version: 1
modules:
  - path: libs/c
    language: go
    tag_prefix: libs/c/
  - path: libs/b
    language: go
    tag_prefix: libs/b/
  - path: libs/a
    language: go
    tag_prefix: libs/a/
`)
	r.Write("libs/a/go.mod", "module example.com/a\n\ngo 1.22\n\nreplace example.com/ext => ../ext\n")
	r.Write("libs/b/go.mod", "module example.com/b\n\ngo 1.22\n\nrequire (\n\texample.com/c v0.1.0\n\texample.com/a v0.1.0\n)\n")
	r.Write("libs/c/go.mod", "module example.com/c\n\ngo 1.22\n\nreplace example.com/ext => ../ext\n")
	r.Commit("chore: start", ".")
	for _, p := range []string{"libs/a/", "libs/b/", "libs/c/"} {
		r.Tag(p + "v0.1.0")
	}
	res := data(t, execute(t, r.Path(), "--json").stdout)
	var mods []string
	for _, v := range res.Violations {
		mods = append(mods, v.Module)
	}
	if got := strings.Join(mods, ","); got != "libs/a,libs/a,libs/c,libs/c" {
		t.Errorf("violation modules = %s, want libs/a twice then libs/c twice", got)
	}
	var reqs []string
	for _, q := range res.Requires {
		reqs = append(reqs, q.Module+">"+q.Requires)
	}
	if got := strings.Join(reqs, ","); got != "libs/b>libs/a,libs/b>libs/c" {
		t.Errorf("requires = %s, want libs/b>libs/a,libs/b>libs/c", got)
	}
}

// rangeStub is a language whose modules require one another by version range.
type rangeStub struct{ languagetest.Stub }

func (s rangeStub) Load(fsys fs.FS, m config.Module) (language.Loaded, error) {
	loaded, err := s.Stub.Load(fsys, m)
	for i := range loaded.Requires {
		loaded.Requires[i].Exact = false
	}
	return loaded, err
}

func stubRepo(t *testing.T) *gittest.Repo {
	t.Helper()
	r := gittest.NewRepo(t)
	r.Write(".toleo.yaml", "version: 1\nmodules:\n  - path: s1\n    language: stub\n    tag_prefix: s1/\n  - path: s2\n    language: stub\n    tag_prefix: s2/\n")
	r.Write("s1/README.md", "s1\n")
	r.Write("s2/README.md", "s2\n")
	r.Commit("chore: start", ".")
	return r
}

func TestOnlyExactRequiresAreResolvedAgainstTags(t *testing.T) {
	languagetest.Use(t, rangeStub{languagetest.Stub{Requires: []string{"s1"}}})
	got := data(t, execute(t, stubRepo(t).Path(), "--json").stdout)
	if len(got.Requires) != 0 || len(got.Violations) != 0 {
		t.Errorf("requires = %+v, violations = %+v; want none", got.Requires, got.Violations)
	}
	languagetest.Use(t, languagetest.Stub{Requires: []string{"s1"}})
	got = data(t, execute(t, stubRepo(t).Path(), "--json").stdout)
	if len(got.Requires) != 1 || got.Requires[0].Resolved {
		t.Errorf("requires = %+v, want s2's exact require of s1, unresolved", got.Requires)
	}
}

func TestAModuleOfALanguageWithoutStagesFailsTheRun(t *testing.T) {
	languagetest.Use(t, languagetest.Stub{})
	language.UnregisterStages(languagetest.StubName)
	r := execute(t, stubRepo(t).Path())
	if r.code == 0 || !strings.Contains(r.stderr, `no stages registered for language "stub"`) {
		t.Errorf("exit %d, stderr %q", r.code, r.stderr)
	}
}

// npmRepo is an npm workspace of three packages: b requires a by the exact version 1.3.0, c by
// the range ^1.2.0 and a by neither. Only a is tagged.
func npmRepo(t *testing.T) *gittest.Repo {
	t.Helper()
	r := gittest.NewRepo(t)
	r.Write(".toleo.yaml", "version: 1\nmodules:\n  - path: packages/a\n    language: typescript\n    tag_prefix: packages/a/\n"+
		"  - path: packages/b\n    language: typescript\n    tag_prefix: packages/b/\n"+
		"  - path: packages/c\n    language: typescript\n    tag_prefix: packages/c/\n")
	r.Write("package.json", `{"name":"root","private":true,"workspaces":["packages/*"]}`)
	r.Write("package-lock.json", "{}\n")
	r.Write("packages/a/package.json", `{"name":"@acme/a","version":"1.3.0"}`)
	r.Write("packages/b/package.json", `{"name":"@acme/b","version":"1.0.0","dependencies":{"@acme/a":"1.3.0"}}`)
	r.Write("packages/c/package.json", `{"name":"@acme/c","version":"1.0.0","dependencies":{"@acme/a":"^1.2.0"}}`)
	r.Commit("chore: start", ".")
	r.Tag("packages/a/v1.3.0")
	return r
}

func TestAnExactSpecifierResolvesAgainstTheTagOfTheRequiredPackageAndARangeDoesNot(t *testing.T) {
	r := execute(t, npmRepo(t).Path(), "--json")
	if r.code != 0 {
		t.Fatalf("exit %d, stderr %q", r.code, r.stderr)
	}
	got := data(t, r.stdout)
	if len(got.Requires) != 1 {
		t.Fatalf("requires = %+v, want b's exact require of a alone", got.Requires)
	}
	q := got.Requires[0]
	if q.Module != "packages/b" || q.Requires != "packages/a" || q.Version != "v1.3.0" || !q.Resolved {
		t.Errorf("require = %+v, want packages/b requiring packages/a v1.3.0, resolved", q)
	}
	if len(got.Violations) != 0 {
		t.Errorf("violations = %+v, want none", got.Violations)
	}
}

// The x that web/p/m requires is the one of its own npm workspace, which is no module.
func TestARequireIsNotResolvedAgainstAModuleOfAnotherWorkspaceRoot(t *testing.T) {
	r := gittest.NewRepo(t)
	r.Write(".toleo.yaml", "version: 1\nmodules:\n  - path: api/p/x\n    language: typescript\n    tag_prefix: api/p/x/\n"+
		"  - path: web/p/m\n    language: typescript\n    tag_prefix: web/p/m/\n")
	for _, root := range []string{"api", "web"} {
		r.Write(root+"/package.json", `{"name":"`+root+`","private":true,"workspaces":["p/*"]}`)
		r.Write(root+"/package-lock.json", "{}\n")
	}
	r.Write("api/p/x/package.json", `{"name":"x","version":"2.0.0"}`)
	r.Write("web/p/x/package.json", `{"name":"x","version":"1.0.0"}`)
	r.Write("web/p/m/package.json", `{"name":"m","version":"1.0.0","dependencies":{"x":"1.0.0"}}`)
	r.Commit("chore: start", ".")
	r.Tag("api/p/x/v2.0.0")
	got := execute(t, r.Path(), "--json")
	if res := data(t, got.stdout); got.code != 0 || len(res.Requires) != 0 {
		t.Errorf("exit %d, requires = %+v; want none, stderr %q", got.code, res.Requires, got.stderr)
	}
}

func TestOrderHoldsAModuleAPlainReleasePromotes(t *testing.T) {
	r := tagged(t)
	r.Write("libs/a/a.go", "package a\n")
	r.Commit("feat: add a", "libs/a")
	r.Tag("libs/a/v0.2.0-beta.1")
	res := data(t, execute(t, r.Path(), "--json").stdout)
	if res.Modules[0].ChangedSinceTag || len(res.Order) != 2 || !slices.Equal(res.Order[0], []string{"libs/a"}) || !slices.Equal(res.Order[1], []string{"libs/b"}) {
		t.Errorf("result = %+v, want libs/a promoted and libs/b cascading", res)
	}
}
