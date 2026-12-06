package initcmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	cli "go.vipengele.org/cli/core"
	"go.vipengele.org/cli/spec"

	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/git"
	"github.com/pedromvgomes/toleo/internal/git/gittest"
	"github.com/pedromvgomes/toleo/internal/gosum"
	"github.com/pedromvgomes/toleo/internal/language"
	"github.com/pedromvgomes/toleo/internal/language/golang"
	"github.com/pedromvgomes/toleo/internal/language/languagetest"
	"github.com/pedromvgomes/toleo/internal/output"
	"github.com/pedromvgomes/toleo/internal/planfile"
	"github.com/pedromvgomes/toleo/internal/platform/githubactions"
)

const (
	releaseConfig = "version: 1\nmodules:\n  - path: libs/a\n    language: go\n  - path: libs/b\n    language: go\n"
	releaseModA   = "module example.com/a\n\ngo 1.22\n"
	releaseModB   = "module example.com/b\n\ngo 1.22\n\nrequire example.com/a v0.2.0\n"
	releaseSrcA   = "package a\n\n// Answer is the answer.\nfunc Answer() int { return 42 }\n"
	releaseSrcB   = "package b\n\nimport \"example.com/a\"\n\n// Answer is a's answer.\nfunc Answer() int { return a.Answer() }\n"
	releasePlan   = `version: 1
releases:
  - path: libs/a
    module: example.com/a
    previous: v0.1.0
    version: v0.2.0
    level: 0
    tree: "1111111111111111111111111111111111111111"
    reason: changed
`
	// releaseInfo is the .info of A v0.2.0 at the commit time gittest fixes.
	releaseInfo = `{"Version":"v0.2.0","Time":"2024-01-01T00:00:00Z"}`
)

// proxyFilesOfA are the proxy files of A v0.2.0, relative to the proxy.
var proxyFilesOfA = []string{
	"example.com/a/@v/v0.2.0.info",
	"example.com/a/@v/v0.2.0.mod",
	"example.com/a/@v/v0.2.0.zip",
	"example.com/a/@v/list",
}

// releaseRepo returns a committed repository in which B requires A at v0.2.0,
// a version only the release plan names. With plan false the plan is left
// out.
func releaseRepo(t *testing.T, plan bool) *gittest.Repo {
	t.Helper()
	r := gittest.NewRepo(t)
	files := map[string]string{
		config.FileName: releaseConfig,
		"libs/a/go.mod": releaseModA,
		"libs/a/a.go":   releaseSrcA,
		"libs/b/go.mod": releaseModB,
		"libs/b/b.go":   releaseSrcB,
	}
	if plan {
		files[planfile.FileName] = releasePlan
	}
	for name, content := range files {
		r.Write(name, content)
	}
	r.Commit("feat: release", ".")
	return r
}

// testDeps are process boundaries that run git through run and create
// temporary directories under base.
func testDeps(t *testing.T, run git.Runner) releaseDeps {
	t.Helper()
	base := t.TempDir()
	d := osReleaseDeps()
	d.run = run
	d.tempDir = func() string { return base }
	d.mkdirTemp = func(_, pattern string) (string, error) { return os.MkdirTemp(base, pattern) }
	return d
}

