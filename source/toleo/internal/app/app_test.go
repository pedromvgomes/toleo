package app

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go.vipengele.org/cli/core/buildinfo"
	"go.vipengele.org/cli/spec"
	"go.vipengele.org/update"
	"go.vipengele.org/update/updatecmd"
	"go.vipengele.org/update/updatetest"

	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/git/gittest"
	"github.com/pedromvgomes/toleo/internal/language"
	"github.com/pedromvgomes/toleo/internal/pipeline"
	"github.com/pedromvgomes/toleo/internal/platform"
	"github.com/pedromvgomes/toleo/internal/platform/githubactions"
)

// testVersion is the version the App under test runs as, and servedVersion the
// release the test server publishes, which is newer.
const (
	testVersion   = "v1.0.0"
	servedVersion = "v1.1.0"
)

// newServer returns a server publishing servedVersion of the tool.
func newServer(t *testing.T) *updatetest.Server {
	t.Helper()
	id := Identity()
	return updatetest.NewServer(t, updatetest.NewRelease(t, id.Owner, id.Repo, servedVersion, id.Name))
}

// testDeps returns Deps whose every request goes to srv, whose state lives in
// a temporary directory and whose clock is fixed, for a build at testVersion.
func testDeps(t *testing.T, srv *updatetest.Server) Deps {
	t.Helper()
	id := Identity()
	return Deps{
		Build: buildinfo.Info{Version: testVersion, Commit: "0123456789abcdef0123"},
		Source: &update.GitHubSource{
			Owner:      id.Owner,
			Repo:       id.Repo,
			HTTPClient: srv.Client(),
			WebURL:     srv.WebURL(),
			APIURL:     srv.APIURL(),
		},
		StateDir:   t.TempDir(),
		HTTPClient: srv.Client(),
		Now:        func() time.Time { return time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC) },
	}
}

// result is what one execution returned and wrote.
type result struct {
	code   int
	stdout string
	stderr string
}

// run executes the App of d with args, TOLEO_HOME set to a temporary
// directory, no other variable set and no stream a terminal.
func run(t *testing.T, d Deps, args ...string) result {
	t.Helper()
	return runIn(t, d, t.TempDir(), args...)
}

