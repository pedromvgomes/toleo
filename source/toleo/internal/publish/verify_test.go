package publish

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/git"
	"github.com/pedromvgomes/toleo/internal/git/gittest"
	"github.com/pedromvgomes/toleo/internal/gosum"
	"github.com/pedromvgomes/toleo/internal/output"
	"github.com/pedromvgomes/toleo/internal/workspace"
)

// goSumB is libs/b's go.sum at the release commit: the lines of a v0.2.0
// with the hashes a, and lines of other versions and modules and a malformed
// line, which are never compared.
func goSumB(a [2]string) string {
	return "example.com/a v0.1.0 h1:old-zip=\n" +
		"example.com/a v0.1.0/go.mod h1:old-mod=\n" +
		"example.com/a v0.2.0 " + a[0] + "\n" +
		"example.com/a v0.2.0/go.mod " + a[1] + "\n" +
		"example.com/other v0.2.0 h1:other=\n" +
		"not a go.sum line at all\n"
}

// moduleSums returns the go.sum hashes of module at version, whose directory
// dir of the tree files holds, built from those files without git.
func moduleSums(t *testing.T, files map[string]string, dir, module, version string) [2]string {
	t.Helper()
	fsys := fstest.MapFS{}
	for p, data := range files {
		fsys[p] = &fstest.MapFile{Data: []byte(data)}
	}
	var zip bytes.Buffer
	if err := gosum.ModuleZip(fsys, dir, module, version, &zip); err != nil {
		t.Fatal(err)
	}
	zipPath := filepath.Join(t.TempDir(), "module.zip")
	if err := os.WriteFile(zipPath, zip.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	zipHash, modHash, err := gosum.Hashes(zipPath, []byte(files[path.Join(dir, "go.mod")]))
	if err != nil {
		t.Fatal(err)
	}
	return [2]string{zipHash, modHash}
}

// fakeGo is a GoRunner that records every run, and the time left before the
// deadline of its context, and answers it with respond.
type fakeGo struct {
	calls   []GoCmd
	left    []time.Duration
	respond func(c GoCmd) ([]byte, error)
}

// noDeadline is the time left recorded for a run whose context has no
// deadline.
const noDeadline = time.Duration(-1)

func (f *fakeGo) run(ctx context.Context, c GoCmd) ([]byte, error) {
	f.calls = append(f.calls, c)
	left := noDeadline
	if deadline, ok := ctx.Deadline(); ok {
		left = time.Until(deadline)
	}
	f.left = append(f.left, left)
	return f.respond(c)
}

// downloads returns the runs of `go mod download`.
func (f *fakeGo) downloads() []GoCmd {
	var out []GoCmd
	for _, c := range f.calls {
		if c.Args[0] == "mod" {
			out = append(out, c)
		}
	}
	return out
}

// served answers `go mod download -json` with the hashes of hashes, keyed by
// "<module>@<version>", and every other run with success.
func served(hashes map[string][2]string) func(GoCmd) ([]byte, error) {
	return func(c GoCmd) ([]byte, error) {
		if c.Args[0] != "mod" {
			return nil, nil
		}
		h := hashes[c.Args[3]]
		return json.Marshal(map[string]string{"Path": strings.Split(c.Args[3], "@")[0], "Sum": h[0], "GoModSum": h[1]})
	}
}

// fakeClock is a clock whose Sleep advances Now and records the wait.
type fakeClock struct {
	now   time.Time
	slept []time.Duration
}

func newClock() *fakeClock {
	return &fakeClock{now: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)}
}

func (c *fakeClock) Now() time.Time { return c.now }

func (c *fakeClock) Sleep(d time.Duration) {
	c.slept = append(c.slept, d)
	c.now = c.now.Add(d)
}

// released is a repository whose libs/a and libs/b are tagged v0.1.0 at its
// first commit and v0.2.0 at merged, the second, which a third commit
// touching only a README follows, so the release commit is not HEAD.
type released struct {
	repo   *gittest.Repo
	git    git.Git
	merged string
	// a and b are the hashes of libs/a and libs/b v0.2.0 at merged.
	a, b [2]string
}

