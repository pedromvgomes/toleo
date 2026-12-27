package repocmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"

	cli "go.vipengele.org/cli/core"
	"go.vipengele.org/cli/spec"

	"github.com/pedromvgomes/toleo/internal/language/gomod"
	"github.com/pedromvgomes/toleo/internal/language/languagetest"
	"github.com/pedromvgomes/toleo/internal/pipeline"
	"github.com/pedromvgomes/toleo/internal/platform"
	"github.com/pedromvgomes/toleo/internal/platform/githubactions"
	"github.com/pedromvgomes/toleo/internal/platform/platformtest"
	"github.com/pedromvgomes/toleo/internal/prompt"
)

var update = flag.Bool("update", false, "rewrite the golden files")

const (
	signingKey = "RWTESTKEY"

	workflowPath = githubactions.WorkflowPath
	actionPath   = githubactions.ActionPath
	buildPath    = githubactions.BuildPath
	shipPath     = githubactions.ShipPath
	validatePath = githubactions.ValidatePath

	// minimalConfig releases one Go module.
	minimalConfig = "version: 1\nmodules:\n  - path: libs/a\n    language: go\n"
)

// minimalRepo is a repository of one Go module.
func minimalRepo() map[string]string {
	return map[string]string{
		".toleo.yaml":   minimalConfig,
		"libs/a/go.mod": "module example.com/a\n\ngo 1.24\n",
	}
}