// runIn is [run] with workDir as the working directory.
func runIn(t *testing.T, d Deps, workDir string, args ...string) result {
	t.Helper()
	home := t.TempDir()
	var stdout, stderr bytes.Buffer
	env := &spec.Env{
		Stdout:  &stdout,
		Stderr:  &stderr,
		WorkDir: workDir,
		LookupEnv: func(key string) (string, bool) {
			if key == "TOLEO_HOME" {
				return home, true
			}
			return "", false
		},
		Terminal: func(spec.Stream) bool { return false },
	}
	code := New(d).ExecuteArgs(env, args)
	return result{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

func TestVersion(t *testing.T) {
	got := run(t, testDeps(t, newServer(t)), "version")
	if want := (result{code: 0, stdout: testVersion + " build 0123456789ab\n"}); got != want {
		t.Errorf("ExecuteArgs = %+v, want %+v", got, want)
	}
}

func TestCompletionWritesTheScriptOfEveryShellTheInstallScriptAsksFor(t *testing.T) {
	for _, shell := range []string{"bash", "zsh", "fish"} {
		t.Run(shell, func(t *testing.T) {
			got := run(t, testDeps(t, newServer(t)), "completion", shell)
			if got.code != 0 || got.stderr != "" || !strings.Contains(got.stdout, "toleo") {
				t.Errorf("completion %s = %+v, want exit 0, an empty stderr and a script naming toleo", shell, got)
			}
		})
	}
}

func TestUpdateCheckReportsTheNewerRelease(t *testing.T) {
	got := run(t, testDeps(t, newServer(t)), "update", "--check")
	if got.code != updatecmd.ExitUpdateAvailable {
		t.Errorf("exit code = %d, want %d; stderr %q", got.code, updatecmd.ExitUpdateAvailable, got.stderr)
	}
	want := "toleo " + servedVersion + " is available (current " + testVersion + ")"
	if !strings.HasPrefix(got.stdout, want) {
		t.Errorf("stdout = %q, want it to start with %q", got.stdout, want)
	}
}

func TestUpdateRefusesADevelopmentBuild(t *testing.T) {
	d := testDeps(t, newServer(t))
	d.Build.Version = "dev"
	if got := run(t, d, "update"); got.code == 0 {
		t.Errorf("ExecuteArgs = %+v, want a non-zero exit code", got)
	}
}

func TestUpdateStateFollowsTheXDGLayoutOnDarwin(t *testing.T) {
	stateHome := t.TempDir()
	d := testDeps(t, newServer(t))
	d.StateDir = ""
	c := updateConfig(d)
	c.GOOS = "darwin"
	c.Getenv = func(key string) string {
		if key == "XDG_STATE_HOME" {
			return stateHome
		}
		return ""
	}
	c.UserHomeDir = func() (string, error) { return t.TempDir(), nil }
	r, err := c.Resolved()
	if err != nil {
		t.Fatalf("Resolved: %v", err)
	}
	if want := filepath.Join(stateHome, Identity().DirName); r.StateDir != want {
		t.Errorf("StateDir = %q, want %q", r.StateDir, want)
	}
}

func TestPublicKeyIsEmbedded(t *testing.T) {
	if !strings.HasPrefix(publicKey, "untrusted comment: minisign public key") {
		t.Errorf("publicKey = %q, want the contents of minisign.pub", publicKey)
	}
}

// The identity names the repository that releases are fetched from, so a wrong
// owner makes the updater look at a namespace the project does not own. The
// install action of a pipeline downloads releases from the same repository.
func TestIdentityNamesTheRepositoryTheInstallActionDownloadsFrom(t *testing.T) {
	id := Identity()
	repository := id.Owner + "/" + id.Repo
	if id.Owner != "pedromvgomes" || id.Repo != "toleo" || repository != githubactions.SourceRepository {
		t.Errorf("Identity owner/repo = %q, want %s", repository, githubactions.SourceRepository)
	}
	files, err := githubactions.Renderer{}.Render(pipeline.Model{}, platform.RenderInput{SigningKey: SigningKey(), Repository: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	want := "gh release download --repo " + repository + " "
	for _, f := range files {
		if f.Path == githubactions.ActionPath && !strings.Contains(string(f.Content), want) {
			t.Errorf("the install action does not contain %q", want)
		}
	}
}

func TestProductionReadsTheRunningBinary(t *testing.T) {
	if got, want := Production().Build, buildinfo.Read(); got != want {
		t.Errorf("Production().Build = %+v, want %+v", got, want)
	}
}

func TestNewAppPanicsOnAnInvalidUpdateConfiguration(t *testing.T) {
	d := testDeps(t, newServer(t))
	c := updateConfig(d)
	c.TrustedKeys = nil
	defer func() {
		if recover() == nil {
			t.Error("newApp did not panic on an update configuration with no trusted key")
		}
	}()
	newApp(d, c)
}

// newTwoModuleRepo returns a temporary directory holding two Go modules and no
// toleo configuration.
func newTwoModuleRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	files := map[string]string{
		"libs/a/go.mod": "module example.com/a\n\ngo 1.22\n",
		"libs/b/go.mod": "module example.com/b\n\ngo 1.24.1\n",
	}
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

// exists reports whether name is present in dir.
func exists(dir, name string) bool {
	_, err := os.Stat(filepath.Join(dir, name))
	return err == nil
}

func TestInitDryRunWritesNothing(t *testing.T) {
	dir := newTwoModuleRepo(t)
	got := runIn(t, testDeps(t, newServer(t)), dir, "init", "--dry-run")
	if got.code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr %q", got.code, got.stderr)
	}
	if !strings.Contains(got.stdout, ".toleo.yaml") {
		t.Errorf("stdout = %q, want it to name .toleo.yaml", got.stdout)
	}
	for _, name := range []string{".toleo.yaml", "go.work", ".gitignore"} {
		if exists(dir, name) {
			t.Errorf("%s exists after --dry-run", name)
		}
	}
}

func TestInitWritesTheWorkspaceFiles(t *testing.T) {
	dir := newTwoModuleRepo(t)
	got := runIn(t, testDeps(t, newServer(t)), dir, "init")
	if got.code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr %q", got.code, got.stderr)
	}
	for _, name := range []string{".toleo.yaml", "go.work", ".gitignore"} {
		if !exists(dir, name) {
			t.Errorf("%s is missing after init", name)
		}
	}
}

func TestInitCheckFailsWhileFilesAreOutOfDateAndPassesAfterwards(t *testing.T) {
	dir := newTwoModuleRepo(t)
	d := testDeps(t, newServer(t))
	got := runIn(t, d, dir, "init", "--check")
	if got.code == 0 {
		t.Errorf("--check exit code = 0 on an unprepared repository; stdout %q", got.stdout)
	}
	if exists(dir, "go.work") {
		t.Error("go.work exists after --check")
	}
	if got := runIn(t, d, dir, "init"); got.code != 0 {
		t.Fatalf("init exit code = %d; stderr %q", got.code, got.stderr)
	}
	if got := runIn(t, d, dir, "init", "--check"); got.code != 0 {
		t.Errorf("--check exit code = %d after init, want 0; stderr %q", got.code, got.stderr)
	}
}

func TestInitJSONPrintsTheEnvelope(t *testing.T) {
	dir := newTwoModuleRepo(t)
	got := runIn(t, testDeps(t, newServer(t)), dir, "init", "--json", "--dry-run")
	if got.code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr %q", got.code, got.stderr)
	}
	var env struct {
		Command string `json:"command"`
		Data    struct {
			Mode    string `json:"mode"`
			Actions []struct {
				File string `json:"file"`
			} `json:"actions"`
		} `json:"data"`
	}
	if err := json.Unmarshal([]byte(got.stdout), &env); err != nil {
		t.Fatalf("stdout %q is not JSON: %v", got.stdout, err)
	}
	if env.Command != "init" || env.Data.Mode != "dry-run" || len(env.Data.Actions) == 0 {
		t.Errorf("envelope = %+v, want the init command in dry-run mode with actions", env)
	}
}

func TestGraphShowsTheWorkspace(t *testing.T) {
	dir := newTwoModuleRepo(t)
	d := testDeps(t, newServer(t))
	if got := runIn(t, d, dir, "init"); got.code != 0 {
		t.Fatalf("init exit code = %d; stderr %q", got.code, got.stderr)
	}
	got := runIn(t, d, dir, "graph")
	if got.code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr %q", got.code, got.stderr)
	}
	if !strings.Contains(got.stdout, "level 0") || !strings.Contains(got.stdout, "libs/a (example.com/a)") {
		t.Errorf("stdout = %q, want level 0 listing libs/a", got.stdout)
	}
}