// newReleased commits the release with the libs/b/go.sum goSum gives for a's
// hashes.
func newReleased(t *testing.T, goSum func(a [2]string) string) released {
	t.Helper()
	r := gittest.NewRepo(t)
	r.Write(".toleo.yaml", toleoYAML)
	r.Write("libs/a/go.mod", goModA)
	r.Write("libs/b/go.mod", "module example.com/b\n\ngo 1.22\n\nrequire example.com/a v0.1.0\n")
	r.Commit("chore: start", ".")
	r.Tag("libs/a/v0.1.0")
	r.Tag("libs/b/v0.1.0")
	files := map[string]string{"libs/a/go.mod": goModA, "libs/a/a.go": "package a\n", "libs/b/go.mod": goModB}
	a := moduleSums(t, files, "libs/a", "example.com/a", "v0.2.0")
	files["libs/b/go.sum"] = goSum(a)
	for p, data := range files {
		r.Write(p, data)
	}
	merged := r.Commit("chore: release", ".")
	r.Tag("libs/a/v0.2.0")
	r.Tag("libs/b/v0.2.0")
	r.Write("README.md", "# repo\n")
	r.Commit("docs: readme", "README.md")
	return released{repo: r, git: r.Git(), merged: merged, a: a, b: moduleSums(t, files, "libs/b", "example.com/b", "v0.2.0")}
}

