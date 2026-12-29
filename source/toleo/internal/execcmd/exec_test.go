package execcmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	cli "go.vipengele.org/cli/core"
	"go.vipengele.org/cli/spec"

	"github.com/pedromvgomes/toleo/internal/git"
	"github.com/pedromvgomes/toleo/internal/git/gittest"
	"github.com/pedromvgomes/toleo/internal/planfile"
)

// toleoYAML lists five modules in three levels: libs/a and libs/d at level
// 0, libs/b and libs/e at level 1 on libs/a, and libs/c at level 2 on libs/b,
// whose release it follows.
const toleoYAML = `version: 1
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
    bump_on: [libs/b]
  - path: libs/d
    language: go
    tag_prefix: libs/d/
  - path: libs/e
    language: go
    tag_prefix: libs/e/
`

var files = map[string]string{
	".toleo.yaml":   toleoYAML,
	"libs/a/go.mod": "module example.com/a\n\ngo 1.22\n",
	"libs/b/go.mod": "module example.com/b\n\ngo 1.22\n\nrequire example.com/a v0.1.0\n",
	"libs/c/go.mod": "module example.com/c\n\ngo 1.22\n\nrequire example.com/b v0.1.0\n",
	"libs/d/go.mod": "module example.com/d\n\ngo 1.22\n",
	"libs/e/go.mod": "module example.com/e\n\ngo 1.22\n\nrequire example.com/a v0.1.0\n",
}

// levelOf is the dependency level of every fixture module.
var levelOf = map[string]int{"libs/a": 0, "libs/d": 0, "libs/b": 1, "libs/e": 1, "libs/c": 2}