// executeRelease executes "init --release" with args in dir, with the environment
// vars and the process boundaries d.
func executeRelease(t *testing.T, dir string, vars map[string]string, d releaseDeps, args ...string) result {
	t.Helper()
	var stdout, stderr bytes.Buffer
	env := &spec.Env{
		WorkDir: dir,
		Stdout:  &stdout,
		Stderr:  &stderr,
		LookupEnv: func(key string) (string, bool) {
			v, ok := vars[key]
			return v, ok
		},
		Terminal: func(spec.Stream) bool { return false },
	}
	cmd := Command()
	cmd.Run = func(_ context.Context, inv *spec.Invocation) error { return runRelease(inv, d) }
	app := cli.New(spec.Identity{Name: "toleo", Owner: "toleo", Repo: "toleo", EnvPrefix: "TOLEO", DirName: "toleo"})
	app.Add(cmd)
	code := app.ExecuteArgs(env, append([]string{Name, "--" + ReleaseFlag.Name()}, args...))
	return result{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

// releaseData decodes the data of a --release JSON envelope.
func releaseData(t *testing.T, stdout string) ReleaseResult {
	t.Helper()
	var env struct {
		Schema  int           `json:"schema"`
		Command string        `json:"command"`
		Data    ReleaseResult `json:"data"`
	}
	if err := json.Unmarshal([]byte(stdout), &env); err != nil {
		t.Fatalf("decode %q: %v", stdout, err)
	}
	if env.Schema != output.SchemaVersion || env.Command != Name {
		t.Fatalf("envelope = %d %q", env.Schema, env.Command)
	}
	return env.Data
}

// errorCode decodes the code of a JSON error envelope.
func errorCode(t *testing.T, stdout string) string {
	t.Helper()
	var env output.ErrorEnvelope
	if err := json.Unmarshal([]byte(stdout), &env); err != nil {
		t.Fatalf("decode %q: %v", stdout, err)
	}
	return env.Error.Code
}

func readFile(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestReleaseSeedsProxyWithPlannedVersions(t *testing.T) {
	r := releaseRepo(t, true)
	r.Write(WorkFileName, "go 1.22\n\nuse (\n\t./libs/a\n\t./libs/b\n)\n")
	ghEnv := filepath.Join(t.TempDir(), "github_env")
	if err := os.WriteFile(ghEnv, []byte("EARLIER=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	runnerTemp := t.TempDir()
	vars := map[string]string{githubactions.EnvFileVar: ghEnv, githubactions.TempDirVar: runnerTemp, "GOPROXY": "https://corp.example,direct"}
	got := executeRelease(t, r.Path(), vars, testDeps(t, r.Runner()))
	if got.code != 0 {
		t.Fatalf("exit %d: %s", got.code, got.stderr)
	}

	proxy := filepath.Join(runnerTemp, "toleo-proxy")
	for _, f := range proxyFilesOfA {
		if _, err := os.Stat(filepath.Join(proxy, filepath.FromSlash(f))); err != nil {
			t.Errorf("proxy file %s: %v", f, err)
		}
	}
	if got := readFile(t, filepath.Join(proxy, "example.com/a/@v/list")); got != "v0.2.0\n" {
		t.Errorf("list = %q", got)
	}
	if got := readFile(t, filepath.Join(proxy, "example.com/a/@v/v0.2.0.info")); got != releaseInfo {
		t.Errorf("info = %q", got)
	}
	if got := readFile(t, filepath.Join(proxy, "example.com/a/@v/v0.2.0.mod")); got != releaseModA {
		t.Errorf("mod = %q", got)
	}

	wantEnv := "EARLIER=1\n" +
		"GOWORK=off\n" +
		"GOFLAGS=-mod=mod\n" +
		"GOPROXY=file://" + filepath.ToSlash(proxy) + ",https://corp.example,direct\n" +
		"GONOSUMDB=example.com/a\n"
	if got := readFile(t, ghEnv); got != wantEnv {
		t.Errorf("GITHUB_ENV =\n%s\nwant\n%s", got, wantEnv)
	}
	wantOut := "environment appended to " + ghEnv + ":\n" + strings.ReplaceAll(strings.TrimPrefix(wantEnv, "EARLIER=1\n"), "GO", "  GO")
	if got.stdout != wantOut {
		t.Errorf("stdout =\n%s\nwant\n%s", got.stdout, wantOut)
	}
	wantErr := proxy + " serves example.com/a@v0.2.0\nnote: go.work is ignored because GOWORK=off\n"
	if got.stderr != wantErr {
		t.Errorf("stderr = %q, want %q", got.stderr, wantErr)
	}
}

func TestReleaseSeedingTwiceKeepsTheProxy(t *testing.T) {
	r := releaseRepo(t, true)
	runnerTemp := t.TempDir()
	proxy := filepath.Join(runnerTemp, "toleo-proxy")
	vars := map[string]string{githubactions.TempDirVar: runnerTemp}
	for range 2 {
		if got := executeRelease(t, r.Path(), vars, testDeps(t, r.Runner())); got.code != 0 {
			t.Fatalf("exit %d: %s", got.code, got.stderr)
		}
	}
	if got := readFile(t, filepath.Join(proxy, "example.com/a/@v/list")); got != "v0.2.0\n" {
		t.Errorf("list = %q", got)
	}
}

func TestReleasePrintsExportLinesAndJSON(t *testing.T) {
	r := releaseRepo(t, true)
	runnerTemp := t.TempDir()
	proxy := filepath.Join(runnerTemp, "toleo-proxy")
	vars := map[string]string{githubactions.TempDirVar: runnerTemp}

	got := executeRelease(t, r.Path(), vars, testDeps(t, r.Runner()))
	if got.code != 0 {
		t.Fatalf("exit %d: %s", got.code, got.stderr)
	}
	wantOut := "export GOWORK='off'\n" +
		"export GOFLAGS='-mod=mod'\n" +
		"export GOPROXY='file://" + filepath.ToSlash(proxy) + "," + golang.DefaultGOPROXY + "'\n" +
		"export GONOSUMDB='example.com/a'\n"
	if got.stdout != wantOut {
		t.Errorf("stdout =\n%s\nwant\n%s", got.stdout, wantOut)
	}

	got = executeRelease(t, r.Path(), vars, testDeps(t, r.Runner()), "--json")
	if got.code != 0 {
		t.Fatalf("exit %d: %s", got.code, got.stderr)
	}
	want := ReleaseResult{
		Mode: ModeRelease,
		Env: map[string]string{
			"GOWORK":    "off",
			"GOFLAGS":   "-mod=mod",
			"GOPROXY":   "file://" + filepath.ToSlash(proxy) + "," + golang.DefaultGOPROXY,
			"GONOSUMDB": "example.com/a",
		},
		ProxyDir: proxy,
		Proxy:    []ProxyVersion{{Module: "example.com/a", Version: "v0.2.0", Dir: "libs/a", Files: proxyFilesOfA}},
	}
	if data := releaseData(t, got.stdout); !reflect.DeepEqual(data, want) {
		t.Errorf("data = %+v, want %+v", data, want)
	}
}

func TestReleaseSeedsANewTemporaryDirectoryByDefault(t *testing.T) {
	r := releaseRepo(t, true)
	d := testDeps(t, r.Runner())
	got := executeRelease(t, r.Path(), nil, d, "--json")
	if got.code != 0 {
		t.Fatalf("exit %d: %s", got.code, got.stderr)
	}
	data := releaseData(t, got.stdout)
	if filepath.Dir(data.ProxyDir) != d.tempDir() || !strings.HasPrefix(filepath.Base(data.ProxyDir), "toleo-proxy-") {
		t.Errorf("proxy dir = %s, want a toleo-proxy- directory in %s", data.ProxyDir, d.tempDir())
	}
	if _, err := os.Stat(filepath.Join(data.ProxyDir, "example.com/a/@v/list")); err != nil {
		t.Error(err)
	}
}

func TestReleaseSortsGONOSUMDBByModulePath(t *testing.T) {
	r := releaseRepo(t, false)
	r.Write(planfile.FileName, `version: 1
releases:
  - path: libs/b
    module: example.com/b
    version: v0.1.0
    level: 1
    tree: "2222222222222222222222222222222222222222"
    reason: changed
`+strings.TrimPrefix(releasePlan, "version: 1\nreleases:\n"))
	r.Commit("feat: release b", ".")
	got := executeRelease(t, r.Path(), nil, testDeps(t, r.Runner()), "--json")
	if got.code != 0 {
		t.Fatalf("exit %d: %s", got.code, got.stderr)
	}
	data := releaseData(t, got.stdout)
	if want := "example.com/a,example.com/b"; data.Env["GONOSUMDB"] != want {
		t.Errorf("GONOSUMDB = %q, want %q", data.Env["GONOSUMDB"], want)
	}
	if len(data.Proxy) != 2 || data.Proxy[0].Module != "example.com/b" || data.Proxy[1].Module != "example.com/a" {
		t.Errorf("proxy = %+v, want b then a in plan order", data.Proxy)
	}
}

func TestReleaseEnvironmentBuildsConsumerOfUntaggedVersion(t *testing.T) {
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Fatalf("go binary: %v", err)
	}
	r := releaseRepo(t, true)
	r.Write(WorkFileName, "go 1.22\n\nuse (\n\t./libs/a\n\t./libs/b\n)\n")
	ghEnv := filepath.Join(t.TempDir(), "github_env")
	vars := map[string]string{githubactions.EnvFileVar: ghEnv, "GOPROXY": "off"}
	if got := executeRelease(t, r.Path(), vars, testDeps(t, r.Runner())); got.code != 0 {
		t.Fatalf("exit %d: %s", got.code, got.stderr)
	}
	if tags := r.Run("tag", "--list"); tags != "" {
		t.Fatalf("tags = %q, want none", tags)
	}

	home := t.TempDir()
	base := []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + home,
		"TMPDIR=" + t.TempDir(),
		"GOENV=off",
		"GOTOOLCHAIN=local",
		"GOPATH=" + filepath.Join(home, "gopath"),
		"GOCACHE=" + filepath.Join(home, "cache"),
		"GOMODCACHE=" + filepath.Join(home, "modcache"),
	}
	goCmd := func(env []string, args ...string) (string, error) {
		cmd := exec.Command(goBin, args...)
		cmd.Dir = filepath.Join(r.Path(), "libs", "b")
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	t.Cleanup(func() { _, _ = goCmd(base, "clean", "-modcache") })

	if out, err := goCmd(append(base, "GOWORK=off", "GOFLAGS=-mod=mod", "GOPROXY=off"), "build", "./..."); err == nil {
		t.Fatalf("go build without the proxy succeeded:\n%s", out)
	}
	env := append([]string(nil), base...)
	env = append(env, strings.Fields(readFile(t, ghEnv))...)
	if out, err := goCmd(env, "build", "./..."); err != nil {
		t.Fatalf("go build with %v: %v\n%s", env, err, out)
	}
}

// TestReleaseEnvironmentBuildsAVanityPathConsumerUnderReadonly releases hatua.dev/go from go/,
// tagged with the prefix go/, to hatua.dev/runner in runner/, whose go.mod and go.sum already
// name the planned version as the release pull request leaves them. The seeded proxy serves it by
// module path, so runner builds with GOWORK=off under -mod=readonly and its files stay as they are.
func TestReleaseEnvironmentBuildsAVanityPathConsumerUnderReadonly(t *testing.T) {
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Fatalf("go binary: %v", err)
	}
	const goModRunner = "module hatua.dev/runner\n\ngo 1.22\n\nrequire hatua.dev/go v0.2.0\n"
	r := gittest.NewRepo(t)
	for name, content := range map[string]string{
		config.FileName: "version: 1\nmodules:\n" +
			"  - path: go\n    language: go\n    distribution: registry\n    tag_prefix: go/\n" +
			"  - path: runner\n    language: go\n    distribution: registry\n    tag_prefix: runner/\n",
		"go/go.mod":      "module hatua.dev/go\n\ngo 1.22\n",
		"go/hatua.go":    "package hatua\n\n// Hello greets.\nfunc Hello() string { return \"hi\" }\n",
		"runner/go.mod":  goModRunner,
		"runner/main.go": "package main\n\nimport \"hatua.dev/go\"\n\nfunc main() { println(hatua.Hello()) }\n",
	} {
		r.Write(name, content)
	}
	r.Commit("feat: modules", ".")
	r.Tag("go/v0.1.0")
	goSum := goSumOf(t, r, "go", "hatua.dev/go", "v0.2.0")
	r.Write("runner/go.sum", goSum)
	r.Write(planfile.FileName, `version: 1
releases:
  - path: go
    module: hatua.dev/go
    previous: v0.1.0
    version: v0.2.0
    level: 0
    tree: "1111111111111111111111111111111111111111"
    reason: changed
`)
	r.Commit("chore: release", ".")

	ghEnv := filepath.Join(t.TempDir(), "github_env")
	vars := map[string]string{githubactions.EnvFileVar: ghEnv, "GOPROXY": "off"}
	if got := executeRelease(t, r.Path(), vars, testDeps(t, r.Runner())); got.code != 0 {
		t.Fatalf("exit %d: %s", got.code, got.stderr)
	}

	home := t.TempDir()
	env := []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + home,
		"TMPDIR=" + t.TempDir(),
		"GOENV=off",
		"GOTOOLCHAIN=local",
		"GOPATH=" + filepath.Join(home, "gopath"),
		"GOCACHE=" + filepath.Join(home, "cache"),
		"GOMODCACHE=" + filepath.Join(home, "modcache"),
	}
	env = append(env, strings.Fields(readFile(t, ghEnv))...)
	if !slices.Contains(env, "GOWORK=off") {
		t.Fatalf("environment %v sets no GOWORK=off", env)
	}
	env = append(env, "GOFLAGS=-mod=readonly")
	goCmd := func(args ...string) (string, error) {
		cmd := exec.Command(goBin, args...)
		cmd.Dir = filepath.Join(r.Path(), "runner")
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		return string(out), err
	}
	t.Cleanup(func() { _, _ = goCmd("clean", "-modcache") })
	if out, err := goCmd("build", "./..."); err != nil {
		t.Fatalf("go build with %v: %v\n%s", env, err, out)
	}
	if got := readFile(t, filepath.Join(r.Path(), "runner", "go.mod")); got != goModRunner {
		t.Errorf("runner/go.mod changed: %q", got)
	}
	if got := readFile(t, filepath.Join(r.Path(), "runner", "go.sum")); got != goSum {
		t.Errorf("runner/go.sum changed: %q", got)
	}
}

// goSumOf returns the two go.sum lines of modulePath at version, built from dir at HEAD.
func goSumOf(t *testing.T, r *gittest.Repo, dir, modulePath, version string) string {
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
	goMod, err := r.Git().ShowFile("HEAD", dir+"/go.mod")
	if err != nil {
		t.Fatal(err)
	}
	zipHash, modHash, err := gosum.Hashes(zipPath, goMod)
	if err != nil {
		t.Fatal(err)
	}
	return string(gosum.UpdateSums(nil, []gosum.Entry{{Module: modulePath, Version: version, ZipHash: zipHash, ModHash: modHash}}))
}

func TestReleaseWithoutPlanSetsOnlyGOWORK(t *testing.T) {
	r := releaseRepo(t, false)
	runnerTemp := t.TempDir()
	ghEnv := filepath.Join(t.TempDir(), "github_env")
	vars := map[string]string{githubactions.TempDirVar: runnerTemp}

	got := executeRelease(t, r.Path(), vars, testDeps(t, r.Runner()))
	if got.code != 0 || got.stdout != "export GOWORK='off'\n" || got.stderr != "" {
		t.Errorf("got %+v", got)
	}

	vars[githubactions.EnvFileVar] = ghEnv
	got = executeRelease(t, r.Path(), vars, testDeps(t, r.Runner()), "--json")
	if got.code != 0 {
		t.Fatalf("exit %d: %s", got.code, got.stderr)
	}
	want := ReleaseResult{Mode: ModeRelease, Env: map[string]string{"GOWORK": "off"}, GitHubEnv: ghEnv, Proxy: []ProxyVersion{}}
	if data := releaseData(t, got.stdout); !reflect.DeepEqual(data, want) {
		t.Errorf("data = %+v, want %+v", data, want)
	}
	if got := readFile(t, ghEnv); got != "GOWORK=off\n" {
		t.Errorf("GITHUB_ENV = %q", got)
	}
	if _, err := os.Stat(filepath.Join(runnerTemp, "toleo-proxy")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("proxy directory exists: %v", err)
	}
}

func TestReleaseSeedsNoProxyEntryForAModuleDistributedAsAssets(t *testing.T) {
	r := releaseRepo(t, true)
	r.Write(config.FileName, "version: 1\nmodules:\n  - path: libs/a\n    language: go\n    distribution: assets\n  - path: libs/b\n    language: go\n")
	runnerTemp := t.TempDir()
	got := executeRelease(t, r.Path(), map[string]string{githubactions.TempDirVar: runnerTemp}, testDeps(t, r.Runner()), "--json")
	if got.code != 0 {
		t.Fatalf("exit %d: %s", got.code, got.stderr)
	}
	want := ReleaseResult{Mode: ModeRelease, Env: map[string]string{"GOWORK": "off"}, Proxy: []ProxyVersion{}}
	if data := releaseData(t, got.stdout); !reflect.DeepEqual(data, want) {
		t.Errorf("data = %+v, want %+v", data, want)
	}
	if _, err := os.Stat(filepath.Join(runnerTemp, "toleo-proxy")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("proxy directory exists: %v", err)
	}
}

func TestReleaseWithEmptyPlanSetsOnlyGOWORK(t *testing.T) {
	r := releaseRepo(t, false)
	r.Write(planfile.FileName, "version: 1\nreleases: []\n")
	got := executeRelease(t, r.Path(), nil, testDeps(t, r.Runner()))
	if got.code != 0 || got.stdout != "export GOWORK='off'\n" {
		t.Errorf("got %+v", got)
	}
}

func TestReleaseDryRunCreatesAndWritesNothing(t *testing.T) {
	r := releaseRepo(t, true)
	runnerTemp := t.TempDir()
	proxy := filepath.Join(runnerTemp, "toleo-proxy")
	ghEnv := filepath.Join(t.TempDir(), "github_env")
	vars := map[string]string{githubactions.TempDirVar: runnerTemp, githubactions.EnvFileVar: ghEnv}

	got := executeRelease(t, r.Path(), vars, testDeps(t, r.Runner()), "--dry-run")
	if got.code != 0 {
		t.Fatalf("exit %d: %s", got.code, got.stderr)
	}
	goproxy := "file://" + filepath.ToSlash(proxy) + "," + golang.DefaultGOPROXY
	wantOut := "would create " + proxy + "\n" +
		"would seed " + proxy + " with example.com/a@v0.2.0\n" +
		"would append GOWORK, GOFLAGS, GOPROXY, GONOSUMDB to " + ghEnv + "\n" +
		"environment to append to " + ghEnv + ":\n" +
		"  GOWORK=off\n  GOFLAGS=-mod=mod\n  GOPROXY=" + goproxy + "\n  GONOSUMDB=example.com/a\n"
	for _, f := range proxyFilesOfA {
		wantOut += "proxy file " + filepath.ToSlash(proxy) + "/" + f + "\n"
	}
	if got.stdout != wantOut {
		t.Errorf("stdout =\n%s\nwant\n%s", got.stdout, wantOut)
	}

	got = executeRelease(t, r.Path(), vars, testDeps(t, r.Runner()), "--dry-run", "--json")
	if got.code != 0 {
		t.Fatalf("exit %d: %s", got.code, got.stderr)
	}
	if data := releaseData(t, got.stdout); data.Mode != ModeReleaseDryRun || data.ProxyDir != proxy || data.Env["GOPROXY"] != goproxy {
		t.Errorf("data = %+v", data)
	}
	for _, p := range []string{proxy, ghEnv} {
		if _, err := os.Stat(p); !errors.Is(err, fs.ErrNotExist) {
			t.Errorf("%s exists: %v", p, err)
		}
	}
}

func TestReleaseDryRunReportsTemporaryDirectoryPattern(t *testing.T) {
	r := releaseRepo(t, true)
	d := testDeps(t, r.Runner())
	got := executeRelease(t, r.Path(), nil, d, "--dry-run", "--json")
	if got.code != 0 {
		t.Fatalf("exit %d: %s", got.code, got.stderr)
	}
	want := filepath.Join(d.tempDir(), "toleo-proxy-*")
	if data := releaseData(t, got.stdout); data.ProxyDir != want {
		t.Errorf("proxy dir = %s, want %s", data.ProxyDir, want)
	} else if v, ok := data.Env["GOPROXY"]; ok {
		t.Errorf("GOPROXY = %q, want it absent", v)
	}
	if got := executeRelease(t, r.Path(), nil, d, "--dry-run"); strings.Contains(got.stdout, "GOPROXY") {
		t.Errorf("human output names GOPROXY: %s", got.stdout)
	}
	if entries, err := os.ReadDir(d.tempDir()); err != nil || len(entries) != 0 {
		t.Errorf("temporary directory holds %v, %v", entries, err)
	}
}

func TestReleaseCommandUsesTheOperatingSystem(t *testing.T) {
	r := releaseRepo(t, false)
	got := execute(t, &spec.Env{WorkDir: r.Path()}, "--release")
	if got.code != 0 || got.stdout != "export GOWORK='off'\n" {
		t.Errorf("got %+v", got)
	}
}

func TestReleaseRejectsFlagCombinations(t *testing.T) {
	r := releaseRepo(t, false)
	if got := execute(t, &spec.Env{WorkDir: r.Path()}, "--release", "--check"); got.code == 0 {
		t.Errorf("--release --check: %+v", got)
	}
}

func TestInitRejectsAProxyDirFlag(t *testing.T) {
	r := releaseRepo(t, true)
	for _, args := range [][]string{{"--release", "--proxy-dir", "x"}, {"--proxy-dir", "x"}} {
		got := execute(t, &spec.Env{WorkDir: r.Path()}, args...)
		if got.code == 0 || !strings.Contains(got.stdout+got.stderr, "proxy-dir") {
			t.Errorf("%v: %+v", args, got)
		}
	}
}

// failingRunner runs git through run, failing every command for which fail
// reports true and answering "show -s" with out when it is not empty.
func failingRunner(run git.Runner, fail func(args []string) bool, out string) git.Runner {
	return func(dir string, args ...string) ([]byte, error) {
		if fail(args) {
			return nil, errors.New("injected failure")
		}
		if out != "" && len(args) > 1 && args[0] == "show" && args[1] == "-s" {
			return []byte(out), nil
		}
		return run(dir, args...)
	}
}

func argIs(i int, want string) func([]string) bool {
	return func(args []string) bool { return len(args) > i && args[i] == want }
}

func TestReleaseFailures(t *testing.T) {
	never := func([]string) bool { return false }
	tests := []struct {
		name  string
		setup func(*gittest.Repo)
		deps  func(releaseDeps) releaseDeps
		vars  map[string]string
		code  string
	}{
		{name: "no configuration", setup: func(r *gittest.Repo) { _ = os.Remove(filepath.Join(r.Path(), config.FileName)) }, code: output.CodeInternal},
		{name: "unloadable workspace", setup: func(r *gittest.Repo) { _ = os.Remove(filepath.Join(r.Path(), "libs/b/go.mod")) }, code: output.CodeInternal},
		{name: "unreadable go.work", setup: func(r *gittest.Repo) { _ = os.Mkdir(filepath.Join(r.Path(), WorkFileName), 0o755) }, code: output.CodeInternal},
		{name: "unparsable plan", setup: func(r *gittest.Repo) { r.Write(planfile.FileName, "version: [\n") }, code: output.CodeInternal},
		{name: "invalid plan", setup: func(r *gittest.Repo) {
			r.Write(planfile.FileName, strings.Replace(releasePlan, "example.com/a", "example.com/other", 1))
		}, code: CodeInvalidPlan},
		{name: "unresolvable HEAD", deps: func(d releaseDeps) releaseDeps {
			d.run = failingRunner(d.run, argIs(0, "rev-parse"), "")
			return d
		}, code: output.CodeInternal},
		{name: "unreadable commit time", deps: func(d releaseDeps) releaseDeps {
			d.run = failingRunner(d.run, argIs(0, "show"), "")
			return d
		}, code: output.CodeInternal},
		{name: "unparsable commit time", deps: func(d releaseDeps) releaseDeps {
			d.run = failingRunner(d.run, never, "yesterday")
			return d
		}, code: output.CodeInternal},
		{name: "unreadable go.mod blob", deps: func(d releaseDeps) releaseDeps {
			d.run = failingRunner(d.run, argIs(0, "cat-file"), "")
			return d
		}, code: output.CodeInternal},
		{name: "failing archive", deps: func(d releaseDeps) releaseDeps {
			d.run = failingRunner(d.run, argIs(4, "archive"), "")
			return d
		}, code: output.CodeInternal},
		{name: "runner temporary directory with a comma", vars: map[string]string{githubactions.TempDirVar: "a,b"}, code: CodeUsage},
		{name: "uncreatable proxy directory", deps: func(d releaseDeps) releaseDeps {
			d.mkdirTemp = func(string, string) (string, error) { return "", errors.New("disk full") }
			return d
		}, code: output.CodeInternal},
		{name: "GOPROXY with a line break", vars: map[string]string{"GOPROXY": "a\nb", githubactions.EnvFileVar: "env"}, code: output.CodeInternal},
		{name: "unwritable GITHUB_ENV", vars: map[string]string{githubactions.EnvFileVar: "/dev/null/env"}, code: output.CodeInternal},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := releaseRepo(t, true)
			if tt.setup != nil {
				tt.setup(r)
			}
			d := testDeps(t, r.Runner())
			if tt.deps != nil {
				d = tt.deps(d)
			}
			got := executeRelease(t, r.Path(), tt.vars, d, "--json")
			if got.code == 0 {
				t.Fatalf("exit 0: %s", got.stdout)
			}
			if code := errorCode(t, got.stdout); code != tt.code {
				t.Errorf("code = %q, want %q: %s", code, tt.code, got.stdout)
			}
		})
	}
}