// targets returns the targets of a and b v0.2.0, at the release commit.
func (r released) targets(t *testing.T) []Target {
	t.Helper()
	out, err := targetsOf(r.git, []string{"libs/a/v0.2.0", "libs/b/v0.2.0"})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// headTargets is targets with every commit moved to HEAD, the commit
// VerifyOptions.Build accepts.
func (r released) headTargets(t *testing.T) []Target {
	t.Helper()
	head, err := r.git.ResolveRev("HEAD")
	if err != nil {
		t.Fatal(err)
	}
	out := r.targets(t)
	for i := range out {
		out[i].Commit = head
	}
	return out
}

// deps returns VerifyDeps on r's git, run and clock, with temporary
// directories under the test's own.
func (r released) deps(t *testing.T, run *fakeGo, clock *fakeClock) VerifyDeps {
	return VerifyDeps{
		Git:     r.git,
		RunGit:  r.repo.Runner(),
		Run:     run.run,
		Now:     clock.Now,
		Sleep:   clock.Sleep,
		TempDir: func() (string, error) { return os.MkdirTemp(t.TempDir(), "verify-") },
	}
}

// served serves a and b with their hashes at the release commit.
func (r released) served() func(GoCmd) ([]byte, error) {
	return served(map[string][2]string{"example.com/a@v0.2.0": r.a, "example.com/b@v0.2.0": r.b})
}

// verify verifies targets of r, the repository o.Dir names when it names
// none.
func (r released) verify(t *testing.T, d VerifyDeps, targets []Target, o VerifyOptions) (Verification, error) {
	t.Helper()
	o.Dir = cmp.Or(o.Dir, r.repo.Path())
	return Verify(t.Context(), d, targets, o)
}

func hasEnv(c GoCmd, kv string) bool { return slices.Contains(c.Env, kv) }

func TestVerifyMatchesTheGoSumLinesOfTheDependents(t *testing.T) {
	r := newReleased(t, goSumB)
	run := &fakeGo{respond: func(c GoCmd) ([]byte, error) {
		if data, err := os.ReadFile(filepath.Join(c.Dir, "go.mod")); err != nil || !strings.HasPrefix(string(data), "module ") {
			t.Errorf("the download runs outside a temporary module: %q, %v", data, err)
		}
		return r.served()(c)
	}}
	v, err := r.verify(t, r.deps(t, run, newClock()), r.targets(t), VerifyOptions{})
	if err != nil {
		t.Fatal(err)
	}
	want := Verification{OK: true, Verified: []Verified{
		{Tag: "libs/a/v0.2.0", Language: "go", Sum: r.a[0], GoModSum: r.a[1], Matches: true},
		{Tag: "libs/b/v0.2.0", Language: "go", Sum: r.b[0], GoModSum: r.b[1], Matches: true},
	}}
	if !reflect.DeepEqual(v, want) || v.Err() != nil {
		t.Errorf("verification = %+v, want %+v", v, want)
	}
	calls := run.downloads()
	if len(calls) != 2 || len(run.calls) != 2 {
		t.Fatalf("go runs = %+v, want one download per release", run.calls)
	}
	for i, module := range []string{"example.com/a", "example.com/b"} {
		c := calls[i]
		if !reflect.DeepEqual(c.Args, []string{"mod", "download", "-json", module + "@v0.2.0"}) {
			t.Errorf("args = %q", c.Args)
		}
		for _, kv := range []string{"GOWORK=off", "GOPROXY=direct", "GONOSUMDB=" + module, "GOFLAGS=-mod=mod -modcacherw",
			"GOMODCACHE=" + filepath.Join(c.Dir, "cache")} {
			if !hasEnv(c, kv) {
				t.Errorf("env of %s = %q, want %s", module, c.Env, kv)
			}
		}
	}
	if _, err := os.Stat(calls[0].Dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the temporary module %s is left behind: %v", calls[0].Dir, err)
	}
}

func TestVerifySkipsModulesDistributedAsAssets(t *testing.T) {
	r := newReleased(t, goSumB)
	targets := r.targets(t)
	targets[0].Workspace.Module(targets[0].Path).Config.Distribution = config.DistributionAssets
	run := &fakeGo{respond: r.served()}
	v, err := r.verify(t, r.deps(t, run, newClock()), targets, VerifyOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(v.Verified) != 1 || v.Verified[0].Tag != "libs/b/v0.2.0" || !v.OK {
		t.Errorf("verified = %+v, want only libs/b/v0.2.0", v.Verified)
	}
	calls := run.downloads()
	if len(calls) != 1 || len(run.calls) != 1 || calls[0].Args[3] != "example.com/b@v0.2.0" {
		t.Errorf("go runs = %+v, want one download of example.com/b", run.calls)
	}
}

func TestVerifyOfOnlyAssetModulesRunsNothing(t *testing.T) {
	r := newReleased(t, goSumB)
	targets := r.targets(t)
	for _, tg := range targets {
		tg.Workspace.Module(tg.Path).Config.Distribution = config.DistributionAssets
	}
	run := &fakeGo{respond: r.served()}
	v, err := r.verify(t, r.deps(t, run, newClock()), targets, VerifyOptions{Build: true})
	if err != nil || !v.OK || len(v.Verified) != 0 || len(run.calls) != 0 {
		t.Errorf("verification = %+v, %v, go runs = %+v; want nothing verified and nothing run", v, err, run.calls)
	}
}

func TestVerifyReportsATamperedGoSumLineWithBothHashes(t *testing.T) {
	r := newReleased(t, func(a [2]string) string { return goSumB([2]string{a[0], "h1:tampered="}) })
	run := &fakeGo{respond: r.served()}
	v, err := r.verify(t, r.deps(t, run, newClock()), r.headTargets(t), VerifyOptions{Build: true})
	if err != nil {
		t.Fatal(err)
	}
	if v.OK || v.Verified[0].Matches || !v.Verified[1].Matches {
		t.Errorf("verification = %+v, want libs/a alone mismatched", v)
	}
	wantCode(t, v.Err(), CodeMismatch, "example.com/a v0.2.0/go.mod", "libs/b/go.sum", "h1:tampered=", r.a[1])
	var b strings.Builder
	if err := v.human(&b); err != nil {
		t.Fatal(err)
	}
	if lines := strings.Split(b.String(), "\n"); !strings.HasPrefix(lines[0], "mismatch libs/a/v0.2.0: ") ||
		lines[1] != "verified libs/b/v0.2.0: "+r.b[0]+" "+r.b[1] {
		t.Errorf("human output = %q", b.String())
	}
	if len(run.calls) != 2 {
		t.Errorf("go runs = %+v, want no build after a mismatch", run.calls)
	}
}

func TestVerifyFailsAtOnceOnAMismatchOfAModuleNothingDependsOn(t *testing.T) {
	r := newReleased(t, goSumB)
	run := &fakeGo{respond: served(map[string][2]string{
		"example.com/a@v0.2.0": r.a,
		"example.com/b@v0.2.0": {"h1:served-zip=", r.b[1]},
	})}
	clock := newClock()
	v, err := r.verify(t, r.deps(t, run, clock), r.targets(t), VerifyOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if v.OK || !v.Verified[0].Matches || v.Verified[1].Matches {
		t.Fatalf("verification = %+v, want libs/b alone mismatched", v)
	}
	wantCode(t, v.Err(), CodeMismatch, "example.com/b v0.2.0", r.merged, r.b[0], "h1:served-zip=")
	if len(clock.slept) != 0 || len(run.downloads()) != 2 {
		t.Errorf("waits = %v, downloads = %d, want no wait and one download each", clock.slept, len(run.downloads()))
	}
	var b strings.Builder
	if err := v.human(&b); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(b.String(), "mismatch libs/b/v0.2.0: ") {
		t.Errorf("human output = %q, want the tag of the mismatch", b.String())
	}
}

func TestVerifyArchivesNothingForModulesDistributedAsAssets(t *testing.T) {
	r := newReleased(t, goSumB)
	targets := r.targets(t)
	for _, tg := range targets {
		tg.Workspace.Module(tg.Path).Config.Distribution = config.DistributionAssets
	}
	var gitRuns [][]string
	d := r.deps(t, &fakeGo{respond: r.served()}, newClock())
	d.RunGit = func(dir string, args ...string) ([]byte, error) {
		gitRuns = append(gitRuns, args)
		return r.repo.Runner()(dir, args...)
	}
	if _, err := r.verify(t, d, targets, VerifyOptions{}); err != nil {
		t.Fatal(err)
	}
	if len(gitRuns) != 0 {
		t.Errorf("git runs = %q, want none", gitRuns)
	}
}

func TestVerifyRetriesWithExponentialBackoffUntilTheVersionResolves(t *testing.T) {
	r := newReleased(t, goSumB)
	failures := 3
	run := &fakeGo{respond: func(c GoCmd) ([]byte, error) {
		if failures > 0 {
			failures--
			return []byte(`{"Error": "unknown revision libs/a/v0.2.0"}`), errors.New("exit status 1")
		}
		return r.served()(c)
	}}
	clock := newClock()
	v, err := r.verify(t, r.deps(t, run, clock), r.targets(t), VerifyOptions{})
	if err != nil || !v.OK {
		t.Fatalf("verification = %+v, %v", v, err)
	}
	if want := []time.Duration{2 * time.Second, 4 * time.Second, 8 * time.Second}; !reflect.DeepEqual(clock.slept, want) {
		t.Errorf("waits = %v, want %v", clock.slept, want)
	}
}

func TestVerifyFailsWhenTheVersionNeverResolves(t *testing.T) {
	tests := map[string]struct {
		stdout  string
		timeout time.Duration
		waits   []time.Duration
		reason  string
	}{
		"default timeout": {
			stdout: `{"Error": "unknown revision libs/a/v0.2.0"}`,
			waits: []time.Duration{2 * time.Second, 4 * time.Second, 8 * time.Second, 16 * time.Second, 32 * time.Second,
				64 * time.Second, 128 * time.Second, 46 * time.Second},
			reason: "within 5m0s: unknown revision libs/a/v0.2.0",
		},
		"output without an error": {
			stdout:  "",
			timeout: 5 * time.Second,
			waits:   []time.Duration{2 * time.Second, 3 * time.Second},
			reason:  "within 5s: exit status 1",
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			r := newReleased(t, goSumB)
			run := &fakeGo{respond: func(GoCmd) ([]byte, error) { return []byte(tt.stdout), errors.New("exit status 1") }}
			clock := newClock()
			_, err := r.verify(t, r.deps(t, run, clock), r.targets(t), VerifyOptions{Timeout: tt.timeout})
			wantCode(t, err, CodeUnresolved, "example.com/a@v0.2.0 (libs/a/v0.2.0)", tt.reason)
			if !reflect.DeepEqual(clock.slept, tt.waits) {
				t.Errorf("waits = %v, want %v", clock.slept, tt.waits)
			}
			if len(run.calls) != len(tt.waits)+1 {
				t.Errorf("downloads = %d, want one more than the waits", len(run.calls))
			}
		})
	}
}

func TestVerifyRefusesADownloadWithoutHashes(t *testing.T) {
	for name, stdout := range map[string]string{
		"not json":    "go: downloading",
		"no sum":      `{"GoModSum": "h1:mod-a="}`,
		"no mod hash": `{"Sum": "h1:zip-a="}`,
	} {
		t.Run(name, func(t *testing.T) {
			r := newReleased(t, goSumB)
			run := &fakeGo{respond: func(GoCmd) ([]byte, error) { return []byte(stdout), nil }}
			_, err := r.verify(t, r.deps(t, run, newClock()), r.targets(t), VerifyOptions{})
			wantCode(t, err, CodeVerify, "example.com/a@v0.2.0", stdout)
		})
	}
}

func TestVerifyWithoutTargetsRunsNothing(t *testing.T) {
	run := &fakeGo{}
	d := VerifyDeps{Run: run.run, TempDir: func() (string, error) { return "", errors.New("not called") }}
	v, err := Verify(t.Context(), d, nil, VerifyOptions{Build: true})
	if err != nil || !v.OK || v.Verified == nil || len(v.Verified) != 0 || len(run.calls) != 0 {
		t.Errorf("verification = %+v, %v, runs %+v; want an empty success and no run", v, err, run.calls)
	}
}

func TestVerifyFailsWithoutATemporaryModule(t *testing.T) {
	for name, tempDir := range map[string]func() (string, error){
		"no directory": func() (string, error) { return "", errors.New("disk full") },
		"no go.mod":    func() (string, error) { return filepath.Join(t.TempDir(), "missing"), nil },
	} {
		t.Run(name, func(t *testing.T) {
			r := newReleased(t, goSumB)
			run := &fakeGo{respond: r.served()}
			d := r.deps(t, run, newClock())
			d.TempDir = tempDir
			_, err := r.verify(t, d, r.targets(t), VerifyOptions{})
			wantCode(t, err, CodeVerify, "temporary module")
			if len(run.calls) != 0 {
				t.Errorf("go runs = %+v, want none", run.calls)
			}
		})
	}
}

// failingGoSum is a git that cannot read any go.sum.
type failingGoSum struct{ git.Git }

func (f failingGoSum) ShowFile(rev, name string) ([]byte, error) {
	if strings.HasSuffix(name, "go.sum") {
		return nil, errors.New("object missing")
	}
	return f.Git.ShowFile(rev, name)
}

func TestVerifyFailsOnAnUnreadableGoSum(t *testing.T) {
	r := newReleased(t, goSumB)
	targets := r.targets(t)
	d := r.deps(t, &fakeGo{respond: r.served()}, newClock())
	d.Git = failingGoSum{r.git}
	_, err := r.verify(t, d, targets, VerifyOptions{})
	wantCode(t, err, CodeGit, "libs/b/go.sum", r.merged, "object missing")
}

func TestVerifyBuildsTheReleasedDependentsWithAnEmptyModuleCache(t *testing.T) {
	r := newReleased(t, goSumB)
	var caches []string
	run := &fakeGo{respond: func(c GoCmd) ([]byte, error) {
		if c.Args[0] == "build" {
			cache := strings.TrimPrefix(c.Env[len(c.Env)-1], "GOMODCACHE=")
			entries, err := os.ReadDir(cache)
			if err != nil || len(entries) != 0 || !filepath.IsAbs(cache) {
				t.Errorf("GOMODCACHE %s holds %v, %v; want an empty temporary directory", cache, entries, err)
			}
			caches = append(caches, cache)
		}
		return r.served()(c)
	}}
	dir := r.repo.Path()
	v, err := r.verify(t, r.deps(t, run, newClock()), r.headTargets(t), VerifyOptions{Build: true, Dir: dir})
	if err != nil || !v.OK {
		t.Fatalf("verification = %+v, %v", v, err)
	}
	builds := run.calls[2:]
	if len(builds) != 1 {
		t.Fatalf("builds = %+v, want libs/b alone, the one release requiring another", builds)
	}
	b := builds[0]
	if b.Dir != filepath.Join(dir, "libs", "b") || !reflect.DeepEqual(b.Args, []string{"build", "./..."}) {
		t.Errorf("build = %+v", b)
	}
	for _, kv := range []string{"GOWORK=off", "GOPROXY=direct", "GONOSUMDB=example.com/a,example.com/b", "GOFLAGS=-mod=readonly -modcacherw"} {
		if !hasEnv(b, kv) {
			t.Errorf("build env = %q, want %s", b.Env, kv)
		}
	}
	if caches[0] == filepath.Join(run.calls[0].Dir, "cache") {
		t.Error("the build shares the module cache of the downloads")
	}
	if _, err := os.Stat(caches[0]); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the module cache %s is left behind: %v", caches[0], err)
	}
}

func TestVerifyBuildFails(t *testing.T) {
	r := newReleased(t, goSumB)
	run := &fakeGo{respond: func(c GoCmd) ([]byte, error) {
		if c.Args[0] == "build" {
			return nil, errors.New("missing go.sum entry")
		}
		return r.served()(c)
	}}
	_, err := r.verify(t, r.deps(t, run, newClock()), r.headTargets(t), VerifyOptions{Build: true})
	wantCode(t, err, CodeBuild, "libs/b", "missing go.sum entry")

	d := r.deps(t, &fakeGo{respond: r.served()}, newClock())
	made := 0
	d.TempDir = func() (string, error) {
		if made++; made > 1 {
			return "", errors.New("disk full")
		}
		return t.TempDir(), nil
	}
	_, err = r.verify(t, d, r.headTargets(t), VerifyOptions{Build: true})
	wantCode(t, err, CodeVerify, "module cache", "disk full")
}

func TestVerifyBuildRefusesATargetNotAtHeadBeforeAnyDownload(t *testing.T) {
	r := newReleased(t, goSumB)
	run := &fakeGo{respond: r.served()}
	d := r.deps(t, run, newClock())
	made := false
	d.TempDir = func() (string, error) { made = true; return t.TempDir(), nil }
	head, err := r.git.ResolveRev("HEAD")
	if err != nil {
		t.Fatal(err)
	}
	_, err = r.verify(t, d, r.targets(t), VerifyOptions{Build: true})
	wantCode(t, err, CodeUsage, "--build", "libs/a/v0.2.0", r.merged, head)
	if len(run.calls) != 0 || made {
		t.Errorf("go runs = %+v, temporary directory made = %v, want neither", run.calls, made)
	}

	v, err := r.verify(t, d, r.targets(t), VerifyOptions{})
	if err != nil || !v.OK {
		t.Errorf("without Build: verification = %+v, %v, want one that ignores HEAD", v, err)
	}
}

// unresolvedHead is a git in which HEAD does not resolve.
type unresolvedHead struct{ git.Git }

func (unresolvedHead) ResolveRev(string) (string, error) { return "", errors.New("not a repository") }

func TestVerifyBuildFailsWhenHeadDoesNotResolve(t *testing.T) {
	r := newReleased(t, goSumB)
	d := r.deps(t, &fakeGo{respond: r.served()}, newClock())
	d.Git = unresolvedHead{r.git}
	_, err := r.verify(t, d, r.targets(t), VerifyOptions{Build: true})
	wantCode(t, err, CodeGit, "resolve HEAD", "not a repository")
}

func TestVerificationErrOfNothingIsNil(t *testing.T) {
	var v *Verification
	if err := v.Err(); err != nil {
		t.Errorf("err = %v", err)
	}
}

func TestVerificationHumanReportsAFailingWriter(t *testing.T) {
	if err := (&Verification{}).human(failWriter{}); err == nil {
		t.Error("want the writer's failure")
	}
}

func TestTargetsOfTagsReadTheWorkspaceAtTheirCommit(t *testing.T) {
	r := newRepo()
	r.git.AddTag("libs/a/v0.2.0", r.merged)
	r.git.AddTag("libs/b/v0.2.0", r.merged)
	got, err := targetsOf(r.git, []string{"libs/a/v0.1.0", "libs/a/v0.2.0", "libs/b/v0.2.0"})
	if err != nil {
		t.Fatal(err)
	}
	want := []Release{
		{Path: "libs/a", Module: "example.com/a", Version: "v0.1.0", Tag: "libs/a/v0.1.0"},
		{Path: "libs/a", Module: "example.com/a", Version: "v0.2.0", Tag: "libs/a/v0.2.0"},
		{Path: "libs/b", Module: "example.com/b", Version: "v0.2.0", Tag: "libs/b/v0.2.0"},
	}
	for i, tg := range got {
		if tg.Release != want[i] {
			t.Errorf("target %d = %+v, want %+v", i, tg.Release, want[i])
		}
	}
	if got[0].Commit != r.start || got[1].Commit != r.merged || got[1].Workspace != got[2].Workspace {
		t.Errorf("targets = %+v, want each at its tag's commit and one workspace per commit", got)
	}
	if req := got[2].Workspace.Module("libs/b").Requires[0].Version; req != "v0.2.0" {
		t.Errorf("libs/b requires %s, want the workspace of the release commit", req)
	}
}

func TestTargetsOfRefuses(t *testing.T) {
	r := newRepo()
	r.git.AddTag("libs/c/v0.1.0", r.start)
	r.git.AddTag("libs/a/v0.2", r.start)
	_, err := targetsOf(r.git, []string{"libs/a/v9.9.9"})
	wantCode(t, err, CodeGit, "libs/a/v9.9.9")
	_, err = targetsOf(r.git, []string{"libs/c/v0.1.0"})
	wantCode(t, err, CodeUsage, "libs/c/v0.1.0 names a version of no workspace module")
	_, err = targetsOf(r.git, []string{"libs/a/v0.2"})
	wantCode(t, err, CodeUsage, "libs/a/v0.2")

	g := gittest.NewFake()
	g.AddTag("v1.0.0", g.AddCommit("chore: empty", ""))
	_, err = targetsOf(g, []string{"v1.0.0"})
	wantCode(t, err, CodeConfig)
}

func TestRunGoRunsTheGoBinaryWithTheEnvironment(t *testing.T) {
	out, err := RunGo(t.Context(), GoCmd{Dir: t.TempDir(), Args: []string{"env", "GOWORK", "GOPROXY"}, Env: []string{"GOWORK=off", "GOPROXY=direct"}})
	if err != nil || string(out) != "off\ndirect\n" {
		t.Errorf("RunGo = %q, %v", out, err)
	}
	_, err = RunGo(t.Context(), GoCmd{Dir: t.TempDir(), Args: []string{"no-such-command"}})
	if err == nil || !strings.Contains(err.Error(), "go no-such-command: exit status") || !strings.Contains(err.Error(), "unknown command") {
		t.Errorf("err = %v, want the exit status and the standard error", err)
	}
}

func TestRunGoStopsWhenItsContextIsDone(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := RunGo(ctx, GoCmd{Dir: t.TempDir(), Args: []string{"version"}})
	if !errors.Is(err, context.Canceled) || !strings.Contains(err.Error(), "go version: ") {
		t.Errorf("err = %v, want the run stopped by the cancelled context", err)
	}

	// PATH holds the fake go alone, so the script names sleep by its absolute
	// path. A script that cannot run sleep exits before the deadline, and one
	// left running exits 0 after 60s: either way the run does not end in
	// DeadlineExceeded within 30s.
	sleep, err := exec.LookPath("sleep")
	if err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(t.TempDir(), "go")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nexec '"+sleep+"' 60\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", filepath.Dir(script))
	ctx, cancel = context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err = RunGo(ctx, GoCmd{Args: []string{"mod", "download"}})
	if !errors.Is(err, context.DeadlineExceeded) || time.Since(start) > 30*time.Second {
		t.Errorf("err = %v after %s, want the hung run stopped at its deadline", err, time.Since(start))
	}
}

func TestVerifyBoundsEveryGoRun(t *testing.T) {
	tests := map[string]struct {
		timeout time.Duration
		want    []time.Duration
	}{
		// A download runs until the timeout passes: 12s, then 10s after
		// waiting 2s, then the 6s left after waiting 4s more, raised to
		// MinDownload, as is the download of b. The build has the whole
		// timeout of its own.
		"timeout above MinDownload": {
			timeout: 12 * time.Second,
			want:    []time.Duration{12 * time.Second, 10 * time.Second, MinDownload, MinDownload, 12 * time.Second},
		},
		// A timeout shorter than MinDownload bounds every download: the 1s
		// left after waiting 2s, and nothing left after waiting 1s more, are
		// raised to MinDownload and lowered to the 3s timeout.
		"timeout below MinDownload": {
			timeout: 3 * time.Second,
			want:    []time.Duration{3 * time.Second, 3 * time.Second, 3 * time.Second, 3 * time.Second, 3 * time.Second},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			r := newReleased(t, goSumB)
			failures := 2
			run := &fakeGo{respond: func(c GoCmd) ([]byte, error) {
				if c.Args[0] == "mod" && failures > 0 {
					failures--
					return nil, errors.New("unknown revision")
				}
				return r.served()(c)
			}}
			_, err := r.verify(t, r.deps(t, run, newClock()), r.headTargets(t), VerifyOptions{Timeout: tt.timeout, Build: true})
			if err != nil {
				t.Fatal(err)
			}
			if len(run.left) != len(tt.want) {
				t.Fatalf("go runs = %+v, want %d", run.calls, len(tt.want))
			}
			for i, w := range tt.want {
				if left := run.left[i]; left > w || left < w-time.Second {
					t.Errorf("run %d (%q) has %s left, want about %s", i, run.calls[i].Args, left, w)
				}
			}
		})
	}
}