// writeTree writes files under a new temporary directory and returns it.
func writeTree(t *testing.T, files map[string]string) string {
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

// with returns files with extra added, an empty content removing a file.
func with(extra map[string]string) map[string]string {
	out := map[string]string{}
	for k, v := range files {
		out[k] = v
	}
	for k, v := range extra {
		if v == "" {
			delete(out, k)
		} else {
			out[k] = v
		}
	}
	return out
}

type result struct {
	code           int
	stdout, stderr string
}

func execute(t *testing.T, dir string, d Deps, args ...string) result {
	t.Helper()
	return executeTo(t, dir, d, nil, args...)
}

// executeTo is [execute] with stdout written to out, a buffer when out is nil.
func executeTo(t *testing.T, dir string, d Deps, out io.Writer, args ...string) result {
	t.Helper()
	var stdout, stderr bytes.Buffer
	if out == nil {
		out = &stdout
	}
	env := &spec.Env{
		WorkDir:  dir,
		Stdout:   out,
		Stderr:   &stderr,
		Terminal: func(spec.Stream) bool { return false },
	}
	app := cli.New(spec.Identity{Name: "toleo", Owner: "toleo", Repo: "toleo", EnvPrefix: "TOLEO", DirName: "toleo"})
	app.Add(Command(d))
	code := app.ExecuteArgs(env, append([]string{Name}, args...))
	return result{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

// recorder is a [Runner] that records the module directory of every command,
// relative to root, and exits with the code fail names for it.
type recorder struct {
	root string
	fail map[string]int
	mu   sync.Mutex
	dirs []string
	argv [][]string
}

func (r *recorder) run(_ context.Context, c Cmd) (int, error) {
	rel, err := filepath.Rel(r.root, c.Dir)
	if err != nil {
		return -1, err
	}
	rel = filepath.ToSlash(rel)
	r.mu.Lock()
	r.dirs = append(r.dirs, rel)
	r.argv = append(r.argv, c.Argv)
	r.mu.Unlock()
	return r.fail[rel], nil
}

// envelope is the JSON envelope of "exec".
type envelope struct {
	Command string `json:"command"`
	Data    Result `json:"data"`
	Error   struct {
		Code string `json:"code"`
	} `json:"error"`
}

func decode(t *testing.T, s string) envelope {
	t.Helper()
	var env envelope
	if err := json.Unmarshal([]byte(s), &env); err != nil {
		t.Fatalf("stdout %q is not JSON: %v", s, err)
	}
	return env
}

func TestRunsEveryModuleLevelByLevelThenByDirectory(t *testing.T) {
	dir := writeTree(t, files)
	rec := &recorder{root: dir}
	r := execute(t, dir, Deps{Runner: rec.run}, "--json", "--", "go", "test", "./...")
	if r.code != 0 {
		t.Fatalf("exit %d, stderr %q", r.code, r.stderr)
	}
	want := []string{"libs/a", "libs/d", "libs/b", "libs/e", "libs/c"}
	if !slices.Equal(rec.dirs, want) {
		t.Errorf("ran in %v, want %v", rec.dirs, want)
	}
	if !reflect.DeepEqual(rec.argv[0], []string{"go", "test", "./..."}) {
		t.Errorf("argv = %q, want the arguments after --", rec.argv[0])
	}
	env := decode(t, r.stdout)
	if env.Command != Name || !env.Data.OK || len(env.Data.Results) != len(want) {
		t.Fatalf("envelope = %+v, want every module ok", env)
	}
	for i, m := range env.Data.Results {
		if m.Path != want[i] || m.Level != levelOf[m.Path] || m.ExitCode != 0 {
			t.Errorf("results[%d] = %+v, want %s at level %d exiting 0", i, m, want[i], levelOf[want[i]])
		}
	}
}

func TestJSONEnvelopeNamesEveryResultField(t *testing.T) {
	dir := writeTree(t, files)
	rec := &recorder{root: dir}
	r := execute(t, dir, Deps{Runner: rec.run}, "--json", "--module", "libs/a", "--", "true")
	var raw struct {
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal([]byte(r.stdout), &raw); err != nil {
		t.Fatal(err)
	}
	results := raw.Data["results"].([]any)
	got := results[0].(map[string]any)
	for _, key := range []string{"path", "level", "exit_code", "duration_ms"} {
		if _, ok := got[key]; !ok {
			t.Errorf("result lacks %q: %v", key, got)
		}
	}
	if _, ok := raw.Data["ok"]; !ok || len(raw.Data) != 2 {
		t.Errorf("data = %v, want exactly results and ok", raw.Data)
	}
}

func TestFailureInALevelPreventsTheLaterLevels(t *testing.T) {
	dir := writeTree(t, files)
	rec := &recorder{root: dir, fail: map[string]int{"libs/b": 3}}
	r := execute(t, dir, Deps{Runner: rec.run}, "--", "make")
	if r.code == 0 {
		t.Fatalf("exit 0, want non-zero; stdout %q", r.stdout)
	}
	if want := []string{"libs/a", "libs/d", "libs/b"}; !slices.Equal(rec.dirs, want) {
		t.Errorf("ran in %v, want %v", rec.dirs, want)
	}
	for _, want := range []string{"libs/b: level 1, exit 3", "skipped 2 module(s) after the failure"} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("stdout lacks %q:\n%s", want, r.stdout)
		}
	}
	if !strings.Contains(r.stderr, "exec failed in libs/b") {
		t.Errorf("stderr = %q, want it to name libs/b", r.stderr)
	}
}

func TestFailureUnderJSONReportsNotOK(t *testing.T) {
	dir := writeTree(t, files)
	rec := &recorder{root: dir, fail: map[string]int{"libs/d": 1}}
	r := execute(t, dir, Deps{Runner: rec.run}, "--json", "--", "make")
	if r.code == 0 {
		t.Fatal("exit 0, want non-zero")
	}
	env := decode(t, r.stdout)
	if env.Data.OK || len(env.Data.Results) != 2 || env.Data.Results[1].ExitCode != 1 {
		t.Errorf("data = %+v, want libs/a ok and libs/d failing", env.Data)
	}
}

func TestPlannedRunsOnlyThePlannedModulesInLevelOrder(t *testing.T) {
	plan := "version: 1\nreleases:\n" +
		"  - {path: libs/c, module: example.com/c, version: v0.2.0, level: 2, tree: x, reason: cascade}\n" +
		"  - {path: libs/a, module: example.com/a, version: v0.2.0, level: 0, tree: x, reason: changed}\n"
	dir := writeTree(t, with(map[string]string{planfile.FileName: plan}))
	rec := &recorder{root: dir}
	r := execute(t, dir, Deps{Runner: rec.run}, "--planned", "--", "true")
	if r.code != 0 {
		t.Fatalf("exit %d, stderr %q", r.code, r.stderr)
	}
	if want := []string{"libs/a", "libs/c"}; !slices.Equal(rec.dirs, want) {
		t.Errorf("ran in %v, want %v", rec.dirs, want)
	}
}

func TestPlannedRejectsAMissingOrForeignPlan(t *testing.T) {
	foreign := "version: 1\nreleases:\n  - {path: libs/x, module: example.com/x, version: v0.1.0, level: 0, tree: x, reason: changed}\n"
	for name, tree := range map[string]map[string]string{
		"missing": files,
		"foreign": with(map[string]string{planfile.FileName: foreign}),
	} {
		t.Run(name, func(t *testing.T) {
			dir := writeTree(t, tree)
			rec := &recorder{root: dir}
			r := execute(t, dir, Deps{Runner: rec.run}, "--json", "--planned", "--", "true")
			if env := decode(t, r.stdout); r.code == 0 || env.Error.Code != CodePlan {
				t.Errorf("exit %d, envelope %+v; want the %q error", r.code, env, CodePlan)
			}
			if len(rec.dirs) != 0 {
				t.Errorf("ran in %v, want nothing", rec.dirs)
			}
		})
	}
}

// changedRepo returns a fake history in which every module is released at
// v0.1.0 and libs/b then changes.
func changedRepo() *gittest.Fake {
	g := gittest.NewFake()
	var all []string
	for name := range files {
		all = append(all, name)
	}
	g.AddCommit("chore: start", "", all...)
	for p := range levelOf {
		g.AddTag(p+"/v0.1.0", "HEAD")
	}
	g.AddCommit("fix: repair b", "", "libs/b/b.go")
	return g
}

func TestChangedRunsTheChangedAndCascadingModules(t *testing.T) {
	dir := writeTree(t, files)
	rec := &recorder{root: dir}
	g := changedRepo()
	r := execute(t, dir, Deps{Runner: rec.run, Git: func(string) git.Git { return g }}, "--changed", "--", "true")
	if r.code != 0 {
		t.Fatalf("exit %d, stderr %q", r.code, r.stderr)
	}
	if want := []string{"libs/b", "libs/c"}; !slices.Equal(rec.dirs, want) {
		t.Errorf("ran in %v, want %v", rec.dirs, want)
	}
}

func TestChangedDoesNotCascadeFromABetaWithNoCommitsSince(t *testing.T) {
	dir := writeTree(t, with(map[string]string{
		".toleo.yaml": strings.Replace(toleoYAML, "tag_prefix: libs/b/\n", "tag_prefix: libs/b/\n    bump_on: [libs/a]\n", 1),
	}))
	rec := &recorder{root: dir}
	g := changedRepo()
	g.AddTag("libs/b/v0.1.1", "HEAD")
	g.AddCommit("feat: extend a", "", "libs/a/a.go")
	g.AddTag("libs/a/v0.2.0-beta.1", "HEAD")
	r := execute(t, dir, Deps{Runner: rec.run, Git: func(string) git.Git { return g }}, "--changed", "--", "true")
	if r.code != 0 {
		t.Fatalf("exit %d, stderr %q", r.code, r.stderr)
	}
	if len(rec.dirs) != 0 {
		t.Errorf("ran in %v, want no module", rec.dirs)
	}
}

func TestChangedReportsAHistoryGitCannotGive(t *testing.T) {
	for _, method := range []string{"ResolveRev", "Tags"} {
		t.Run(method, func(t *testing.T) {
			dir := writeTree(t, files)
			g := changedRepo()
			g.FailNext(method, errors.New("git broke"))
			r := execute(t, dir, Deps{Runner: (&recorder{root: dir}).run, Git: func(string) git.Git { return g }}, "--json", "--changed", "--", "true")
			if env := decode(t, r.stdout); r.code == 0 || env.Error.Code != CodeGit {
				t.Errorf("exit %d, envelope %+v; want the %q error", r.code, env, CodeGit)
			}
		})
	}
}

func TestModuleRunsOnlyTheNamedModulesInLevelOrder(t *testing.T) {
	dir := writeTree(t, files)
	rec := &recorder{root: dir}
	r := execute(t, dir, Deps{Runner: rec.run}, "--module", "libs/c, libs/d,", "--", "true")
	if r.code != 0 {
		t.Fatalf("exit %d, stderr %q", r.code, r.stderr)
	}
	if want := []string{"libs/d", "libs/c"}; !slices.Equal(rec.dirs, want) {
		t.Errorf("ran in %v, want %v", rec.dirs, want)
	}
}

func TestCommandLineAndWorkspaceErrors(t *testing.T) {
	cycle := with(map[string]string{
		"libs/a/go.mod": "module example.com/a\n\ngo 1.22\n\nrequire example.com/c v0.1.0\n",
	})
	tests := []struct {
		name string
		tree map[string]string
		args []string
		code string
	}{
		{"no command", files, []string{"--json"}, CodeUsage},
		{"two selections", files, []string{"--json", "--planned", "--changed", "--", "true"}, CodeUsage},
		{"negative jobs", files, []string{"--json", "--jobs", "-1", "--", "true"}, CodeUsage},
		{"unknown module", files, []string{"--json", "--module", "libs/x", "--", "true"}, CodeModule},
		{"no configuration", map[string]string{"go.mod": "module example.com/r\n"}, []string{"--json", "--", "true"}, CodeConfig},
		{"missing go.mod", with(map[string]string{"libs/e/go.mod": ""}), []string{"--json", "--", "true"}, CodeWorkspace},
		{"dependency cycle", cycle, []string{"--json", "--", "true"}, CodeWorkspace},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := writeTree(t, tt.tree)
			rec := &recorder{root: dir}
			r := execute(t, dir, Deps{Runner: rec.run}, tt.args...)
			if env := decode(t, r.stdout); r.code == 0 || env.Error.Code != tt.code {
				t.Errorf("exit %d, envelope %+v; want the %q error", r.code, env, tt.code)
			}
			if len(rec.dirs) != 0 {
				t.Errorf("ran in %v, want nothing", rec.dirs)
			}
		})
	}
}

