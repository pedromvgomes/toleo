package golang

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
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
	"github.com/pedromvgomes/toleo/internal/language"
	"github.com/pedromvgomes/toleo/internal/output"
)

// releaseFiles are the files of the release commit of a and b at v0.2.0, b
// requiring a, but b's go.sum.
var releaseFiles = map[string]string{
	"LICENSE":  "the license\n",
	"a/go.mod": "module example.com/a\n\ngo 1.26\n",
	"a/a.go":   "package a\n",
	"b/go.mod": "module example.com/b\n\ngo 1.26\n\nrequire example.com/a v0.2.0\n",
}

// goSumB is b's go.sum with a's hashes at v0.2.0, and lines of other versions
// and modules and a malformed line, which are never compared.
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

// verifyFixture is the release of a and b at v0.2.0, b requiring a, at one
// commit of a real repository with a root LICENSE.
type verifyFixture struct {
	repo   *gittest.Repo
	git    git.Git
	commit string
	fsys   fstest.MapFS
	cfg    config.Config
	// a and b are the hashes of a and b at v0.2.0 at the release commit.
	a, b [2]string
}

// newVerifyFixture commits releaseFiles with the b/go.sum goSum gives for a's
// hashes.
func newVerifyFixture(t *testing.T, goSum func(a [2]string) string) verifyFixture {
	t.Helper()
	files := maps.Clone(releaseFiles)
	a := moduleSums(t, files, "a", "example.com/a", "v0.2.0")
	files["b/go.sum"] = goSum(a)
	r := gittest.NewRepo(t)
	for p, data := range files {
		r.Write(p, data)
	}
	commit := r.Commit("feat: release", ".")
	fsys := fstest.MapFS{
		"a/go.mod": {Data: []byte(files["a/go.mod"])},
		"b/go.mod": {Data: []byte(files["b/go.mod"])},
	}
	cfg := treeConfig()
	cfg.Modules = cfg.Modules[:2]
	return verifyFixture{
		repo: r, git: r.Git(), commit: commit, fsys: fsys, cfg: cfg,
		a: a, b: moduleSums(t, files, "b", "example.com/b", "v0.2.0"),
	}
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

// served serves a and b with their hashes at the release commit.
func (f verifyFixture) served() func(language.Cmd) ([]byte, error) {
	return served(map[string][2]string{"example.com/a@v0.2.0": f.a, "example.com/b@v0.2.0": f.b})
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

func (f verifyFixture) deps(t *testing.T, run *fakeGo, clock *fakeClock) language.VerifyDeps {
	t.Helper()
	return language.VerifyDeps{
		Git:     f.git,
		RunGit:  f.repo.Runner(),
		Run:     run.run,
		Now:     clock.Now,
		Sleep:   clock.Sleep,
		TempDir: func() (string, error) { return os.MkdirTemp(t.TempDir(), "verify-") },
	}
}

// verify verifies targets of f's repository, which o.Dir names when it names
// none.
func (f verifyFixture) verify(t *testing.T, d language.VerifyDeps, targets []language.Target, o language.VerifyOptions) ([]language.Verified, error) {
	t.Helper()
	o.Dir = cmp.Or(o.Dir, f.repo.Path())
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
	f := newVerifyFixture(t, goSumB)
	run := &fakeGo{respond: f.served()}
	got, err := f.verify(t, f.deps(t, run, newClock()), f.targets(), language.VerifyOptions{})
	if err != nil {
		t.Fatal(err)
	}
	want := []language.Verified{
		{Tag: "a/v0.2.0", Sum: f.a[0], GoModSum: f.a[1], Matches: true},
		{Tag: "b/v0.2.0", Sum: f.b[0], GoModSum: f.b[1], Matches: true},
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

func TestVerifyDescribesEachDifferingHashAndGoSumLine(t *testing.T) {
	f := newVerifyFixture(t, goSumB)
	run := &fakeGo{respond: served(map[string][2]string{
		"example.com/a@v0.2.0": {"h1:other-zip=", "h1:other-mod="},
		"example.com/b@v0.2.0": f.b,
	})}
	got, err := f.verify(t, f.deps(t, run, newClock()), f.targets(), language.VerifyOptions{Build: false})
	if err != nil {
		t.Fatal(err)
	}
	if got[0].Matches || len(got[0].Problems) != 4 || !got[1].Matches {
		t.Fatalf("verified = %+v", got)
	}
	want := []string{
		"example.com/a v0.2.0: the release commit " + f.commit + " gives " + f.a[0] + ", the origin serves h1:other-zip=",
		"example.com/a v0.2.0/go.mod: the release commit " + f.commit + " gives " + f.a[1] + ", the origin serves h1:other-mod=",
	}
	if !slices.Equal(got[0].Problems[:2], want) {
		t.Errorf("problems = %q, want %q first", got[0].Problems, want)
	}
	for _, p := range got[0].Problems[2:] {
		if !strings.Contains(p, "b/go.sum") || !strings.Contains(p, "the origin serves h1:other-") {
			t.Errorf("problem = %q", p)
		}
	}
}

func TestVerifyComparesWithTheHashesOfTheReleaseCommitOnce(t *testing.T) {
	forged := [2]string{"h1:forged-zip=", "h1:forged-mod="}
	f := newVerifyFixture(t, func([2]string) string { return goSumB(forged) })
	clock := newClock()
	run := &fakeGo{respond: served(map[string][2]string{
		"example.com/a@v0.2.0": forged,
		"example.com/b@v0.2.0": {f.b[0], "h1:forged-mod="},
	})}
	got, err := f.verify(t, f.deps(t, run, clock), f.targets(), language.VerifyOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got[0].Matches || len(got[0].Problems) != 2 {
		t.Errorf("a = %+v, want the two hashes its go.sum line agrees with to differ from the release commit", got[0])
	}
	if got[1].Matches || len(got[1].Problems) != 1 || !strings.Contains(got[1].Problems[0], "example.com/b v0.2.0/go.mod: the release commit") {
		t.Errorf("b = %+v, want its go.mod hash to differ although no module depends on it", got[1])
	}
	if len(run.calls) != 2 || len(clock.slept) != 0 {
		t.Errorf("runs = %+v, waits = %v; want one download each and no retry", run.calls, clock.slept)
	}
}

func TestVerifyComputesTheHashesOfARootModule(t *testing.T) {
	files := map[string]string{"go.mod": "module example.com/r\n\ngo 1.26\n", "r.go": "package r\n", "LICENSE": "the license\n"}
	r := gittest.NewRepo(t)
	for p, data := range files {
		r.Write(p, data)
	}
	commit := r.Commit("feat: release", ".")
	cfg := config.Config{Modules: []config.Module{{Path: ".", Language: config.LanguageGo, Distribution: config.DistributionRegistry}}}
	target := language.Target{
		Unit:   language.Unit{Dir: ".", Name: "example.com/r", Version: "v1.0.0", Language: config.LanguageGo, Distribution: config.DistributionRegistry},
		Tag:    "v1.0.0",
		Commit: commit,
		FS:     git.FS(r.Git(), commit),
		Config: cfg,
	}
	want := moduleSums(t, files, ".", "example.com/r", "v1.0.0")
	f := verifyFixture{repo: r, git: r.Git()}
	run := &fakeGo{respond: served(map[string][2]string{"example.com/r@v1.0.0": want})}
	got, err := f.verify(t, f.deps(t, run, newClock()), []language.Target{target}, language.VerifyOptions{})
	if err != nil || len(got) != 1 || !got[0].Matches {
		t.Errorf("verified = %+v, %v; want the root module to match %v", got, err, want)
	}
}

func TestVerifyHashesTheRootLICENSEAsTheCommitStoresIt(t *testing.T) {
	for name, license := range map[string]string{"converted by attributes": "the license\n", "absent": ""} {
		t.Run(name, func(t *testing.T) { verifyRootLICENSE(t, license) })
	}
}

func verifyRootLICENSE(t *testing.T, license string) {
	t.Helper()
	files := map[string]string{"m/go.mod": "module example.com/m\n\ngo 1.26\n", "m/m.go": "package m\n"}
	if license != "" {
		files["LICENSE"] = license
	}
	r := gittest.NewRepo(t)
	for p, data := range files {
		r.Write(p, data)
	}
	r.Write(".gitattributes", "LICENSE text eol=crlf\n")
	commit := r.Commit("feat: release", ".")
	cfg := config.Config{Modules: []config.Module{{Path: "m", Language: config.LanguageGo, Distribution: config.DistributionRegistry}}}
	target := language.Target{
		Unit:   language.Unit{Dir: "m", Name: "example.com/m", Version: "v0.1.0", Language: config.LanguageGo, Distribution: config.DistributionRegistry},
		Tag:    "m/v0.1.0",
		Commit: commit,
		FS:     git.FS(r.Git(), commit),
		Config: cfg,
	}
	want := moduleSums(t, files, "m", "example.com/m", "v0.1.0")
	f := verifyFixture{repo: r, git: r.Git()}
	run := &fakeGo{respond: served(map[string][2]string{"example.com/m@v0.1.0": want})}
	got, err := f.verify(t, f.deps(t, run, newClock()), []language.Target{target}, language.VerifyOptions{})
	if err != nil || len(got) != 1 || !got[0].Matches {
		t.Errorf("verified = %+v, %v; want the hashes of the raw LICENSE, %v", got, err, want)
	}
}

// failingGit is a git whose ListTree fails, and whose ShowFile fails for a
// go.mod when goMod is set.
type failingGit struct {
	git.Git
	goMod   bool
	license bool
}

func (f failingGit) ListTree(rev, dir string) ([]string, error) {
	if f.goMod || f.license {
		return f.Git.ListTree(rev, dir)
	}
	return nil, errors.New("tree missing")
}

func (f failingGit) ShowFile(rev, name string) ([]byte, error) {
	if f.goMod && strings.HasSuffix(name, "go.mod") {
		return nil, errors.New("blob missing")
	}
	if f.license && name == "LICENSE" {
		return nil, errors.New("license blob missing")
	}
	return f.Git.ShowFile(rev, name)
}

func TestVerifyFailsWhenTheReleaseCommitCannotBeHashed(t *testing.T) {
	tests := map[string]struct {
		edit  func(f verifyFixture, d *language.VerifyDeps, target *language.Target)
		code  string
		parts []string
	}{
		"no listing": {
			edit:  func(f verifyFixture, d *language.VerifyDeps, _ *language.Target) { d.Git = failingGit{Git: f.git} },
			code:  language.CodeGit,
			parts: []string{"list LICENSE", "tree missing"},
		},
		"no LICENSE blob": {
			edit: func(f verifyFixture, d *language.VerifyDeps, _ *language.Target) {
				d.Git = failingGit{Git: f.git, license: true}
			},
			code:  language.CodeGit,
			parts: []string{"read LICENSE", "license blob missing"},
		},
		"no go.mod": {
			edit: func(f verifyFixture, d *language.VerifyDeps, _ *language.Target) {
				d.Git = failingGit{Git: f.git, goMod: true}
			},
			code:  language.CodeGit,
			parts: []string{"read a/go.mod", "blob missing"},
		},
		"no archive": {
			edit: func(_ verifyFixture, d *language.VerifyDeps, _ *language.Target) {
				d.RunGit = func(string, ...string) ([]byte, error) { return nil, errors.New("git gone") }
			},
			code:  language.CodeGit,
			parts: []string{"archive a at", "git gone"},
		},
		"no module zip": {
			edit: func(_ verifyFixture, _ *language.VerifyDeps, target *language.Target) {
				target.Name = "example.com/a/v2"
			},
			code:  language.CodeVerify,
			parts: []string{"compute the hashes of example.com/a/v2@v0.2.0"},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			f := newVerifyFixture(t, goSumB)
			run := &fakeGo{respond: func(language.Cmd) ([]byte, error) {
				return json.Marshal(map[string]string{"Sum": f.a[0], "GoModSum": f.a[1]})
			}}
			d := f.deps(t, run, newClock())
			target := f.target("a")
			tt.edit(f, &d, &target)
			_, err := f.verify(t, d, []language.Target{target}, language.VerifyOptions{})
			wantCode(t, err, tt.code, tt.parts...)
		})
	}
}

func TestVerifyBuildsNothingWhenATargetDiffers(t *testing.T) {
	f := newVerifyFixture(t, goSumB)
	run := &fakeGo{respond: served(map[string][2]string{"example.com/a@v0.2.0": {"x", "y"}, "example.com/b@v0.2.0": f.b})}
	if _, err := f.verify(t, f.deps(t, run, newClock()), f.targets(), language.VerifyOptions{Build: true}); err != nil {
		t.Fatal(err)
	}
	if len(run.calls) != 2 {
		t.Errorf("runs = %+v, want the downloads alone", run.calls)
	}
}

func TestVerifyRetriesUntilTheVersionResolves(t *testing.T) {
	f := newVerifyFixture(t, goSumB)
	clock := newClock()
	fails := 2
	run := &fakeGo{respond: func(c language.Cmd) ([]byte, error) {
		if fails > 0 {
			fails--
			return []byte(`{"Error":"not found yet"}`), errors.New("exit status 1")
		}
		return f.served()(c)
	}}
	if _, err := f.verify(t, f.deps(t, run, clock), f.targets()[:1], language.VerifyOptions{}); err != nil {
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
			f := newVerifyFixture(t, goSumB)
			clock := newClock()
			run := &fakeGo{respond: func(language.Cmd) ([]byte, error) { return []byte(tt.stdout), errors.New("exit status 1") }}
			_, err := f.verify(t, f.deps(t, run, clock), f.targets()[:1], language.VerifyOptions{Timeout: 7 * time.Second})
			wantCode(t, err, language.CodeUnresolved, "example.com/a@v0.2.0", "a/v0.2.0", "7s", tt.want)
		})
	}
}

func TestVerifyFailsWhenTheDownloadReportsNoHashes(t *testing.T) {
	for _, stdout := range []string{`{"Sum":"h1:x="}`, `not json`, `{"GoModSum":"h1:y="}`} {
		f := newVerifyFixture(t, goSumB)
		run := &fakeGo{respond: func(language.Cmd) ([]byte, error) { return []byte(stdout), nil }}
		_, err := f.verify(t, f.deps(t, run, newClock()), f.targets(), language.VerifyOptions{})
		wantCode(t, err, language.CodeVerify, "reported no hashes", "example.com/a@v0.2.0")
	}
}

func TestVerifyFailsWithoutATemporaryModule(t *testing.T) {
	for name, tempDir := range map[string]func() (string, error){
		"no directory": func() (string, error) { return "", errors.New("disk full") },
		"no go.mod":    func() (string, error) { return filepath.Join(t.TempDir(), "missing"), nil },
	} {
		t.Run(name, func(t *testing.T) {
			f := newVerifyFixture(t, goSumB)
			run := &fakeGo{respond: f.served()}
			d := f.deps(t, run, newClock())
			d.TempDir = tempDir
			_, err := f.verify(t, d, f.targets(), language.VerifyOptions{})
			wantCode(t, err, language.CodeVerify, "temporary module")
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
	f := newVerifyFixture(t, goSumB)
	d := f.deps(t, &fakeGo{respond: f.served()}, newClock())
	d.Git = failingGoSum{f.git}
	_, err := f.verify(t, d, f.targets(), language.VerifyOptions{})
	wantCode(t, err, language.CodeGit, "b/go.sum", f.commit, "object missing")
}

func TestVerifyFailsOnAWorkspaceItCannotLoad(t *testing.T) {
	f := newVerifyFixture(t, goSumB)
	run := &fakeGo{respond: f.served()}
	target := f.target("a")
	target.FS = fstest.MapFS{}
	_, err := f.verify(t, f.deps(t, run, newClock()), []language.Target{target}, language.VerifyOptions{})
	if err == nil || !strings.Contains(err.Error(), "load the workspace at "+f.commit) {
		t.Errorf("err = %v", err)
	}
}

func TestVerifyLeavesOutModulesDistributedAsAssets(t *testing.T) {
	f := newVerifyFixture(t, goSumB)
	run := &fakeGo{respond: f.served()}
	asset := f.target("a")
	asset.Distribution = config.DistributionAssets
	d := f.deps(t, run, newClock())
	var gitRuns [][]string
	d.RunGit = func(dir string, args ...string) ([]byte, error) {
		gitRuns = append(gitRuns, args)
		return f.repo.Runner()(dir, args...)
	}
	got, err := f.verify(t, d, []language.Target{asset}, language.VerifyOptions{Build: true})
	if err != nil || len(got) != 0 || len(run.calls) != 0 || len(gitRuns) != 0 {
		t.Errorf("verified = %+v, %v, runs = %+v, git runs = %q; want nothing", got, err, run.calls, gitRuns)
	}
}

func TestVerifyBuildsTheReleasedDependentsWithAnEmptyModuleCache(t *testing.T) {
	f := newVerifyFixture(t, goSumB)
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
		return f.served()(c)
	}}
	dir := f.repo.Path()
	got, err := f.verify(t, f.deps(t, run, newClock()), f.targets(), language.VerifyOptions{Build: true, Dir: dir})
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
	f := newVerifyFixture(t, goSumB)
	run := &fakeGo{respond: func(c language.Cmd) ([]byte, error) {
		if c.Args[0] == "build" {
			return nil, errors.New("undefined: x")
		}
		return f.served()(c)
	}}
	_, err := f.verify(t, f.deps(t, run, newClock()), f.targets(), language.VerifyOptions{Build: true})
	wantCode(t, err, language.CodeBuild, "b does not build", "undefined: x")

	calls := 0
	d := f.deps(t, &fakeGo{respond: f.served()}, newClock())
	d.TempDir = func() (string, error) {
		if calls++; calls == 2 {
			return "", errors.New("disk full")
		}
		return os.MkdirTemp(t.TempDir(), "verify-")
	}
	_, err = f.verify(t, d, f.targets(), language.VerifyOptions{Build: true})
	wantCode(t, err, language.CodeVerify, "module cache", "disk full")
}

func TestVerifyBuildRefusesATargetOffHead(t *testing.T) {
	f := newVerifyFixture(t, goSumB)
	f.repo.Commit("feat: later")
	run := &fakeGo{respond: f.served()}
	_, err := f.verify(t, f.deps(t, run, newClock()), f.targets(), language.VerifyOptions{Build: true})
	wantCode(t, err, language.CodeUsage, "--build builds the working tree")
	if len(run.calls) != 0 {
		t.Errorf("runs = %+v, want none before the refusal", run.calls)
	}
}

func TestVerifyBoundsEveryRunByTheTimeout(t *testing.T) {
	f := newVerifyFixture(t, goSumB)
	run := &fakeGo{respond: f.served()}
	if _, err := f.verify(t, f.deps(t, run, newClock()), f.targets(), language.VerifyOptions{Timeout: time.Hour, Build: true}); err != nil {
		t.Fatal(err)
	}
	for i, left := range run.left {
		if left <= 0 || left > time.Hour {
			t.Errorf("run %d had %v left, want at most the timeout", i, left)
		}
	}
}

func TestVerifySharesTheWorkspaceOfACommit(t *testing.T) {
	f := newVerifyFixture(t, goSumB)
	counted := &countingFS{MapFS: f.fsys}
	a, b := f.target("a"), f.target("b")
	a.FS, b.FS = counted, counted
	if _, err := f.verify(t, f.deps(t, &fakeGo{respond: f.served()}, newClock()), []language.Target{a, b}, language.VerifyOptions{}); err != nil {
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