func TestVerificationOfAnErrorKeepsItsCode(t *testing.T) {
	plain := errors.New("boom")
	v := failedVerification(plain)
	if v.OK || v.Verified == nil || len(v.Verified) != 0 || *v.Error != (output.ErrorBody{Message: "boom", Code: output.CodeInternal}) || v.Err() != plain {
		t.Errorf("verification = %+v, want the internal error recorded", v)
	}
	coded := &output.Error{Code: CodeUnresolved, Message: "never resolved"}
	if v := failedVerification(coded); v.Error.Code != CodeUnresolved || v.Err() != coded {
		t.Errorf("verification = %+v, want the error's code", v)
	}
}

func TestRunGoWithoutAGoBinary(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	if _, err := RunGo(t.Context(), GoCmd{Args: []string{"version"}}); err == nil {
		t.Error("want a failure without go on PATH")
	}
}

func TestTempDirIsANewEmptyDirectory(t *testing.T) {
	dir, err := TempDir()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Errorf("%s holds %v, %v", dir, entries, err)
	}
}

// tsRepo is a repository of two TypeScript packages released at the commit
// the returned targets name: @acme/a through a registry and @acme/c, which is
// private, through its tag.
func tsRepo(t *testing.T, registry string) (git.Git, []Target) {
	t.Helper()
	g := gittest.NewFake()
	files := map[string]string{
		"package.json":            `{"name":"acme","private":true,"workspaces":["packages/*"]}`,
		"package-lock.json":       `{"name":"acme","lockfileVersion":3,"packages":{"":{"name":"acme"}}}`,
		"packages/a/package.json": `{"name":"@acme/a","version":"1.3.0","publishConfig":{"registry":"` + registry + `"}}`,
		"packages/c/package.json": `{"name":"@acme/c","version":"0.6.0","private":true}`,
	}
	var paths []string
	for p := range files {
		paths = append(paths, p)
	}
	commit := g.AddCommit("chore: release", "", paths...)
	fsys := fstest.MapFS{}
	for p, data := range files {
		g.SetFile(commit, p, []byte(data))
		fsys[p] = &fstest.MapFile{Data: []byte(data)}
	}
	cfg := config.Config{Modules: []config.Module{
		{Path: "packages/a", Language: config.LanguageTypeScript, Distribution: config.DistributionRegistry, TagPrefix: "packages/a/"},
		{Path: "packages/c", Language: config.LanguageTypeScript, Distribution: config.DistributionTag, TagPrefix: "packages/c/"},
	}}
	ws, err := workspace.Load(fsys, cfg)
	if err != nil {
		t.Fatal(err)
	}
	return g, []Target{
		{Release: Release{Path: "packages/a", Module: "@acme/a", Version: "v1.3.0", Tag: "packages/a/v1.3.0"}, Commit: commit, Workspace: ws, Config: cfg},
		{Release: Release{Path: "packages/c", Module: "@acme/c", Version: "v0.6.0", Tag: "packages/c/v0.6.0"}, Commit: commit, Workspace: ws, Config: cfg},
	}
}