// barrier is a [Runner] that holds every command of a level until all of the
// level's selected modules have started, so it completes only when they run
// concurrently. It fails the test when a module starts while a module of
// another level is still running.
type barrier struct {
	t       *testing.T
	root    string
	size    map[int]int
	fail    map[string]int
	mu      sync.Mutex
	arrived map[int]int
	release map[int]chan struct{}
	running map[int]int
	peak    map[int]int
}

func newBarrier(t *testing.T, root string, size map[int]int) *barrier {
	b := &barrier{t: t, root: root, size: size, arrived: map[int]int{}, release: map[int]chan struct{}{}, running: map[int]int{}, peak: map[int]int{}}
	for n := range size {
		b.release[n] = make(chan struct{})
	}
	return b
}

func (b *barrier) run(_ context.Context, c Cmd) (int, error) {
	rel, _ := filepath.Rel(b.root, c.Dir)
	rel = filepath.ToSlash(rel)
	n := levelOf[rel]
	b.mu.Lock()
	for other, count := range b.running {
		if other != n && count > 0 {
			b.t.Errorf("%s at level %d started while level %d runs", rel, n, other)
		}
	}
	b.running[n]++
	b.peak[n] = max(b.peak[n], b.running[n])
	b.arrived[n]++
	if b.arrived[n] == b.size[n] {
		close(b.release[n])
	}
	b.mu.Unlock()
	select {
	case <-b.release[n]:
	case <-time.After(10 * time.Second):
		b.t.Errorf("level %d: %s waited for modules that never started", n, rel)
	}
	b.mu.Lock()
	b.running[n]--
	b.mu.Unlock()
	return b.fail[rel], nil
}