func TestStatusShowsTheModulesOfAGitRepository(t *testing.T) {
	r := gittest.NewRepo(t)
	r.Write("libs/a/go.mod", "module example.com/a\n\ngo 1.22\n")
	r.Write("libs/b/go.mod", "module example.com/b\n\ngo 1.24.1\n")
	dir := r.Path()
	d := testDeps(t, newServer(t))
	if got := runIn(t, d, dir, "init"); got.code != 0 {
		t.Fatalf("init exit code = %d; stderr %q", got.code, got.stderr)
	}
	r.Commit("feat: start", ".")
	got := runIn(t, d, dir, "status")
	if got.code != 0 {
		t.Fatalf("exit code = %d, want 0; stderr %q", got.code, got.stderr)
	}
	if !strings.Contains(got.stdout, "MODULE") || !strings.Contains(got.stdout, "libs/a") || !strings.Contains(got.stdout, "changed") {
		t.Errorf("stdout = %q, want a status table listing libs/a as changed", got.stdout)
	}
}

func TestCheckRunsTheWorkspaceChecks(t *testing.T) {
	r := gittest.NewRepo(t)
	r.Write("libs/a/go.mod", "module example.com/a\n\ngo 1.22\n")
	r.Write("libs/b/go.mod", "module example.com/b\n\ngo 1.24.1\n")
	dir := r.Path()
	d := testDeps(t, newServer(t))
	if got := runIn(t, d, dir, "init"); got.code != 0 {
		t.Fatalf("init exit code = %d; stderr %q", got.code, got.stderr)
	}
	got := runIn(t, d, dir, "check")
	if got.code != 0 || !strings.Contains(got.stdout, "[go-directive-divergent] modules declare different go directives: 1.22, 1.24.1") {
		t.Errorf("exit code = %d, stdout %q, stderr %q; want a passing check warning of divergent go directives", got.code, got.stdout, got.stderr)
	}
	if got := runIn(t, d, dir, "check", "--strict"); got.code == 0 {
		t.Errorf("--strict exit code = 0, want the warning to fail the run; stdout %q", got.stdout)
	}
}