func TestVerifyChecksARegistryPackageAgainstItsRegistry(t *testing.T) {
	var hits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		_, _ = io.WriteString(w, `{"gitHead":"`+strings.Repeat("e", 40)+`"}`)
	}))
	defer srv.Close()
	g, targets := tsRepo(t, srv.URL)
	d := VerifyDeps{Git: g, Now: time.Now, Sleep: time.Sleep, HTTP: srv.Client(), Getenv: func(string) string { return "" }}
	v, err := Verify(t.Context(), d, targets, VerifyOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if hits != 1 || len(v.Verified) != 1 || v.OK {
		t.Fatalf("verification = %+v after %d requests, want only the registry package, not OK", v, hits)
	}
	got := v.Verified[0]
	if got.Tag != "packages/a/v1.3.0" || got.Language != config.LanguageTypeScript || got.Registry != srv.URL || got.Matches {
		t.Errorf("verified = %+v", got)
	}
	wantCode(t, v.Err(), CodeMismatch, "gitHead", targets[0].Commit)
	var b strings.Builder
	v.lines(&b)
	if !strings.HasPrefix(b.String(), "mismatch packages/a/v1.3.0: ") {
		t.Errorf("lines = %q", b.String())
	}
	data, err := json.Marshal(got)
	if err != nil || strings.Contains(string(data), "gomod_sum") || strings.Contains(string(data), `"sum"`) {
		t.Errorf("json = %s, %v; want no go.sum hashes", data, err)
	}
}