func TestParallelRunsALevelConcurrentlyAndNeverOverlapsLevels(t *testing.T) {
	dir := writeTree(t, files)
	b := newBarrier(t, dir, map[int]int{0: 2, 1: 2, 2: 1})
	r := execute(t, dir, Deps{Runner: b.run}, "--json", "--parallel", "--jobs", "2", "--", "true")
	if r.code != 0 {
		t.Fatalf("exit %d, stderr %q", r.code, r.stderr)
	}
	if want := map[int]int{0: 2, 1: 2, 2: 1}; !reflect.DeepEqual(b.peak, want) {
		t.Errorf("peak concurrency per level = %v, want %v", b.peak, want)
	}
	var got []string
	for _, m := range decode(t, r.stdout).Data.Results {
		got = append(got, m.Path)
	}
	if want := []string{"libs/a", "libs/d", "libs/b", "libs/e", "libs/c"}; !slices.Equal(got, want) {
		t.Errorf("results in %v, want level then directory order %v", got, want)
	}
}

func TestParallelFinishesTheFailingLevelAndStops(t *testing.T) {
	dir := writeTree(t, files)
	b := newBarrier(t, dir, map[int]int{0: 2, 1: 2, 2: 1})
	b.fail = map[string]int{"libs/b": 1}
	r := execute(t, dir, Deps{Runner: b.run}, "--json", "--parallel", "--jobs", "2", "--", "true")
	if r.code == 0 {
		t.Fatal("exit 0, want non-zero")
	}
	var got []string
	for _, m := range decode(t, r.stdout).Data.Results {
		got = append(got, m.Path)
	}
	if want := []string{"libs/a", "libs/d", "libs/b", "libs/e"}; !slices.Equal(got, want) {
		t.Errorf("results in %v, want %v", got, want)
	}
	if b.arrived[2] != 0 {
		t.Error("level 2 ran after a failure in level 1")
	}
}

