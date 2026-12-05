package checkcmd

import (
	"bytes"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	cli "go.vipengele.org/cli/core"
	"go.vipengele.org/cli/spec"

	"github.com/pedromvgomes/toleo/internal/git"
	"github.com/pedromvgomes/toleo/internal/git/gittest"
)

var update = flag.Bool("update", false, "rewrite the golden files")

const listing = "version: 1\nmodules:\n  - path: a\n    language: go\n  - path: b\n    language: go\n    bump_on: [a]\n"

// clean is a repository every check passes: b requires a, both on go 1.26.
var clean = map[string]string{
	".toleo.yaml": listing,
	"a/go.mod":    "module example.com/a\n\ngo 1.26\n",
	"b/go.mod":    "module example.com/b\n\ngo 1.26\n\nrequire example.com/a v0.1.0\n",
}

func with(files map[string]string, overrides map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range files {
		out[k] = v
	}
	for k, v := range overrides {
		out[k] = v
	}
	return out
}

type result struct {
	code           int
	stdout, stderr string
}

func newRepo(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func execute(t *testing.T, d Deps, env *spec.Env, args ...string) result {
	t.Helper()
	var stdout, stderr bytes.Buffer
	if env.Stdout == nil {
		env.Stdout = &stdout
	}
	env.Stderr = &stderr
	env.Terminal = func(spec.Stream) bool { return false }
	app := cli.New(spec.Identity{Name: "toleo", Owner: "toleo", Repo: "toleo", EnvPrefix: "TOLEO", DirName: "toleo"})
	app.Add(Command(d))
	code := app.ExecuteArgs(env, append([]string{Name}, args...))
	return result{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

// taggedDeps is the git of a repository that tags a at the version b requires, so the
// release guardrails find the requires of clean resolved.
func taggedDeps() Deps {
	g := gittest.NewFake()
	g.AddTag("a/v0.1.0", g.AddCommit("feat: a", ""))
	return Deps{Git: func(string) git.Git { return g }}
}

func runCheck(t *testing.T, files map[string]string, args ...string) result {
	t.Helper()
	return execute(t, taggedDeps(), &spec.Env{WorkDir: newRepo(t, files)}, args...)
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

func TestCleanRepositoryPasses(t *testing.T) {
	r := runCheck(t, clean)
	if r.code != 0 || r.stdout != "ok\n" {
		t.Errorf("exit %d, stdout %q, stderr %q", r.code, r.stdout, r.stderr)
	}
	r = runCheck(t, clean, "--json")
	if r.code != 0 || !strings.Contains(r.stdout, `"checks": []`) || !strings.Contains(r.stdout, `"ok": true`) {
		t.Errorf("json: exit %d, stdout %q", r.code, r.stdout)
	}
}

func TestUnlistedModuleFailsUntilExcluded(t *testing.T) {
	files := with(clean, map[string]string{"extra/go.mod": "module example.com/extra\n"})
	r := runCheck(t, files)
	if r.code != 1 || !strings.Contains(r.stdout, "[unlisted-module] extra:") {
		t.Errorf("exit %d, stdout %q, stderr %q", r.code, r.stdout, r.stderr)
	}
	files[".toleo.yaml"] = listing + "exclude: [extra]\n"
	if r := runCheck(t, files); r.code != 0 {
		t.Errorf("excluded: exit %d, stdout %q, stderr %q", r.code, r.stdout, r.stderr)
	}
}

func TestBumpOnNamingANonEdgeFails(t *testing.T) {
	files := with(clean, map[string]string{
		".toleo.yaml": "version: 1\nmodules:\n  - path: a\n    language: go\n    bump_on: [b]\n  - path: b\n    language: go\n",
		"b/go.mod":    "module example.com/b\n\ngo 1.26\n",
	})
	r := runCheck(t, files)
	if r.code != 1 || !strings.Contains(r.stdout, "[bump-on-edge] a: bump_on b is not a direct dependency") {
		t.Errorf("exit %d, stdout %q, stderr %q", r.code, r.stdout, r.stderr)
	}
}

func TestGoDirectiveLowerThanADependencyFails(t *testing.T) {
	files := with(clean, map[string]string{
		"a/go.mod": "module example.com/a\n\ngo 1.27\n",
		"b/go.mod": "module example.com/b\n\ngo 1.26\n\nrequire example.com/a v0.1.0\n",
	})
	r := runCheck(t, files)
	if r.code != 1 || !strings.Contains(r.stdout, "[go-directive-lower] b: go 1.26 is lower than go 1.27 of its dependency a") {
		t.Errorf("exit %d, stdout %q, stderr %q", r.code, r.stdout, r.stderr)
	}
}

func TestDivergentGoDirectivesWarnWithoutFailing(t *testing.T) {
	files := with(clean, map[string]string{"b/go.mod": "module example.com/b\n\ngo 1.27\n\nrequire example.com/a v0.1.0\n"})
	r := runCheck(t, files)
	if r.code != 0 || !strings.Contains(r.stdout, "warning:\n  [go-directive-divergent] modules declare different go directives: 1.26, 1.27") {
		t.Errorf("exit %d, stdout %q, stderr %q", r.code, r.stdout, r.stderr)
	}
}

func TestDivergentGoDirectivesListInVersionOrder(t *testing.T) {
	files := with(clean, map[string]string{
		".toleo.yaml": listing + "  - path: c\n    language: go\n",
		"c/go.mod":    "module example.com/c\n\ngo 1.9\n",
	})
	r := runCheck(t, files)
	if !strings.Contains(r.stdout, "modules declare different go directives: 1.9, 1.26\n") {
		t.Errorf("exit %d, stdout %q, stderr %q", r.code, r.stdout, r.stderr)
	}
}

func TestStrictPromotesWarningsToErrors(t *testing.T) {
	files := with(clean, map[string]string{"b/go.mod": "module example.com/b\n\ngo 1.27\n\nrequire example.com/a v0.1.0\n"})
	r := runCheck(t, files, "--strict")
	if r.code != 1 || !strings.HasPrefix(r.stdout, "error:\n  [go-directive-divergent]") {
		t.Errorf("exit %d, stdout %q, stderr %q", r.code, r.stdout, r.stderr)
	}
}

func TestGoDirectiveChecksIgnoreMissingOrInvalidDirectives(t *testing.T) {
	files := with(clean, map[string]string{
		"a/go.mod": "module example.com/a\n",
		"b/go.mod": "module example.com/b\n\ngo 1.26\n\nrequire example.com/a v0.1.0\n",
	})
	if r := runCheck(t, files); r.code != 0 || r.stdout != "ok\n" {
		t.Errorf("exit %d, stdout %q, stderr %q", r.code, r.stdout, r.stderr)
	}
}

func TestJSONOutputMatchesTheSchema(t *testing.T) {
	files := with(clean, map[string]string{
		"extra/go.mod": "module example.com/extra\n",
		"b/go.mod":     "module example.com/b\n\ngo 1.27\n\nrequire example.com/a v0.1.0\n",
	})
	r := runCheck(t, files, "--json")
	if r.code != 1 {
		t.Fatalf("exit %d, stderr %q", r.code, r.stderr)
	}
	golden(t, "findings.json", r.stdout)
}

func TestHumanOutputGroupsBySeverity(t *testing.T) {
	files := with(clean, map[string]string{
		"extra/go.mod": "module example.com/extra\n",
		"b/go.mod":     "module example.com/b\n\ngo 1.27\n\nrequire example.com/a v0.1.0\n",
	})
	r := runCheck(t, files)
	golden(t, "findings.txt", r.stdout)
}

// withRegistry runs the test with the registered checks replaced by none and
// restores them afterwards.
func withRegistry(t *testing.T) {
	t.Helper()
	saved := registered
	registered = nil
	t.Cleanup(func() { registered = saved })
}

func TestRegisteredChecksRunAndReportLikeBuiltIns(t *testing.T) {
	withRegistry(t)
	var seen *Context
	Register(Check{ID: "custom", Run: func(c *Context) ([]Finding, error) {
		seen = c
		return []Finding{
			{Severity: Info, Module: "a", Message: "note"},
			{ID: "other", Severity: Warning, Message: "careful"},
		}, nil
	}})
	r := runCheck(t, clean, "--json")
	if r.code != 0 || !strings.Contains(r.stdout, `"id": "custom"`) || !strings.Contains(r.stdout, `"id": "other"`) {
		t.Errorf("exit %d, stdout %q, stderr %q", r.code, r.stdout, r.stderr)
	}
	if seen == nil || seen.Release || seen.Workspace == nil || seen.Git == nil || seen.FS == nil || seen.Dir == "" || seen.LookupEnv == nil {
		t.Errorf("context %+v", seen)
	}
	r = runCheck(t, clean)
	if r.code != 0 || !strings.Contains(r.stdout, "warning:\n  [other] careful\ninfo:\n  [custom] a: note\n") {
		t.Errorf("human: exit %d, stdout %q", r.code, r.stdout)
	}
}

func TestRegisteringACheckAgainReplacesItInPlace(t *testing.T) {
	withRegistry(t)
	finding := func(msg string) func(*Context) ([]Finding, error) {
		return func(*Context) ([]Finding, error) { return []Finding{{Severity: Info, Message: msg}}, nil }
	}
	Register(Check{ID: "first", Run: finding("first")})
	Register(Check{ID: "again", Run: finding("old")})
	Register(Check{ID: "again", Run: finding("new")})
	r := runCheck(t, clean)
	if want := "info:\n  [first] first\n  [again] new\n"; !strings.Contains(r.stdout, want) {
		t.Errorf("stdout %q does not contain %q", r.stdout, want)
	}
}

func TestReleaseChecksRunOnTheReleaseBranchOrWithReleaseFlag(t *testing.T) {
	withRegistry(t)
	var branch string
	runs := 0
	Register(Check{ID: "on-release", Release: true, Run: func(c *Context) ([]Finding, error) {
		runs++
		branch = c.Branch
		if !c.Release {
			t.Error("Release not set")
		}
		return []Finding{{Severity: Error, Message: "bad"}}, nil
	}})
	g := gittest.NewFake()
	g.SetCurrentBranch("feature")
	d := Deps{Git: func(string) git.Git { return g }}
	dir := newRepo(t, clean)
	if r := execute(t, d, &spec.Env{WorkDir: dir}); r.code != 0 || runs != 0 {
		t.Errorf("off the branch: exit %d, runs %d", r.code, runs)
	}
	if r := execute(t, d, &spec.Env{WorkDir: dir}, "--release"); r.code != 1 || runs != 1 || branch != "feature" {
		t.Errorf("with flag: exit %d, runs %d, branch %q", r.code, runs, branch)
	}
	g.SetCurrentBranch("toleo/release")
	if r := execute(t, d, &spec.Env{WorkDir: dir}); r.code != 1 || runs != 2 || branch != "toleo/release" {
		t.Errorf("on the branch: exit %d, runs %d, branch %q", r.code, runs, branch)
	}
	g.FailNext("CurrentBranch", errors.New("detached"))
	if r := execute(t, d, &spec.Env{WorkDir: dir}); r.code != 0 || runs != 2 {
		t.Errorf("detached: exit %d, runs %d", r.code, runs)
	}
}

func TestReleaseFlagRunsTheReleaseChecksOnADetachedHead(t *testing.T) {
	withRegistry(t)
	runs := 0
	branch := "unset"
	Register(Check{ID: "on-release", Release: true, Run: func(c *Context) ([]Finding, error) {
		runs++
		branch = c.Branch
		return []Finding{{Severity: Error, Message: "bad"}}, nil
	}})
	g := gittest.NewFake()
	g.FailNext("CurrentBranch", errors.New("ref HEAD is not a symbolic ref"))
	d := Deps{Git: func(string) git.Git { return g }}
	r := execute(t, d, &spec.Env{WorkDir: newRepo(t, clean)}, "--release")
	if r.code != 1 || runs != 1 || branch != "" || !strings.Contains(r.stdout, "[on-release] bad") {
		t.Errorf("exit %d, runs %d, branch %q, stdout %q, stderr %q", r.code, runs, branch, r.stdout, r.stderr)
	}
}

func TestErrorsExitNonZeroWithTheirCodes(t *testing.T) {
	failing := Check{ID: "broken", Run: func(*Context) ([]Finding, error) { return nil, errors.New("boom") }}
	g := gittest.NewFake()
	tests := []struct {
		name  string
		files map[string]string
		check *Check
		args  []string
		code  string
		text  string
	}{
		{"missing configuration", map[string]string{"README.md": "x"}, nil, nil, CodeConfig, ".toleo.yaml"},
		{"missing go.mod", map[string]string{".toleo.yaml": "version: 1\nmodules:\n  - path: a\n    language: go\n"}, nil, nil, CodeWorkspace, "a/go.mod"},
		{"check that cannot run", clean, &failing, nil, CodeCheck, "broken: boom"},
		{"findings", with(clean, map[string]string{"extra/go.mod": "module e\n"}), nil, nil, CodeFailed, "check found errors"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			withRegistry(t)
			if tt.check != nil {
				Register(*tt.check)
			}
			d := Deps{Git: func(string) git.Git { return g }}
			dir := newRepo(t, tt.files)
			g.FailNext("CurrentBranch", errors.New("detached"))
			r := execute(t, d, &spec.Env{WorkDir: dir}, tt.args...)
			if r.code != 1 || !strings.Contains(r.stderr, tt.text) {
				t.Errorf("human: exit %d, stdout %q, stderr %q", r.code, r.stdout, r.stderr)
			}
			g.FailNext("CurrentBranch", errors.New("detached"))
			r = execute(t, d, &spec.Env{WorkDir: dir}, append([]string{"--json"}, tt.args...)...)
			want := `"code": "` + tt.code + `"`
			if tt.code == CodeFailed {
				want = `"ok": false`
			}
			if r.code != 1 || !strings.Contains(r.stdout, want) {
				t.Errorf("json: exit %d, stdout %q", r.code, r.stdout)
			}
		})
	}
}

type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, errors.New("stdout closed") }

func TestPrintFailureFailsTheRun(t *testing.T) {
	for _, args := range [][]string{nil, {"--json"}} {
		r := execute(t, taggedDeps(), &spec.Env{WorkDir: newRepo(t, clean), Stdout: failWriter{}}, args...)
		if r.code != 1 || !strings.Contains(r.stderr, "stdout closed") {
			t.Errorf("args %v: exit %d, stderr %q", args, r.code, r.stderr)
		}
	}
}

func TestEmptyWorkDirIsTheProcessWorkingDirectory(t *testing.T) {
	t.Chdir(newRepo(t, clean))
	r := execute(t, taggedDeps(), &spec.Env{})
	if r.code != 0 || r.stdout != "ok\n" {
		t.Errorf("exit %d, stdout %q, stderr %q", r.code, r.stdout, r.stderr)
	}
}

func TestUnreadableTreeFailsTheScan(t *testing.T) {
	dir := newRepo(t, clean)
	bad := filepath.Join(dir, "locked")
	if err := os.Mkdir(bad, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(bad, 0o755) })
	r := execute(t, Deps{}, &spec.Env{WorkDir: dir})
	if r.code != 1 || !strings.Contains(r.stderr, "unlisted-module") {
		t.Errorf("exit %d, stderr %q", r.code, r.stderr)
	}
}
