package golang

import (
	"context"
	"encoding/json"
	"errors"
	"os"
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
	"github.com/pedromvgomes/toleo/internal/language"
	"github.com/pedromvgomes/toleo/internal/output"
)

// The hashes the origin serves for example.com/a v0.2.0.
const (
	sumA    = "h1:zip-a="
	modSumA = "h1:mod-a="
)

// goSumB is b's go.sum at the release commit: the lines of a v0.2.0, and lines of other
// versions and modules and a malformed line, which are never compared.
const goSumB = "example.com/a v0.1.0 h1:old-zip=\n" +
	"example.com/a v0.1.0/go.mod h1:old-mod=\n" +
	"example.com/a v0.2.0 " + sumA + "\n" +
	"example.com/a v0.2.0/go.mod " + modSumA + "\n" +
	"example.com/other v0.2.0 h1:other=\n" +
	"not a go.sum line at all\n"

// verifyFixture is the release of a and b at v0.2.0, b requiring a, at one commit.
type verifyFixture struct {
	git    *gittest.Fake
	commit string
	fsys   fstest.MapFS
	cfg    config.Config
}

func newVerifyFixture(goSum string) verifyFixture {
	g := gittest.NewFake()
	commit := g.AddCommit("feat: release", "")
	g.SetFile(commit, "b/go.sum", []byte(goSum))
	fsys := fstest.MapFS{
		"a/go.mod": {Data: []byte("module example.com/a\n\ngo 1.26\n")},
		"b/go.mod": {Data: []byte("module example.com/b\n\ngo 1.26\n\nrequire example.com/a v0.2.0\n")},
	}
	cfg := treeConfig()
	cfg.Modules = cfg.Modules[:2]
	return verifyFixture{git: g, commit: commit, fsys: fsys, cfg: cfg}
}

func (f verifyFixture) target(dir string) language.Target {
	return language.Target{
		Unit:   language.Unit{Dir: dir, Name: "example.com/" + dir, Version: "v0.2.0", Language: config.LanguageGo, Distribution: config.DistributionRegistry},
		Tag:    dir + "/v0.2.0",
		Commit: f.commit,
		FS:     f.fsys,
		Config: f.cfg,
	}
}

func (f verifyFixture) targets() []language.Target {
	return []language.Target{f.target("a"), f.target("b")}
}

// fakeClock is a clock whose Sleep advances Now and records the wait.
type fakeClock struct {
	now   time.Time
	slept []time.Duration
}

func newClock() *fakeClock { return &fakeClock{now: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)} }

func (c *fakeClock) Now() time.Time { return c.now }

func (c *fakeClock) Sleep(d time.Duration) {
	c.slept = append(c.slept, d)
	c.now = c.now.Add(d)
}

// fakeGo is a command runner that records every run and the time left before the deadline of
// its context, and answers it with respond.
type fakeGo struct {
	calls   []language.Cmd
	left    []time.Duration
	respond func(c language.Cmd) ([]byte, error)
}

func (f *fakeGo) run(ctx context.Context, c language.Cmd) ([]byte, error) {
	f.calls = append(f.calls, c)
	left := time.Duration(-1)
	if deadline, ok := ctx.Deadline(); ok {
		left = time.Until(deadline)
	}
	f.left = append(f.left, left)
	return f.respond(c)
}

// downloads returns the runs of `go mod download`.
func (f *fakeGo) downloads() []language.Cmd {
	return slices.DeleteFunc(slices.Clone(f.calls), func(c language.Cmd) bool { return c.Args[0] != "mod" })
}

// served answers `go mod download -json` with the hashes of hashes, keyed by
// "<module>@<version>", and every other run with success.
func served(hashes map[string][2]string) func(language.Cmd) ([]byte, error) {
	return func(c language.Cmd) ([]byte, error) {
		if c.Args[0] != "mod" {
			return nil, nil
		}
		h := hashes[c.Args[3]]
		return json.Marshal(map[string]string{"Path": strings.Split(c.Args[3], "@")[0], "Sum": h[0], "GoModSum": h[1]})
	}
}

var bothServed = served(map[string][2]string{
	"example.com/a@v0.2.0": {sumA, modSumA},
	"example.com/b@v0.2.0": {"h1:zip-b=", "h1:mod-b="},
})