func TestParallelJobsBoundsTheModulesRunningAtOnce(t *testing.T) {
	dir := writeTree(t, files)
	var mu sync.Mutex
	running, peak := 0, 0
	runner := func(context.Context, Cmd) (int, error) {
		mu.Lock()
		running++
		peak = max(peak, running)
		mu.Unlock()
		time.Sleep(5 * time.Millisecond)
		mu.Lock()
		running--
		mu.Unlock()
		return 0, nil
	}
	if r := execute(t, dir, Deps{Runner: runner}, "--parallel", "--jobs", "1", "--", "true"); r.code != 0 {
		t.Fatalf("exit %d, stderr %q", r.code, r.stderr)
	}
	if peak != 1 {
		t.Errorf("peak concurrency = %d, want 1", peak)
	}
}

func TestOutputLinesArePrefixedWithTheModulePath(t *testing.T) {
	dir := writeTree(t, files)
	runner := func(_ context.Context, c Cmd) (int, error) {
		rel, _ := filepath.Rel(dir, c.Dir)
		_, _ = io.WriteString(c.Stdout, "hello\nwor")
		_, _ = io.WriteString(c.Stdout, "ld\nlast")
		_, _ = fmt.Fprintf(c.Stderr, "oops in %s\n", filepath.ToSlash(rel))
		return 0, nil
	}
	r := execute(t, dir, Deps{Runner: runner}, "--module", "libs/a,libs/b", "--", "true")
	if r.code != 0 {
		t.Fatalf("exit %d, stderr %q", r.code, r.stderr)
	}
	wantOut := "[libs/a] hello\n[libs/a] world\n[libs/a] last\n[libs/b] hello\n[libs/b] world\n[libs/b] last\n"
	if !strings.HasPrefix(r.stdout, wantOut) {
		t.Errorf("stdout = %q, want it to start with %q", r.stdout, wantOut)
	}
	if want := "[libs/a] oops in libs/a\n[libs/b] oops in libs/b\n"; r.stderr != want {
		t.Errorf("stderr = %q, want %q", r.stderr, want)
	}
}