func TestReleaseHumanReportsWriteFailures(t *testing.T) {
	r := ReleaseResult{Mode: ModeRelease, GoWorkIgnored: true, vars: []envVar{{"GOWORK", "off"}}}
	if err := r.human(failWriter{}, &bytes.Buffer{}); err == nil {
		t.Error("failing stdout: no error")
	}
	if err := r.human(&bytes.Buffer{}, failWriter{}); err == nil {
		t.Error("failing stderr: no error")
	}
}

func TestReleaseReportsUnescapableModulePath(t *testing.T) {
	r := gittest.NewRepo(t)
	r.Write(config.FileName, "version: 1\nmodules:\n  - path: libs/a\n    language: go\n")
	r.Write("libs/a/go.mod", "module example.com/a\u00e9\n\ngo 1.22\n")
	r.Write(planfile.FileName, strings.Replace(releasePlan, "module: example.com/a", "module: example.com/a\u00e9", 1))
	r.Commit("feat: release", ".")
	got := executeRelease(t, r.Path(), nil, testDeps(t, r.Runner()), "--json")
	if got.code == 0 || !strings.Contains(got.stdout, "proxy files of") {
		t.Errorf("got %+v", got)
	}
}

func TestShellQuoteEscapesSingleQuotes(t *testing.T) {
	if got, want := shellQuote("it's"), `'it'\''s'`; got != want {
		t.Errorf("shellQuote = %s, want %s", got, want)
	}
}