// deps are the seams of a run on GitHub Actions in o/r.
func deps() Deps {
	return Deps{
		SigningKey: signingKey,
		Platform:   platformtest.NewFake(platformtest.Scene{Repository: "o/r"}),
	}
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
	languagetest.Use(t, gomod.Loader{})
	var stdout, stderr bytes.Buffer
	if env.Stdout == nil {
		env.Stdout = &stdout
	}
	env.Stderr = &stderr
	if env.Terminal == nil {
		env.Terminal = func(spec.Stream) bool { return false }
	}
	app := cli.New(spec.Identity{Name: "toleo", Owner: "toleo", Repo: "toleo", EnvPrefix: "TOLEO", DirName: "toleo"})
	app.Add(Command(d))
	code := app.ExecuteArgs(env, append([]string{Name}, args...))
	return result{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

func runIn(t *testing.T, dir string, args ...string) result {
	t.Helper()
	return execute(t, deps(), &spec.Env{WorkDir: dir}, args...)
}

// rendered is what the pipeline of minimalRepo renders to in o/r.
func rendered(t *testing.T) map[string]platform.File {
	t.Helper()
	files, err := githubactions.Renderer{}.Render(pipeline.Model{
		DefaultBranch: "main",
		Build:         map[string]string{"contents": "read"},
		Ship:          map[string]string{"contents": "read"},
		Modules:       []pipeline.Module{{Path: "libs/a", ID: "libs-a", Requires: []string{}, Toolchain: "go"}},
	}, platform.RenderInput{SigningKey: signingKey, Repository: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]platform.File{}
	for _, f := range files {
		out[f.Path] = f
	}
	return out
}

func readFile(t *testing.T, dir, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(name)))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func exists(dir, name string) bool {
	_, err := os.Stat(filepath.Join(dir, filepath.FromSlash(name)))
	return err == nil
}

func write(t *testing.T, dir, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(name)), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func golden(t *testing.T, name, got string) {
	t.Helper()
	p := filepath.Join("testdata", name)
	if *update {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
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

func errorCode(t *testing.T, stdout string) string {
	t.Helper()
	var env struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(stdout), &env); err != nil {
		t.Fatalf("not an envelope: %v\n%s", err, stdout)
	}
	return env.Error.Code
}

// synced returns a repository whose pipeline files are what minimalRepo renders.
func synced(t *testing.T) string {
	t.Helper()
	dir := newRepo(t, minimalRepo())
	if r := runIn(t, dir, "sync"); r.code != 0 {
		t.Fatalf("sync: exit %d, stderr %q", r.code, r.stderr)
	}
	return dir
}

func TestSyncCreatesEveryFile(t *testing.T) {
	dir := newRepo(t, minimalRepo())
	r := runIn(t, dir, "sync")
	if r.code != 0 {
		t.Fatalf("exit %d, stderr %q", r.code, r.stderr)
	}
	for p, f := range rendered(t) {
		if got := readFile(t, dir, p); got != string(f.Content) {
			t.Errorf("%s differs from its rendering", p)
		}
	}
	want := "created " + actionPath + "\ncreated " + buildPath + "\ncreated " + shipPath + "\ncreated " + validatePath + "\ncreated " + workflowPath + "\n"
	if r.stdout != want {
		t.Errorf("stdout = %q, want %q", r.stdout, want)
	}
	info, err := os.Stat(filepath.Join(dir, workflowPath))
	if err != nil || info.Mode().Perm() != 0o644 {
		t.Errorf("mode = %v, %v, want 0644", info, err)
	}
}

func TestSyncOfAMatchingRepositoryWritesNothing(t *testing.T) {
	dir := synced(t)
	r := runIn(t, dir, "sync")
	if r.code != 0 || r.stdout != "All 5 file(s) match.\n" {
		t.Errorf("exit %d, stdout %q", r.code, r.stdout)
	}
}

func TestANewRequirementBetweenModulesIsDriftUntilSync(t *testing.T) {
	dir := synced(t)
	write(t, dir, ".toleo.yaml", minimalConfig+"  - path: libs/b\n    language: go\n")
	if err := os.MkdirAll(filepath.Join(dir, "libs/b"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(t, dir, "libs/b/go.mod", "module example.com/b\n\ngo 1.24\n\nrequire example.com/a v1.0.0\n")
	r := runIn(t, dir, "check", "--json")
	if r.code == 0 || !strings.Contains(r.stdout, `"status": "drifted"`) || !strings.Contains(r.stderr, "need changing") {
		t.Fatalf("exit %d, stdout %q, stderr %q", r.code, r.stdout, r.stderr)
	}
	if r := runIn(t, dir, "sync", "--yes"); r.code != 0 {
		t.Fatalf("sync: exit %d, stderr %q", r.code, r.stderr)
	}
	if got := readFile(t, dir, workflowPath); !strings.Contains(got, "tag-libs-b:\n    needs: [plan, build-libs-b, tag-libs-a]") {
		t.Errorf("the workflow does not chain libs/b behind libs/a:\n%s", got)
	}
}

func TestSyncNeverOverwritesAScaffold(t *testing.T) {
	dir := synced(t)
	own := platform.ContractLine() + "\nname: mine\n"
	for _, p := range []string{buildPath, shipPath, validatePath} {
		write(t, dir, p, own)
	}
	if r := runIn(t, dir, "check"); r.code != 0 {
		t.Errorf("check of edited scaffolds: exit %d, stdout %q", r.code, r.stdout)
	}
	if r := runIn(t, dir, "sync", "--yes"); r.code != 0 {
		t.Fatalf("exit %d, stderr %q", r.code, r.stderr)
	}
	for _, p := range []string{buildPath, shipPath, validatePath} {
		if got := readFile(t, dir, p); got != own {
			t.Errorf("%s was overwritten: %q", p, got)
		}
	}
}

func TestSyncRecreatesAMissingScaffold(t *testing.T) {
	dir := synced(t)
	if err := os.Remove(filepath.Join(dir, shipPath)); err != nil {
		t.Fatal(err)
	}
	r := runIn(t, dir, "sync")
	if r.code != 0 || r.stdout != "created "+shipPath+"\n" || !exists(dir, shipPath) {
		t.Errorf("exit %d, stdout %q", r.code, r.stdout)
	}
}

func TestSyncRefusesToOverwriteADriftedFileWithoutYes(t *testing.T) {
	dir := synced(t)
	drifted := "# edited by hand\n"
	write(t, dir, workflowPath, drifted)
	if err := os.Remove(filepath.Join(dir, shipPath)); err != nil {
		t.Fatal(err)
	}
	r := runIn(t, dir, "sync", "--json")
	if r.code == 0 || errorCode(t, r.stdout) != CodeConfirm || !strings.Contains(r.stdout, "--yes") {
		t.Errorf("exit %d, stdout %q", r.code, r.stdout)
	}
	if got := readFile(t, dir, workflowPath); got != drifted {
		t.Error("the drifted file was overwritten")
	}
	if exists(dir, shipPath) {
		t.Error("an unconfirmed sync wrote the missing scaffold")
	}

	r = runIn(t, dir, "sync", "--yes")
	if r.code != 0 {
		t.Fatalf("exit %d, stderr %q", r.code, r.stderr)
	}
	if want := "created " + shipPath + "\nupdated " + workflowPath + "\n"; r.stdout != want {
		t.Errorf("stdout = %q, want %q", r.stdout, want)
	}
	if got := readFile(t, dir, workflowPath); got != string(rendered(t)[workflowPath].Content) {
		t.Error("the drifted file was not rewritten")
	}
}

// fakePrompter answers Confirm with answer and records the question.
type fakePrompter struct {
	prompt.Prompter
	answer   bool
	question string
}

func (f *fakePrompter) Confirm(q string) (bool, error) {
	f.question = q
	return f.answer, nil
}

func TestSyncAsksOnATerminal(t *testing.T) {
	for _, answer := range []bool{true, false} {
		dir := synced(t)
		write(t, dir, workflowPath, "x\n")
		fp := &fakePrompter{answer: answer}
		var gotTTY bool
		d := deps()
		d.Prompter = func(isTTY bool, a prompt.ScriptedAnswers) prompt.Prompter {
			gotTTY = isTTY && !a.Yes
			return fp
		}
		env := &spec.Env{WorkDir: dir, Terminal: func(s spec.Stream) bool { return s == spec.Stdin }}
		r := execute(t, d, env, "sync")
		if r.code != 0 || !gotTTY || !strings.Contains(fp.question, workflowPath) {
			t.Fatalf("answer %v: exit %d, tty %v, question %q, stderr %q", answer, r.code, gotTTY, fp.question, r.stderr)
		}
		rewritten := readFile(t, dir, workflowPath) != "x\n"
		if rewritten != answer {
			t.Errorf("answer %v: rewritten = %v", answer, rewritten)
		}
		if !answer && r.stdout != "Nothing written: the overwrite was declined.\n" {
			t.Errorf("declined stdout = %q", r.stdout)
		}
	}
}

func TestSyncFailsWhenNobodyCanConfirm(t *testing.T) {
	dir := synced(t)
	write(t, dir, workflowPath, "x\n")
	d := deps()
	d.Prompter = func(bool, prompt.ScriptedAnswers) prompt.Prompter { return failingPrompter{} }
	r := execute(t, d, &spec.Env{WorkDir: dir}, "sync", "--json")
	if r.code == 0 || errorCode(t, r.stdout) != CodeConfirm {
		t.Errorf("exit %d, stdout %q", r.code, r.stdout)
	}
}

type failingPrompter struct{ prompt.Prompter }

func (failingPrompter) Confirm(string) (bool, error) { return false, errors.New("no terminal") }

func TestSyncDryRunWritesNothingAndReportsEveryWrite(t *testing.T) {
	files := minimalRepo()
	files[workflowPath] = "# drifted\n"
	dir := newRepo(t, files)
	r := runIn(t, dir, "sync", "--dry-run")
	if r.code != 0 {
		t.Fatalf("exit %d, stderr %q", r.code, r.stderr)
	}
	want := "would create " + actionPath + "\nwould create " + buildPath + "\nwould create " + shipPath + "\nwould create " + validatePath + "\nwould update " + workflowPath + "\n"
	if r.stdout != want {
		t.Errorf("stdout = %q, want %q", r.stdout, want)
	}
	if exists(dir, buildPath) || readFile(t, dir, workflowPath) != "# drifted\n" {
		t.Error("a dry run wrote a file")
	}

	r = runIn(t, dir, "sync", "--dry-run", "--json")
	if r.code != 0 || r.stderr != want {
		t.Fatalf("exit %d, stderr %q", r.code, r.stderr)
	}
	var env struct {
		Command string     `json:"command"`
		Data    SyncReport `json:"data"`
	}
	if err := json.Unmarshal([]byte(r.stdout), &env); err != nil {
		t.Fatal(err)
	}
	wantData := SyncReport{
		DryRun: true,
		Files: []FileReport{
			{actionPath, StatusMissing, platform.ModeManaged},
			{buildPath, StatusMissing, platform.ModeScaffold},
			{shipPath, StatusMissing, platform.ModeScaffold},
			{validatePath, StatusMissing, platform.ModeScaffold},
			{workflowPath, StatusDrifted, platform.ModeManaged},
		},
		Changes: []Change{{actionPath, ChangeCreate}, {buildPath, ChangeCreate}, {shipPath, ChangeCreate}, {validatePath, ChangeCreate}, {workflowPath, ChangeUpdate}},
	}
	if env.Command != SyncName || !reflect.DeepEqual(env.Data, wantData) {
		t.Errorf("envelope = %+v, want %+v", env, wantData)
	}
}

func TestSyncJSONOfAMatchingRepositoryHasEmptyChanges(t *testing.T) {
	r := runIn(t, synced(t), "sync", "--json")
	if r.code != 0 || !strings.Contains(r.stdout, `"changes": []`) || !strings.Contains(r.stdout, `"dry_run": false`) {
		t.Errorf("exit %d, stdout %s", r.code, r.stdout)
	}
}

func TestCheckReportsEveryStatus(t *testing.T) {
	dir := synced(t)
	if r := runIn(t, dir, "check"); r.code != 0 || !strings.HasPrefix(r.stdout, "All 5 file(s) match.\n") {
		t.Errorf("clean: exit %d, stdout %q", r.code, r.stdout)
	}
	write(t, dir, workflowPath, "x\n")
	if err := os.Remove(filepath.Join(dir, buildPath)); err != nil {
		t.Fatal(err)
	}
	r := runIn(t, dir, "check")
	want := "2 of 5 file(s) need changing:\n" +
		"  ok       " + actionPath + " (managed)\n" +
		"  missing  " + buildPath + " (scaffold)\n" +
		"  ok       " + shipPath + " (scaffold)\n" +
		"  ok       " + validatePath + " (scaffold)\n" +
		"  drifted  " + workflowPath + " (managed)\n"
	if r.code == 0 || r.stdout != want || !strings.Contains(r.stderr, "2 of 5 file(s) need changing: run `toleo repo sync`") {
		t.Errorf("exit %d, stdout %q, stderr %q", r.code, r.stdout, r.stderr)
	}
}

func TestCheckJSONMatchesTheSchema(t *testing.T) {
	dir := synced(t)
	write(t, dir, workflowPath, "x\n")
	if err := os.Remove(filepath.Join(dir, shipPath)); err != nil {
		t.Fatal(err)
	}
	r := runIn(t, dir, "check", "--json")
	if r.code == 0 {
		t.Error("check of a drifted repository exited 0")
	}
	golden(t, "check_drifted.json", r.stdout)
}

func TestCheckAndSyncRequireAValidConfiguration(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"missing": {},
		"invalid": {".toleo.yaml": "version: 2\n"},
		"removed": {".toleo.yaml": minimalConfig + "pipeline:\n  source: local\n"},
	} {
		for _, cmd := range []string{"check", "sync"} {
			r := runIn(t, newRepo(t, files), cmd, "--json")
			if r.code == 0 || errorCode(t, r.stdout) != CodeConfig {
				t.Errorf("%s %s: exit %d, stdout %q", name, cmd, r.code, r.stdout)
			}
		}
	}
}

func TestCheckAndSyncReportAWorkspaceThatCannotBeLoadedAsAWorkspaceError(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"no manifest": {".toleo.yaml": minimalConfig},
		"two modules, one job id": {
			".toleo.yaml":   minimalConfig + "  - path: libs-a\n    language: go\n",
			"libs/a/go.mod": "module example.com/a\n\ngo 1.24\n",
			"libs-a/go.mod": "module example.com/b\n\ngo 1.24\n",
		},
	} {
		dir := newRepo(t, files)
		for _, cmd := range []string{"check", "sync"} {
			r := runIn(t, dir, cmd, "--json")
			if r.code == 0 || errorCode(t, r.stdout) != CodeWorkspace {
				t.Errorf("%s %s: exit %d, stdout %q", name, cmd, r.code, r.stdout)
			}
		}
		if exists(dir, workflowPath) {
			t.Errorf("%s: sync wrote the workflow", name)
		}
	}
}

// failRun is a git that fails.
func failRun(string, ...string) ([]byte, error) { return nil, errors.New("no such remote") }

func TestTheRepositoryComesFromThePlatformElseTheOriginRemote(t *testing.T) {
	dir := newRepo(t, minimalRepo())
	// The platform reports nothing, so the remote names the repository: pedromvgomes/toleo builds
	// from source.
	d := deps()
	d.Platform = platformtest.NewFake(platformtest.Scene{})
	var ran []string
	d.Run = func(dir string, args ...string) ([]byte, error) {
		ran = append(ran, dir+": "+strings.Join(args, " "))
		return []byte("git@github.com:pedromvgomes/toleo.git\n"), nil
	}
	r := execute(t, d, &spec.Env{WorkDir: dir}, "sync")
	if r.code != 0 {
		t.Fatalf("exit %d, stderr %q", r.code, r.stderr)
	}
	if want := []string{dir + ": remote get-url origin"}; !reflect.DeepEqual(ran, want) {
		t.Errorf("git ran %v, want %v", ran, want)
	}
	if got := readFile(t, dir, actionPath); !strings.Contains(got, "go -C source/toleo build") {
		t.Errorf("the action of pedromvgomes/toleo does not build from source:\n%s", got)
	}

	// The platform wins over the remote.
	dir = newRepo(t, minimalRepo())
	d = deps()
	d.Run = func(string, ...string) ([]byte, error) {
		t.Error("git ran although the platform names the repository")
		return nil, nil
	}
	if r := execute(t, d, &spec.Env{WorkDir: dir}, "sync"); r.code != 0 {
		t.Fatalf("exit %d, stderr %q", r.code, r.stderr)
	}
	if got := readFile(t, dir, actionPath); !strings.Contains(got, "gh release download") {
		t.Errorf("the action of o/r does not download a release:\n%s", got)
	}
}

func TestAnUnresolvedRepositoryFailsNamingWhereItLooked(t *testing.T) {
	dir := newRepo(t, minimalRepo())
	d := deps()
	d.Platform = platformtest.NewFake(platformtest.Scene{})
	d.Run = failRun
	for _, cmd := range []string{"check", "sync"} {
		r := execute(t, d, &spec.Env{WorkDir: dir}, cmd, "--json")
		if r.code == 0 || errorCode(t, r.stdout) != CodeRepository ||
			!strings.Contains(r.stdout, "GITHUB_REPOSITORY") || !strings.Contains(r.stdout, "origin") {
			t.Errorf("%s: exit %d, stdout %q", cmd, r.code, r.stdout)
		}
	}
	if exists(dir, workflowPath) {
		t.Error("sync wrote the workflow without a repository")
	}
}

func TestAMalformedRepositoryFromThePlatformIsNamedAsSuch(t *testing.T) {
	d := deps()
	d.Platform = platformtest.NewFake(platformtest.Scene{Repository: "not-a-repository"})
	d.Run = func(string, ...string) ([]byte, error) {
		t.Error("git ran although the platform reported a repository")
		return nil, nil
	}
	r := execute(t, d, &spec.Env{WorkDir: newRepo(t, minimalRepo())}, "check", "--json")
	if r.code == 0 || errorCode(t, r.stdout) != CodeRepository ||
		!strings.Contains(r.stdout, "not-a-repository") || !strings.Contains(r.stdout, "not owner/name") {
		t.Errorf("exit %d, stdout %q", r.code, r.stdout)
	}
}

func TestTheDefaultsReadTheEnvironmentAndRunGit(t *testing.T) {
	// The platform is GitHub Actions, read through the invocation's environment.
	dir := newRepo(t, minimalRepo())
	env := &spec.Env{WorkDir: dir, LookupEnv: func(k string) (string, bool) {
		return "o/r", k == githubactions.RepositoryVar
	}}
	if r := execute(t, Deps{SigningKey: signingKey}, env, "sync"); r.code != 0 {
		t.Fatalf("exit %d, stderr %q", r.code, r.stderr)
	}
	if got := readFile(t, dir, workflowPath); got != string(rendered(t)[workflowPath].Content) {
		t.Error("the default renderer did not render GitHub Actions' workflow")
	}

	// Git is the git binary, run in the working directory.
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	dir = newRepo(t, minimalRepo())
	for _, args := range [][]string{{"init", "-q"}, {"remote", "add", "origin", "https://github.com/o/r.git"}} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	if r := execute(t, Deps{SigningKey: signingKey}, &spec.Env{WorkDir: dir}, "sync"); r.code != 0 {
		t.Fatalf("exit %d, stderr %q", r.code, r.stderr)
	}
	if got := readFile(t, dir, actionPath); !strings.Contains(got, signingKey) {
		t.Error("the action does not carry the signing key")
	}
}

// failRenderer is a renderer that fails.
type failRenderer struct{}

func (failRenderer) Render(pipeline.Model, platform.RenderInput) ([]platform.File, error) {
	return nil, errors.New("cannot render")
}

func TestARenderingFailureFailsTheCommand(t *testing.T) {
	d := deps()
	d.Renderer = failRenderer{}
	for _, cmd := range []string{"check", "sync"} {
		r := execute(t, d, &spec.Env{WorkDir: newRepo(t, minimalRepo())}, cmd)
		if r.code == 0 || !strings.Contains(r.stderr, "cannot render") {
			t.Errorf("%s: exit %d, stderr %q", cmd, r.code, r.stderr)
		}
	}
}

// failFS is a repository whose writes fail.
type failFS struct{ fs.FS }

func (failFS) WriteFile(string, []byte) error { return errors.New("disk full") }

func memRepo() fstest.MapFS {
	files := fstest.MapFS{}
	for name, content := range minimalRepo() {
		files[name] = &fstest.MapFile{Data: []byte(content)}
	}
	return files
}

func TestSyncReportsAFailedWrite(t *testing.T) {
	var opened string
	d := deps()
	d.FS = func(dir string) FS {
		opened = dir
		return failFS{memRepo()}
	}
	r := execute(t, d, &spec.Env{}, "sync")
	if r.code == 0 || !strings.Contains(r.stderr, "write "+actionPath) || !strings.Contains(r.stderr, "disk full") {
		t.Errorf("exit %d, stderr %q", r.code, r.stderr)
	}
	if opened != "." {
		t.Errorf("an invocation without a working directory opened %q, want .", opened)
	}
}

func TestCheckReportsAnUnreadableFile(t *testing.T) {
	files := memRepo()
	files[workflowPath+"/inside"] = &fstest.MapFile{Data: []byte("a directory where the workflow belongs")}
	d := deps()
	d.FS = func(string) FS { return failFS{files} }
	for _, cmd := range []string{"check", "sync"} {
		if r := execute(t, d, &spec.Env{}, cmd); r.code == 0 || !strings.Contains(r.stderr, "read "+workflowPath) {
			t.Errorf("%s: exit %d, stderr %q", cmd, r.code, r.stderr)
		}
	}
}

// failWriter fails every write.
type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, errors.New("closed") }

func TestCheckReportsAFailureToPrint(t *testing.T) {
	dir := synced(t)
	r := execute(t, deps(), &spec.Env{WorkDir: dir, Stdout: failWriter{}}, "check")
	if r.code == 0 || !strings.Contains(r.stderr, "closed") {
		t.Errorf("exit %d, stderr %q", r.code, r.stderr)
	}
	r = execute(t, deps(), &spec.Env{WorkDir: dir, Stdout: failWriter{}}, "sync")
	if r.code == 0 {
		t.Errorf("sync: exit %d, stderr %q", r.code, r.stderr)
	}
}

func TestDirFSReportsWhatItCannotWrite(t *testing.T) {
	dir := newRepo(t, map[string]string{".github": "a file where the directory belongs"})
	if err := DirFS(dir).WriteFile(workflowPath, []byte("x")); err == nil {
		t.Error("WriteFile under a file succeeded")
	}
	dir = newRepo(t, map[string]string{workflowPath + "/inside": "x"})
	if err := DirFS(dir).WriteFile(workflowPath, []byte("x")); err == nil {
		t.Error("WriteFile over a directory succeeded")
	}
}

func TestHelpDescribesTheGroupAndItsCommands(t *testing.T) {
	r := execute(t, Deps{}, &spec.Env{}, "--help")
	for _, s := range []string{"sync", "check", "managed", "build, ship and validate"} {
		if !strings.Contains(r.stdout, s) {
			t.Errorf("repo --help does not mention %q:\n%s", s, r.stdout)
		}
	}
	for cmd, flags := range map[string][]string{"sync": {"--yes", "--dry-run", "--json"}, "check": {"--json"}} {
		r := execute(t, Deps{}, &spec.Env{}, cmd, "--help")
		for _, f := range flags {
			if r.code != 0 || !strings.Contains(r.stdout, f) {
				t.Errorf("repo %s --help: exit %d, lacks %s:\n%s", cmd, r.code, f, r.stdout)
			}
		}
	}
}

func TestAScaffoldThatNamesAnotherContractIsOutdatedAndCheckNamesIt(t *testing.T) {
	for name, content := range map[string]struct{ body, have string }{
		"none":  {"name: mine\n", "contract none"},
		"older": {"# toleo-scaffold-contract: 1\nname: mine\n", "contract 1"},
		"newer": {"# toleo-scaffold-contract: 4\nname: mine\n", "contract 4"},
	} {
		dir := synced(t)
		write(t, dir, shipPath, content.body)
		r := runIn(t, dir, "check")
		for _, want := range []string{"1 of 5 file(s) need changing", shipPath, content.have, "contracts 2 to 3", "by hand"} {
			if r.code == 0 || !strings.Contains(r.stderr, want) {
				t.Errorf("%s: exit %d, stderr %q does not contain %q", name, r.code, r.stderr, want)
			}
		}
		if strings.Contains(r.stderr, "toleo repo sync`") || !strings.Contains(r.stdout, "  outdated "+shipPath+" (scaffold)\n") {
			t.Errorf("%s: stdout %q, stderr %q", name, r.stdout, r.stderr)
		}
		if j := runIn(t, dir, "check", "--json"); !strings.Contains(j.stdout, `"status": "outdated"`) {
			t.Errorf("%s: json %s", name, j.stdout)
		}
	}
}

func TestAScaffoldThatNamesAnAcceptedContractIsOk(t *testing.T) {
	for _, line := range []string{"# toleo-scaffold-contract: 2", "# toleo-scaffold-contract: 3"} {
		dir := synced(t)
		write(t, dir, shipPath, line+"\nname: mine\n")
		if r := runIn(t, dir, "check"); r.code != 0 {
			t.Errorf("%s: exit %d, stderr %q", line, r.code, r.stderr)
		}
	}
}

func TestSyncNeverRewritesAnOutdatedScaffoldAndSaysSo(t *testing.T) {
	dir := synced(t)
	own := "name: mine\n"
	write(t, dir, buildPath, own)
	write(t, dir, workflowPath, "# drifted\n")
	r := runIn(t, dir, "sync", "--yes")
	if r.code != 0 || readFile(t, dir, buildPath) != own {
		t.Fatalf("exit %d, stderr %q, build %q", r.code, r.stderr, readFile(t, dir, buildPath))
	}
	if want := "updated " + workflowPath + "\n" + buildPath + " is outdated"; !strings.Contains(r.stdout, want) {
		t.Errorf("stdout = %q, want it to contain %q", r.stdout, want)
	}
	// Only the outdated scaffold is left: sync has nothing to write and still does not say every file matches.
	r = runIn(t, dir, "sync")
	if r.code != 0 || strings.Contains(r.stdout, "match") || !strings.Contains(r.stdout, buildPath+" is outdated") {
		t.Errorf("exit %d, stdout %q", r.code, r.stdout)
	}
	// check reports the drift and the outdated scaffold together.
	write(t, dir, workflowPath, "# drifted\n")
	c := runIn(t, dir, "check")
	if want := "2 of 5 file(s) need changing: run `toleo repo sync`; scaffold " + buildPath; c.code == 0 || !strings.Contains(c.stderr, want) {
		t.Errorf("exit %d, stderr %q, want it to contain %q", c.code, c.stderr, want)
	}
}

func TestResultProblemSaysWhatIsWrongAndHowToFixIt(t *testing.T) {
	for _, tt := range []struct {
		r    Result
		want []string
	}{
		{Result{Path: "p", Status: StatusOK}, nil},
		{Result{Path: "p", Status: StatusDrifted}, []string{"p differs from what .toleo.yaml renders", "toleo repo sync"}},
		{Result{Path: "p", Status: StatusMissing}, []string{"p is missing", "toleo repo sync"}},
		{Result{Path: "p", Status: StatusOutdated, Contract: 3, Have: 1, HaveNamed: true}, []string{"scaffold p", "contract 1", "contracts 2 to 3", "by hand"}},
		{Result{Path: "p", Status: StatusOutdated, Contract: 3}, []string{"scaffold p", "contract none", "contract 3"}},
	} {
		got := tt.r.Problem()
		if tt.want == nil && got != "" {
			t.Errorf("%+v: problem = %q, want none", tt.r, got)
		}
		for _, w := range tt.want {
			if !strings.Contains(got, w) {
				t.Errorf("%+v: problem = %q, want it to contain %q", tt.r, got, w)
			}
		}
	}
}

func TestDiffLeavesAScaffoldAloneWhenItsRenderingNamesNoContract(t *testing.T) {
	fsys := fstest.MapFS{"s.yml": {Data: []byte("anything\n")}, "c.yml": {Data: []byte(platform.ContractLine() + "\n")}}
	got, err := Diff(fsys, []platform.File{
		{Path: "s.yml", Mode: platform.ModeScaffold, Content: []byte("stub\n")},
		{Path: "c.yml", Mode: platform.ModeScaffold, Content: []byte(platform.ContractLine() + "\nstub\n")},
	})
	if err != nil || got[0].Status != StatusOK || got[1].Status != StatusOK {
		t.Errorf("Diff = %+v, %v, want both ok", got, err)
	}
}