func TestJSONSendsTheCommandsOutputToStderr(t *testing.T) {
	dir := writeTree(t, files)
	runner := func(_ context.Context, c Cmd) (int, error) {
		_, _ = io.WriteString(c.Stdout, "out\n")
		return 0, nil
	}
	r := execute(t, dir, Deps{Runner: runner}, "--json", "--module", "libs/a", "--", "true")
	if r.stderr != "[libs/a] out\n" {
		t.Errorf("stderr = %q, want the prefixed output", r.stderr)
	}
	decode(t, r.stdout)
}

func TestARunnerErrorFailsTheModuleAndIsReported(t *testing.T) {
	dir := writeTree(t, files)
	runner := func(context.Context, Cmd) (int, error) { return 0, errors.New("cannot start") }
	r := execute(t, dir, Deps{Runner: runner}, "--json", "--module", "libs/a", "--", "nope")
	if r.code == 0 {
		t.Fatal("exit 0, want non-zero")
	}
	if env := decode(t, r.stdout); env.Data.OK || env.Data.Results[0].ExitCode != -1 {
		t.Errorf("data = %+v, want libs/a failing with exit code -1", env.Data)
	}
	if !strings.Contains(r.stderr, "[libs/a] cannot start\n") {
		t.Errorf("stderr = %q, want the prefixed runner error", r.stderr)
	}
}

func TestDryRunPrintsTheOrderAndRunsNothing(t *testing.T) {
	dir := writeTree(t, files)
	runner := func(context.Context, Cmd) (int, error) {
		t.Error("dry run ran a command")
		return 0, nil
	}
	for _, parallel := range []bool{false, true} {
		args := []string{"--dry-run", "--", "go", "test", "-run", "Test A", ""}
		if parallel {
			args = append([]string{"--parallel"}, args...)
		}
		r := execute(t, dir, Deps{Runner: runner}, args...)
		if r.code != 0 {
			t.Fatalf("exit %d, stderr %q", r.code, r.stderr)
		}
		cmd := `go test -run "Test A" ""`
		want := "would run " + cmd + " in libs/a (level 0)\n" +
			"would run " + cmd + " in libs/d (level 0)\n" +
			"would run " + cmd + " in libs/b (level 1)\n" +
			"would run " + cmd + " in libs/e (level 1)\n" +
			"would run " + cmd + " in libs/c (level 2)\n"
		if r.stdout != want {
			t.Errorf("parallel %t: stdout = %q, want %q", parallel, r.stdout, want)
		}
	}
}

func TestDryRunWithJSONReportsNoResults(t *testing.T) {
	dir := writeTree(t, files)
	r := execute(t, dir, Deps{Runner: (&recorder{root: dir}).run}, "--json", "--dry-run", "--", "true")
	env := decode(t, r.stdout)
	if r.code != 0 || !env.Data.OK || env.Data.Results == nil || len(env.Data.Results) != 0 {
		t.Errorf("exit %d, data %+v; want ok and no results", r.code, env.Data)
	}
	if !strings.Contains(r.stderr, "would run true in libs/a (level 0)") {
		t.Errorf("stderr = %q, want the planned runs", r.stderr)
	}
}

type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, errors.New("disk full") }