func (f verifyFixture) deps(t *testing.T, run *fakeGo, clock *fakeClock) language.VerifyDeps {
	t.Helper()
	return language.VerifyDeps{
		Git:     f.git,
		Run:     run.run,
		Now:     clock.Now,
		Sleep:   clock.Sleep,
		TempDir: func() (string, error) { return os.MkdirTemp(t.TempDir(), "verify-") },
	}
}

func verify(t *testing.T, d language.VerifyDeps, targets []language.Target, o language.VerifyOptions) ([]language.Verified, error) {
	t.Helper()
	return Stages{}.Verify(t.Context(), language.VerifyRequest{Targets: targets, Options: o, Deps: d})
}

func wantCode(t *testing.T, err error, code string, parts ...string) {
	t.Helper()
	var coded *output.Error
	if !errors.As(err, &coded) || coded.Code != code {
		t.Fatalf("error = %v, want code %q", err, code)
	}
	for _, p := range parts {
		if !strings.Contains(err.Error(), p) {
			t.Errorf("error = %q, want it to contain %q", err, p)
		}
	}
}

func TestVerifyDownloadsEveryTargetFromItsOriginAndComparesTheHashes(t *testing.T) {
	f := newVerifyFixture(goSumB)
	run := &fakeGo{respond: bothServed}
	got, err := verify(t, f.deps(t, run, newClock()), f.targets(), language.VerifyOptions{})
	if err != nil {
		t.Fatal(err)
	}
	want := []language.Verified{
		{Tag: "a/v0.2.0", Sum: sumA, GoModSum: modSumA, Matches: true},
		{Tag: "b/v0.2.0", Sum: "h1:zip-b=", GoModSum: "h1:mod-b=", Matches: true},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("verified = %+v, want %+v", got, want)
	}
	dl := run.downloads()
	if len(dl) != 2 || len(run.calls) != 2 {
		t.Fatalf("runs = %+v, want two downloads and no build", run.calls)
	}
	for _, kv := range []string{"GOWORK=off", "GOPROXY=direct", "GONOSUMDB=example.com/a", "GOFLAGS=-mod=mod -modcacherw"} {
		if !slices.Contains(dl[0].Env, kv) {
			t.Errorf("env = %v, want %s", dl[0].Env, kv)
		}
	}
	if !slices.Equal(dl[0].Args, []string{"mod", "download", "-json", "example.com/a@v0.2.0"}) {
		t.Errorf("args = %v", dl[0].Args)
	}
}

func TestVerifyDescribesEachDifferingGoSumLine(t *testing.T) {
	f := newVerifyFixture(goSumB)
	run := &fakeGo{respond: served(map[string][2]string{
		"example.com/a@v0.2.0": {"h1:other-zip=", "h1:other-mod="},
		"example.com/b@v0.2.0": {"h1:zip-b=", "h1:mod-b="},
	})}
	got, err := verify(t, f.deps(t, run, newClock()), f.targets(), language.VerifyOptions{Build: false})
	if err != nil {
		t.Fatal(err)
	}
	if got[0].Matches || len(got[0].Problems) != 2 || !got[1].Matches {
		t.Fatalf("verified = %+v", got)
	}
	for _, p := range got[0].Problems {
		if !strings.Contains(p, "b/go.sum") || !strings.Contains(p, "the origin serves h1:other-") {
			t.Errorf("problem = %q", p)
		}
	}
}