func TestReleaseResolvesEveryLanguageOfTheWorkspace(t *testing.T) {
	languagetest.Use(t, languagetest.Stub{})
	r := gittest.NewRepo(t)
	r.Write(config.FileName, "version: 1\nmodules:\n  - path: libs/a\n    language: go\n  - path: stubs/s\n    language: stub\n")
	r.Write("libs/a/go.mod", releaseModA)
	r.Write("libs/a/a.go", releaseSrcA)
	r.Write(planfile.FileName, releasePlan+`  - path: stubs/s
    module: stubs/s
    previous: v1.0.0
    version: v1.1.0
    level: 0
    tree: "2222222222222222222222222222222222222222"
    reason: changed
`)
	r.Commit("feat: release", ".")
	got := executeRelease(t, r.Path(), nil, testDeps(t, r.Runner()), "--json")
	if got.code != 0 {
		t.Fatalf("exit %d: %s%s", got.code, got.stdout, got.stderr)
	}
	data := releaseData(t, got.stdout)
	if len(data.Proxy) != 1 || data.Proxy[0].Module != "example.com/a" {
		t.Errorf("proxy = %+v, want the Go module alone", data.Proxy)
	}
	if data.Env["GOWORK"] != "off" {
		t.Errorf("env = %v", data.Env)
	}
}

func TestReleaseFailsForALanguageWithoutStages(t *testing.T) {
	languagetest.Use(t, languagetest.Stub{})
	language.UnregisterStages(languagetest.StubName)
	r := gittest.NewRepo(t)
	r.Write(config.FileName, "version: 1\nmodules:\n  - path: stubs/s\n    language: stub\n")
	r.Commit("feat: release", ".")
	got := executeRelease(t, r.Path(), nil, testDeps(t, r.Runner()))
	if got.code == 0 || !strings.Contains(got.stderr, `no stages registered for language "stub"`) {
		t.Errorf("got %+v", got)
	}
}

func TestReleaseFailsWhenAStageCannotResolve(t *testing.T) {
	r := releaseRepo(t, true)
	run := func(dir string, args ...string) ([]byte, error) {
		if slices.Contains(args, "--format=%ct") {
			return nil, errors.New("boom")
		}
		return r.Runner()(dir, args...)
	}
	got := executeRelease(t, r.Path(), nil, testDeps(t, run))
	if got.code == 0 || !strings.Contains(got.stderr, "commit time of") {
		t.Errorf("got %+v", got)
	}
}