func TestDryRunReportsAWriteFailure(t *testing.T) {
	dir := writeTree(t, files)
	r := executeTo(t, dir, Deps{Runner: (&recorder{root: dir}).run}, failWriter{}, "--dry-run", "--", "true")
	if r.code == 0 || !strings.Contains(r.stderr, "disk full") {
		t.Errorf("exit %d, stderr %q; want the write failure", r.code, r.stderr)
	}
}

func TestHumanSummaryWriteFailureFailsTheRun(t *testing.T) {
	dir := writeTree(t, files)
	r := executeTo(t, dir, Deps{Runner: (&recorder{root: dir}).run}, failWriter{}, "--module", "libs/a", "--", "true")
	if r.code == 0 || !strings.Contains(r.stderr, "disk full") {
		t.Errorf("exit %d, stderr %q; want the write failure", r.code, r.stderr)
	}
}

func TestLinesOfConcurrentWritersNeverInterleave(t *testing.T) {
	var mu sync.Mutex
	var out bytes.Buffer
	var wg sync.WaitGroup
	for _, p := range []string{"[x] ", "[y] "} {
		wg.Go(func() {
			l := &lineWriter{mu: &mu, w: &out, prefix: p}
			for range 100 {
				_, _ = l.Write([]byte("ab"))
				_, _ = l.Write([]byte("c\n"))
			}
			l.flush()
		})
	}
	wg.Wait()
	for _, line := range strings.Split(strings.TrimSuffix(out.String(), "\n"), "\n") {
		if line != "[x] abc" && line != "[y] abc" {
			t.Fatalf("interleaved line %q", line)
		}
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

func TestExecRunsARealShellInEachChangedModule(t *testing.T) {
	repo := gittest.NewRepo(t)
	repo.Write(".toleo.yaml", "version: 1\nmodules:\n  - path: one\n    language: go\n  - path: two\n    language: go\n")
	repo.Write("one/go.mod", "module example.com/one\n\ngo 1.22\n")
	repo.Write("two/go.mod", "module example.com/two\n\ngo 1.22\n\nrequire example.com/one v0.1.0\n")
	repo.Commit("feat: start", ".")
	dir := repo.Path()
	r := execute(t, dir, Deps{}, "--json", "--changed", "--", "sh", "-c", `echo "in $(basename "$PWD")"; [ "$(basename "$PWD")" = one ]`)
	if r.code == 0 {
		t.Fatal("exit 0, want the failure of two")
	}
	if want := "[one] in one\n[two] in two\n"; r.stderr[:len(want)] != want {
		t.Errorf("stderr = %q, want it to start with %q", r.stderr, want)
	}
	res := decode(t, r.stdout).Data.Results
	if len(res) != 2 || res[0].ExitCode != 0 || res[1].ExitCode != 1 {
		t.Errorf("results = %+v, want one exiting 0 and two exiting 1", res)
	}

	code, err := Exec(context.Background(), Cmd{Dir: dir, Argv: []string{filepath.Join(dir, "no-such-binary")}, Stdout: io.Discard, Stderr: io.Discard})
	if err == nil || code != -1 {
		t.Errorf("Exec of a missing binary = %d, %v; want -1 and an error", code, err)
	}
}

func TestEmptyLinesAndUnterminatedStderrAreWrittenPrefixed(t *testing.T) {
	dir := writeTree(t, files)
	runner := func(_ context.Context, c Cmd) (int, error) {
		_, _ = io.WriteString(c.Stdout, "\n\nx\n")
		_, _ = io.WriteString(c.Stderr, "\nwarn\nlast")
		return 0, nil
	}
	r := execute(t, dir, Deps{Runner: runner}, "--module", "libs/a", "--", "true")
	if want := "[libs/a] \n[libs/a] \n[libs/a] x\n"; !strings.HasPrefix(r.stdout, want) {
		t.Errorf("stdout = %q, want it to start with %q", r.stdout, want)
	}
	if want := "[libs/a] \n[libs/a] warn\n[libs/a] last\n"; r.stderr != want {
		t.Errorf("stderr = %q, want %q", r.stderr, want)
	}
}

func TestASelectionOfNoModulesRunsNothingAndReportsEmptyResults(t *testing.T) {
	g := gittest.NewFake()
	var all []string
	for name := range files {
		all = append(all, name)
	}
	g.AddCommit("chore: start", "", all...)
	for p := range levelOf {
		g.AddTag(p+"/v0.1.0", "HEAD")
	}
	tests := map[string]struct {
		tree map[string]string
		flag string
	}{
		"changed": {files, "--changed"},
		"planned": {with(map[string]string{planfile.FileName: "version: 1\nreleases: []\n"}), "--planned"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			dir := writeTree(t, tt.tree)
			rec := &recorder{root: dir}
			r := execute(t, dir, Deps{Runner: rec.run, Git: func(string) git.Git { return g }}, "--json", tt.flag, "--", "true")
			if r.code != 0 || len(rec.dirs) != 0 {
				t.Fatalf("exit %d, ran in %v, stderr %q; want exit 0 and nothing run", r.code, rec.dirs, r.stderr)
			}
			var raw struct {
				Data struct {
					Results json.RawMessage `json:"results"`
					OK      bool            `json:"ok"`
				} `json:"data"`
			}
			if err := json.Unmarshal([]byte(r.stdout), &raw); err != nil {
				t.Fatal(err)
			}
			if string(raw.Data.Results) != "[]" || !raw.Data.OK {
				t.Errorf("data = %+v, want \"results\": [] and ok true", raw.Data)
			}
		})
	}
}

func TestExecKillsTheProcessWhenItsContextIsCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)
	start := time.Now()
	code, err := Exec(ctx, Cmd{Dir: t.TempDir(), Argv: []string{"sleep", "30"}, Stdout: io.Discard, Stderr: io.Discard})
	if code != -1 || err != nil {
		t.Errorf("Exec of a cancelled command = %d, %v; want -1 and no error", code, err)
	}
	if time.Since(start) > 10*time.Second {
		t.Error("the cancelled command ran to completion")
	}
}