func TestHelpListsEveryCommand(t *testing.T) {
	got := run(t, testDeps(t, newServer(t)), "--help")
	for _, name := range []string{"version", "update", "init", "graph", "status", "check", "verify", "release", "exec", "publish", "repo", "go"} {
		if !strings.Contains(got.stdout, "\n  "+name+" ") {
			t.Errorf("help lacks %q:\n%s", name, got.stdout)
		}
	}
}

func TestCheckReportsGuardrailViolations(t *testing.T) {
	r := gittest.NewRepo(t)
	r.Write(".toleo.yaml", "version: 1\nmodules:\n  - path: a\n    language: go\n  - path: b\n    language: go\n")
	r.Write("a/go.mod", "module example.com/a\n\ngo 1.26\n")
	r.Write("b/go.mod", "module example.com/b\n\ngo 1.26\n\nreplace example.com/a => ../a\n")
	r.Commit("chore: start", ".")
	got := runIn(t, testDeps(t, newServer(t)), r.Path(), "check")
	if got.code != 1 || !strings.Contains(got.stdout, "[replace-directive] b: replace example.com/a => ../a") {
		t.Errorf("exit code = %d, stdout %q, stderr %q; want 1 and the replace-directive guardrail", got.code, got.stdout, got.stderr)
	}
}

func TestVerifyReportsTheModulesOfAGitRepository(t *testing.T) {
	r := gittest.NewRepo(t)
	r.Write(".toleo.yaml", "version: 1\nmodules:\n  - path: a\n    language: go\n")
	r.Write("a/go.mod", "module example.com/a\n\ngo 1.26\n")
	r.Commit("chore: start", ".")
	got := runIn(t, testDeps(t, newServer(t)), r.Path(), "verify")
	if got.code != 0 || !strings.Contains(got.stdout, "changed since tag: a") {
		t.Errorf("exit code = %d, stdout %q, stderr %q; want a passing verify listing a as changed", got.code, got.stdout, got.stderr)
	}
}

func TestReleaseWritesTheReleaseOfAGitRepository(t *testing.T) {
	r := gittest.NewRepo(t)
	r.Write(".toleo.yaml", "version: 1\nmodules:\n  - path: a\n    language: go\n")
	r.Write("a/go.mod", "module example.com/a\n\ngo 1.26\n")
	r.Commit("feat: start", ".")
	got := runIn(t, testDeps(t, newServer(t)), r.Path(), "release", "--no-pr", "--yes")
	if got.code != 0 || got.stdout != "release a: none -> v0.1.0 (changed)\n" {
		t.Errorf("exit code = %d, stdout %q, stderr %q; want a release of a", got.code, got.stdout, got.stderr)
	}
	if _, err := os.Stat(filepath.Join(r.Path(), "a", "CHANGELOG.md")); err != nil {
		t.Errorf("CHANGELOG.md: %v", err)
	}
}

func TestExecDryRunListsTheChangedModulesInLevelOrder(t *testing.T) {
	r := gittest.NewRepo(t)
	r.Write(".toleo.yaml", "version: 1\nmodules:\n  - path: a\n    language: go\n  - path: b\n    language: go\n")
	r.Write("a/go.mod", "module example.com/a\n\ngo 1.26\n")
	r.Write("b/go.mod", "module example.com/b\n\ngo 1.26\n\nrequire example.com/a v0.1.0\n")
	r.Commit("feat: start", ".")
	got := runIn(t, testDeps(t, newServer(t)), r.Path(), "exec", "--changed", "--dry-run", "--", "go", "test", "./...")
	want := "would run go test ./... in a (level 0)\nwould run go test ./... in b (level 1)\n"
	if got.code != 0 || got.stdout != want {
		t.Errorf("exit code = %d, stdout %q, stderr %q; want %q", got.code, got.stdout, got.stderr, want)
	}
}

func TestPublishWithoutAPlanHasNothingToRelease(t *testing.T) {
	r := gittest.NewRepo(t)
	r.Write(".toleo.yaml", "version: 1\nmodules:\n  - path: a\n    language: go\n")
	r.Write("a/go.mod", "module example.com/a\n\ngo 1.26\n")
	r.Commit("feat: start", ".")
	got := runIn(t, testDeps(t, newServer(t)), r.Path(), "publish", "--dry-run")
	if got.code != 0 || got.stdout != "nothing to release\n" {
		t.Errorf("exit code = %d, stdout %q, stderr %q; want nothing to release", got.code, got.stdout, got.stderr)
	}
}