func TestVerifyPrintsTheRegistryOfAMatchingPackage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, `{}`) }))
	defer srv.Close()
	g, targets := tsRepo(t, srv.URL)
	d := VerifyDeps{Git: g, Now: time.Now, Sleep: time.Sleep, HTTP: srv.Client(), Getenv: func(string) string { return "" }}
	v, err := Verify(t.Context(), d, targets, VerifyOptions{})
	if err != nil || !v.OK {
		t.Fatalf("verification = %+v, %v", v, err)
	}
	var b strings.Builder
	if err := v.human(&b); err != nil || b.String() != "verified packages/a/v1.3.0: on "+srv.URL+"\n" {
		t.Errorf("human = %q, %v", b.String(), err)
	}
}

// registryClient is a [language.HTTPClient] that records the requests it
// answers with a version built from no commit.
type registryClient struct{ urls []string }

func (c *registryClient) Do(r *http.Request) (*http.Response, error) {
	c.urls = append(c.urls, r.URL.String())
	return &http.Response{StatusCode: http.StatusOK, Status: "200 OK", Body: io.NopCloser(strings.NewReader(`{}`))}, nil
}

func TestPublishVerifyOnlyAsksTheRegistryThroughTheHTTPSeam(t *testing.T) {
	r := gittest.NewRepo(t)
	r.Write(".toleo.yaml", "version: 1\nmodules:\n  - path: packages/a\n    language: typescript\n    tag_prefix: packages/a/\n")
	r.Write("package.json", `{"name":"acme","private":true,"workspaces":["packages/*"]}`)
	r.Write("package-lock.json", `{"name":"acme","lockfileVersion":3,"packages":{"":{"name":"acme"}}}`)
	r.Write("packages/a/package.json", `{"name":"@acme/a","version":"1.3.0"}`)
	r.Commit("chore: start", ".")
	r.Tag("packages/a/v1.3.0")

	client := &registryClient{}
	got := execute(t, CommandDeps{Run: r.Runner(), HTTP: client}, r.Path(), nil, "--verify-only", "--tags", "packages/a/v1.3.0")
	if want := "verified packages/a/v1.3.0: on https://registry.npmjs.org\n"; got.code != 0 || got.stdout != want {
		t.Errorf("run = %+v, want %q", got, want)
	}
	if want := []string{"https://registry.npmjs.org/@acme%2fa/1.3.0"}; !slices.Equal(client.urls, want) {
		t.Errorf("requests = %q, want %q", client.urls, want)
	}
}