func TestExecReportsAProcessThatCannotStart(t *testing.T) {
	code, err := Exec(context.Background(), Cmd{Dir: filepath.Join(t.TempDir(), "missing"), Argv: []string{"sh", "-c", "true"}, Stdout: io.Discard, Stderr: io.Discard})
	if err == nil || code != -1 {
		t.Errorf("Exec in a missing directory = %d, %v; want -1 and an error", code, err)
	}
}

func TestExecReportsAnOutputWriterThatFails(t *testing.T) {
	code, err := Exec(context.Background(), Cmd{Dir: t.TempDir(), Argv: []string{"sh", "-c", "echo out"}, Stdout: failWriter{}, Stderr: io.Discard})
	if err == nil || code != -1 {
		t.Errorf("Exec with a failing stdout = %d, %v; want -1 and an error", code, err)
	}
}

func TestExecResolvesANameWithASeparatorRelativeToTheDirectory(t *testing.T) {
	dir := writeTree(t, map[string]string{"scripts/test.sh": "#!/bin/sh\necho ran in \"$(basename \"$PWD\")\"\n"})
	if err := os.Chmod(filepath.Join(dir, "scripts", "test.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	code, err := Exec(context.Background(), Cmd{Dir: dir, Argv: []string{"./scripts/test.sh"}, Stdout: &out, Stderr: io.Discard})
	if code != 0 || err != nil || out.String() != "ran in "+filepath.Base(dir)+"\n" {
		t.Errorf("Exec = %d, %v, output %q; want 0, no error and the script's output", code, err, out.String())
	}
}

func TestExecReportsABareNameNotOnPath(t *testing.T) {
	code, err := Exec(context.Background(), Cmd{Dir: t.TempDir(), Argv: []string{"toleo-no-such-binary"}, Stdout: io.Discard, Stderr: io.Discard})
	if err == nil || code != -1 {
		t.Errorf("Exec of a bare name not on PATH = %d, %v; want -1 and an error", code, err)
	}
}