func TestSigningKeyIsTheKeyLineOfTheEmbeddedPublicKey(t *testing.T) {
	lines := strings.Split(strings.TrimSpace(publicKey), "\n")
	if got := SigningKey(); got != lines[1] || !strings.HasPrefix(got, "RW") || strings.ContainsAny(got, " \n") {
		t.Errorf("SigningKey = %q, want the key line %q", got, lines[1])
	}
}

func TestRepoSyncRendersTheModulesPipelineWithTheEmbeddedKey(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		".toleo.yaml": "version: 1\nmodules:\n  - path: .\n    language: go\n",
		"go.mod":      "module example.com/m\n\ngo 1.26\n",
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"init", "-q"}, {"remote", "add", "origin", "https://github.com/o/r.git"}} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	d := testDeps(t, newServer(t))
	if got := runIn(t, d, dir, "repo", "sync"); got.code != 0 {
		t.Fatalf("sync exit code = %d, stderr %q", got.code, got.stderr)
	}
	workflow, err := os.ReadFile(filepath.Join(dir, ".github", "workflows", "toleo.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if want := "build-root:\n"; !strings.Contains(string(workflow), want) {
		t.Errorf("toleo.yml lacks the chain of the root module %q:\n%s", want, workflow)
	}
	action, err := os.ReadFile(filepath.Join(dir, ".github", "actions", "toleo", "action.yml"))
	if err != nil {
		t.Fatal(err)
	}
	if want := "TOLEO_PUBLIC_KEY: " + SigningKey() + "\n"; !strings.Contains(string(action), want) {
		t.Errorf("the install action lacks %q:\n%s", want, action)
	}
	if got := runIn(t, d, dir, "repo", "check"); got.code != 0 {
		t.Errorf("check exit code = %d, stdout %q, stderr %q", got.code, got.stdout, got.stderr)
	}
}

func newGenericRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	files := map[string]string{
		".toleo.yaml":   "version: 1\nmodules:\n  - path: docs\n    language: generic\n",
		"docs/index.md": "hi\n",
	}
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

func TestTheAppLoadsAGenericModule(t *testing.T) {
	got := runIn(t, testDeps(t, newServer(t)), newGenericRepo(t), "graph", "--json")
	if got.code != 0 || !strings.Contains(got.stdout, `"language": "generic"`) {
		t.Errorf("graph: exit %d, stdout %q, stderr %q", got.code, got.stdout, got.stderr)
	}
}

func TestTheAppRunsTheStagesOfAGenericModule(t *testing.T) {
	dir := newGenericRepo(t)
	got := runIn(t, testDeps(t, newServer(t)), dir, "init", "--release")
	if got.code != 0 && strings.Contains(got.stderr, "no stages registered") {
		t.Errorf("init --release: exit %d, stderr %q", got.code, got.stderr)
	}
}

func TestTheAppLoadsATypeScriptPackageAndRunsItsStages(t *testing.T) {
	dir := t.TempDir()
	files := map[string]string{
		".toleo.yaml":             "version: 1\nmodules:\n  - path: packages/a\n    language: typescript\n",
		"package.json":            `{"name":"root","private":true,"workspaces":["packages/*"]}`,
		"package-lock.json":       "{}\n",
		"packages/a/package.json": `{"name":"@acme/a","version":"1.0.0"}`,
	}
	for name, content := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got := runIn(t, testDeps(t, newServer(t)), dir, "graph", "--json")
	if got.code != 0 || !strings.Contains(got.stdout, `"language": "typescript"`) {
		t.Errorf("graph: exit %d, stdout %q, stderr %q", got.code, got.stdout, got.stderr)
	}
	if _, ok := language.StagesFor(config.LanguageTypeScript); !ok {
		t.Error("the App registers no stages for typescript")
	}
}

func TestOnlyGoHasACommandGroup(t *testing.T) {
	d := testDeps(t, newServer(t))
	if got := run(t, d, "go", "mirror", "export", "--help"); got.code != 0 {
		t.Errorf("go mirror export --help exit code = %d, stderr %q; want 0", got.code, got.stderr)
	}
	for _, name := range []string{"generic", "typescript"} {
		if got := run(t, d, name); got.code == 0 {
			t.Errorf("toleo %s exit code = 0, want an unknown command; stdout %q", name, got.stdout)
		}
	}
}