func TestVerifyBuildsNothingWhenATargetDiffers(t *testing.T) {
	f := newVerifyFixture(goSumB)
	run := &fakeGo{respond: served(map[string][2]string{"example.com/a@v0.2.0": {"x", "y"}, "example.com/b@v0.2.0": {"h1:zip-b=", "h1:mod-b="}})}
	if _, err := verify(t, f.deps(t, run, newClock()), f.targets(), language.VerifyOptions{Build: true, Dir: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	if len(run.calls) != 2 {
		t.Errorf("runs = %+v, want the downloads alone", run.calls)
	}
}

func TestVerifyRetriesUntilTheVersionResolves(t *testing.T) {
	f := newVerifyFixture(goSumB)
	clock := newClock()
	fails := 2
	run := &fakeGo{respond: func(c language.Cmd) ([]byte, error) {
		if fails > 0 {
			fails--
			return []byte(`{"Error":"not found yet"}`), errors.New("exit status 1")
		}
		return bothServed(c)
	}}
	if _, err := verify(t, f.deps(t, run, clock), f.targets()[:1], language.VerifyOptions{}); err != nil {
		t.Fatal(err)
	}
	if want := []time.Duration{language.InitialBackoff, 2 * language.InitialBackoff}; !slices.Equal(clock.slept, want) {
		t.Errorf("slept = %v, want %v", clock.slept, want)
	}
}

func TestVerifyFailsOnceTheTimeoutPasses(t *testing.T) {
	for name, tt := range map[string]struct {
		stdout string
		want   string
	}{
		"the go command's own error": {`{"Error":"unknown revision a/v0.2.0"}`, "unknown revision a/v0.2.0"},
		"the failure of the run":     {"", "exit status 1"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newVerifyFixture(goSumB)
			clock := newClock()
			run := &fakeGo{respond: func(language.Cmd) ([]byte, error) { return []byte(tt.stdout), errors.New("exit status 1") }}
			_, err := verify(t, f.deps(t, run, clock), f.targets()[:1], language.VerifyOptions{Timeout: 7 * time.Second})
			wantCode(t, err, language.CodeUnresolved, "example.com/a@v0.2.0", "a/v0.2.0", "7s", tt.want)
		})
	}
}

func TestVerifyFailsWhenTheDownloadReportsNoHashes(t *testing.T) {
	for _, stdout := range []string{`{"Sum":"h1:x="}`, `not json`, `{"GoModSum":"h1:y="}`} {
		f := newVerifyFixture(goSumB)
		run := &fakeGo{respond: func(language.Cmd) ([]byte, error) { return []byte(stdout), nil }}
		_, err := verify(t, f.deps(t, run, newClock()), f.targets(), language.VerifyOptions{})
		wantCode(t, err, language.CodeVerify, "reported no hashes", "example.com/a@v0.2.0")
	}
}

func TestVerifyFailsWithoutATemporaryModule(t *testing.T) {
	for name, tempDir := range map[string]func() (string, error){
		"no directory": func() (string, error) { return "", errors.New("disk full") },
		"no go.mod":    func() (string, error) { return filepath.Join(t.TempDir(), "missing"), nil },
	} {
		t.Run(name, func(t *testing.T) {
			f := newVerifyFixture(goSumB)
			run := &fakeGo{respond: bothServed}
			d := f.deps(t, run, newClock())
			d.TempDir = tempDir
			_, err := verify(t, d, f.targets(), language.VerifyOptions{})
			wantCode(t, err, language.CodeVerify, "temporary module")
			if len(run.calls) != 0 {
				t.Errorf("go runs = %+v, want none", run.calls)
			}
		})
	}
}

// failingGoSum is a git that cannot read any go.sum.
type failingGoSum struct{ git.Git }

func (failingGoSum) ShowFile(string, string) ([]byte, error) {
	return nil, errors.New("object missing")
}

func TestVerifyFailsOnAnUnreadableGoSum(t *testing.T) {
	f := newVerifyFixture(goSumB)
	d := f.deps(t, &fakeGo{respond: bothServed}, newClock())
	d.Git = failingGoSum{f.git}
	_, err := verify(t, d, f.targets(), language.VerifyOptions{})
	wantCode(t, err, language.CodeGit, "b/go.sum", f.commit, "object missing")
}

func TestVerifyFailsOnAWorkspaceItCannotLoad(t *testing.T) {
	f := newVerifyFixture(goSumB)
	run := &fakeGo{respond: bothServed}
	target := f.target("a")
	target.FS = fstest.MapFS{}
	_, err := verify(t, f.deps(t, run, newClock()), []language.Target{target}, language.VerifyOptions{})
	if err == nil || !strings.Contains(err.Error(), "load the workspace at "+f.commit) {
		t.Errorf("err = %v", err)
	}
}

func TestVerifyLeavesOutModulesDistributedAsAssets(t *testing.T) {
	f := newVerifyFixture(goSumB)
	run := &fakeGo{respond: bothServed}
	asset := f.target("a")
	asset.Distribution = config.DistributionAssets
	got, err := verify(t, f.deps(t, run, newClock()), []language.Target{asset}, language.VerifyOptions{Build: true})
	if err != nil || len(got) != 0 || len(run.calls) != 0 {
		t.Errorf("verified = %+v, %v, runs = %+v; want nothing", got, err, run.calls)
	}
}

func TestVerifyBuildsTheReleasedDependentsWithAnEmptyModuleCache(t *testing.T) {
	f := newVerifyFixture(goSumB)
	var caches []string
	run := &fakeGo{respond: func(c language.Cmd) ([]byte, error) {
		if c.Args[0] == "build" {
			for _, kv := range c.Env {
				if v, ok := strings.CutPrefix(kv, "GOMODCACHE="); ok {
					caches = append(caches, v)
				}
			}
			return nil, nil
		}
		return bothServed(c)
	}}
	dir := t.TempDir()
	got, err := verify(t, f.deps(t, run, newClock()), f.targets(), language.VerifyOptions{Build: true, Dir: dir})
	if err != nil || len(got) != 2 {
		t.Fatalf("verified = %+v, %v", got, err)
	}
	var builds []language.Cmd
	for _, c := range run.calls {
		if c.Args[0] == "build" {
			builds = append(builds, c)
		}
	}
	if len(builds) != 1 || builds[0].Dir != filepath.Join(dir, "b") {
		t.Fatalf("builds = %+v, want b alone, which requires a released module", builds)
	}
	for _, kv := range []string{"GOWORK=off", "GOPROXY=direct", "GONOSUMDB=example.com/a,example.com/b", "GOFLAGS=-mod=readonly -modcacherw"} {
		if !slices.Contains(builds[0].Env, kv) {
			t.Errorf("env = %v, want %s", builds[0].Env, kv)
		}
	}
	if _, err := os.Stat(caches[0]); !os.IsNotExist(err) {
		t.Errorf("module cache %s was not removed: %v", caches[0], err)
	}
}

func TestVerifyBuildFailures(t *testing.T) {
	f := newVerifyFixture(goSumB)
	run := &fakeGo{respond: func(c language.Cmd) ([]byte, error) {
		if c.Args[0] == "build" {
			return nil, errors.New("undefined: x")
		}
		return bothServed(c)
	}}
	_, err := verify(t, f.deps(t, run, newClock()), f.targets(), language.VerifyOptions{Build: true, Dir: t.TempDir()})
	wantCode(t, err, language.CodeBuild, "b does not build", "undefined: x")

	calls := 0
	d := f.deps(t, &fakeGo{respond: bothServed}, newClock())
	d.TempDir = func() (string, error) {
		if calls++; calls == 2 {
			return "", errors.New("disk full")
		}
		return os.MkdirTemp(t.TempDir(), "verify-")
	}
	_, err = verify(t, d, f.targets(), language.VerifyOptions{Build: true, Dir: t.TempDir()})
	wantCode(t, err, language.CodeVerify, "module cache", "disk full")
}

func TestVerifyBuildRefusesATargetOffHead(t *testing.T) {
	f := newVerifyFixture(goSumB)
	f.git.AddCommit("feat: later", "")
	run := &fakeGo{respond: bothServed}
	_, err := verify(t, f.deps(t, run, newClock()), f.targets(), language.VerifyOptions{Build: true})
	wantCode(t, err, language.CodeUsage, "--build builds the working tree")
	if len(run.calls) != 0 {
		t.Errorf("runs = %+v, want none before the refusal", run.calls)
	}
}

func TestVerifyBoundsEveryRunByTheTimeout(t *testing.T) {
	f := newVerifyFixture(goSumB)
	run := &fakeGo{respond: bothServed}
	if _, err := verify(t, f.deps(t, run, newClock()), f.targets(), language.VerifyOptions{Timeout: time.Hour, Build: true, Dir: t.TempDir()}); err != nil {
		t.Fatal(err)
	}
	for i, left := range run.left {
		if left <= 0 || left > time.Hour {
			t.Errorf("run %d had %v left, want at most the timeout", i, left)
		}
	}
}

func TestVerifySharesTheWorkspaceOfACommit(t *testing.T) {
	f := newVerifyFixture(goSumB)
	counted := &countingFS{MapFS: f.fsys}
	a, b := f.target("a"), f.target("b")
	a.FS, b.FS = counted, counted
	if _, err := verify(t, f.deps(t, &fakeGo{respond: bothServed}, newClock()), []language.Target{a, b}, language.VerifyOptions{}); err != nil {
		t.Fatal(err)
	}
	if counted.reads != 2 {
		t.Errorf("go.mod files read %d times, want once each", counted.reads)
	}
}

// countingFS counts the go.mod files read from it.
type countingFS struct {
	fstest.MapFS
	reads int
}

func (c *countingFS) ReadFile(name string) ([]byte, error) {
	c.reads++
	return c.MapFS.ReadFile(name)
}
