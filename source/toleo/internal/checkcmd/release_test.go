package checkcmd

import (
	"bytes"
	"errors"
	"os"
	"strings"
	"testing"

	"go.vipengele.org/cli/spec"

	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/git"
	"github.com/pedromvgomes/toleo/internal/git/gittest"
	"github.com/pedromvgomes/toleo/internal/planfile"
	"github.com/pedromvgomes/toleo/internal/workspace"
)

// pending returns a repository where a and b are released at v0.1.0 and a then
// gains a feat, so a is changed and b, whose bump_on names a, cascades. HEAD is
// on main.
func pending(t *testing.T) *gittest.Repo {
	t.Helper()
	r := gittest.NewRepo(t)
	for name, content := range clean {
		r.Write(name, content)
	}
	r.Commit("chore: start", ".")
	r.Tag("a/v0.1.0")
	r.Tag("b/v0.1.0")
	r.Write("a/a.go", "package a\n")
	r.Commit("feat: add a", "a")
	return r
}

// commitPlan writes a plan releasing the modules of releases at their trees at
// HEAD, skipping those of skipped and recording written, and commits it.
func commitPlan(t *testing.T, r *gittest.Repo, releases []string, skipped []string, written ...planfile.Written) {
	t.Helper()
	f := planfile.File{Version: planfile.SchemaVersion, Written: written}
	for i, dir := range releases {
		f.Releases = append(f.Releases, planfile.Release{
			Path:     dir,
			Module:   "example.com/" + dir,
			Previous: "v0.1.0",
			Version:  "v0.2.0",
			Level:    i,
			Tree:     r.Run("rev-parse", "HEAD:"+dir),
			Reason:   planfile.ReasonChanged,
		})
	}
	for _, dir := range skipped {
		f.Skipped = append(f.Skipped, planfile.Skip{Path: dir, Reason: "not yet"})
	}
	var b bytes.Buffer
	if err := planfile.Write(&b, f); err != nil {
		t.Fatal(err)
	}
	r.Write(planfile.FileName, b.String())
	r.Commit("chore: release", planfile.FileName)
}

func onReleaseBranch(r *gittest.Repo) {
	r.Run("switch", "-q", "-c", config.DefaultReleaseBranch)
}

func checkRepo(t *testing.T, r *gittest.Repo, args ...string) result {
	t.Helper()
	return execute(t, Deps{Git: func(string) git.Git { return r.Git() }}, &spec.Env{WorkDir: r.Path()}, args...)
}

func TestChangedModuleMissingFromThePlanFailsOnTheReleaseBranch(t *testing.T) {
	r := pending(t)
	commitPlan(t, r, []string{"a"}, nil)
	onReleaseBranch(r)
	got := checkRepo(t, r)
	want := "error:\n  [changed-not-planned] b: cascades from a bump_on dependency since its latest release but is neither released nor skipped by .toleo/release.yaml\n"
	if got.code != 1 || got.stdout != want {
		t.Errorf("exit %d, stdout %q, stderr %q", got.code, got.stdout, got.stderr)
	}
}

func TestChangedModuleMissingFromThePlanIsNamedAsChanged(t *testing.T) {
	r := pending(t)
	commitPlan(t, r, []string{"b"}, nil)
	got := checkRepo(t, r, "--release")
	if got.code != 1 || !strings.Contains(got.stdout, "[changed-not-planned] a: changed since its latest release") {
		t.Errorf("exit %d, stdout %q, stderr %q", got.code, got.stdout, got.stderr)
	}
}

func TestAChangeToAnUnplannedModuleCountsWhicheverCommitHoldsIt(t *testing.T) {
	r := gittest.NewRepo(t)
	for name, content := range clean {
		r.Write(name, content)
	}
	r.Commit("chore: start", ".")
	r.Tag("a/v0.1.0")
	r.Tag("b/v0.1.0")
	r.Write("b/b.go", "package b\n")
	r.Commit("feat: add b", "b")
	r.Write("a/package-lock.json", "{}\n")
	r.Run("add", "a")
	commitPlan(t, r, []string{"b"}, nil, planfile.Written{Path: "a/package-lock.json"})
	if files := r.Run("show", "--name-only", "--format=", "HEAD"); !strings.Contains(files, "a/package-lock.json") {
		t.Fatalf("the commit of the plan holds %q", files)
	}
	if got := checkRepo(t, r, "--strict"); got.code != 0 || got.stdout != "ok\n" {
		t.Errorf("lockfile written with the plan: exit %d, stdout %q, stderr %q", got.code, got.stdout, got.stderr)
	}
	released := r.Run("rev-parse", "HEAD")
	want := "error:\n  [changed-not-planned] a: changed since its latest release but is neither released nor skipped by .toleo/release.yaml\n"
	for name, tc := range map[string]struct {
		file   string
		commit []string
	}{
		"source amended into the plan's commit": {"a/late.go", []string{"--amend", "--no-edit"}},
		"unrecorded lockfile amended into it":   {"a/ui/package-lock.json", []string{"--amend", "--no-edit"}},
		"source in a later commit":              {"a/late.go", []string{"-m", "fix: late change"}},
		"lockfile in a later commit":            {"a/package-lock.json", []string{"-m", "fix: late change"}},
	} {
		t.Run(name, func(t *testing.T) {
			r.Run("reset", "-q", "--hard", released)
			r.Write(tc.file, "late\n")
			r.Run("add", "a")
			r.Run(append([]string{"commit", "-q"}, tc.commit...)...)
			if got := checkRepo(t, r, "--strict"); got.code != 1 || got.stdout != want {
				t.Errorf("exit %d, stdout %q, stderr %q", got.code, got.stdout, got.stderr)
			}
		})
	}
}

func TestSkippedModuleCountsAsPlanned(t *testing.T) {
	r := pending(t)
	commitPlan(t, r, []string{"a"}, []string{"b"})
	onReleaseBranch(r)
	if got := checkRepo(t, r); got.code != 0 || got.stdout != "ok\n" {
		t.Errorf("exit %d, stdout %q, stderr %q", got.code, got.stdout, got.stderr)
	}
}

func TestEditingAPlannedModuleAfterPlanningIsTreeDrift(t *testing.T) {
	r := pending(t)
	commitPlan(t, r, []string{"a", "b"}, nil)
	onReleaseBranch(r)
	planned := r.Run("rev-parse", "HEAD:a")
	r.Write("a/late.go", "package a\n")
	r.Commit("fix: late change", "a")
	got := checkRepo(t, r)
	want := "[tree-drift] a: tree " + r.Run("rev-parse", "HEAD:a") + " at HEAD differs from the planned tree " + planned + "\n"
	if got.code != 1 || !strings.Contains(got.stdout, want) || strings.Contains(got.stdout, "[tree-drift] b") {
		t.Errorf("exit %d, stdout %q, stderr %q", got.code, got.stdout, got.stderr)
	}
}

func TestUnplannedChangesOffTheReleaseBranchFailOnlyWhenStrict(t *testing.T) {
	r := pending(t)
	commitPlan(t, r, []string{"a"}, nil)
	got := checkRepo(t, r)
	if got.code != 0 || !strings.Contains(got.stdout, "info:\n  [changed-not-planned] b:") {
		t.Errorf("exit %d, stdout %q, stderr %q", got.code, got.stdout, got.stderr)
	}
	got = checkRepo(t, r, "--strict")
	if got.code != 1 || !strings.Contains(got.stdout, "error:\n  [changed-not-planned] b:") {
		t.Errorf("strict: exit %d, stdout %q, stderr %q", got.code, got.stdout, got.stderr)
	}
}

func TestReleaseChecksRunOnlyOnTheReleaseBranchOrWithReleaseFlag(t *testing.T) {
	r := pending(t)
	r.Write("a/late.go", "package a\n")
	r.Commit("fix: late change", "a")
	if got := checkRepo(t, r); got.code != 0 || got.stdout != "ok\n" {
		t.Errorf("off the branch, no plan: exit %d, stdout %q, stderr %q", got.code, got.stdout, got.stderr)
	}
	got := checkRepo(t, r, "--release")
	if got.code != 1 || got.stdout != "error:\n  [plan-invalid] no release plan: .toleo/release.yaml not found\n" {
		t.Errorf("--release, no plan: exit %d, stdout %q, stderr %q", got.code, got.stdout, got.stderr)
	}
	onReleaseBranch(r)
	if again := checkRepo(t, r); again != got {
		t.Errorf("on the branch: %+v, want %+v", again, got)
	}
}

func TestPlanThatDisagreesWithTheWorkspaceIsInvalid(t *testing.T) {
	r := pending(t)
	r.Write(planfile.FileName, "version: 2\nreleases:\n  - path: gone\n    module: example.com/gone\n    version: v1.0.0\n    level: 0\n    tree: x\n    reason: changed\nskipped:\n  - path: a\n    reason: later\n  - path: b\n    reason: later\n")
	r.Commit("chore: release", planfile.FileName)
	onReleaseBranch(r)
	got := checkRepo(t, r)
	want := "error:\n" +
		"  [plan-invalid] unsupported version 2: want 1\n" +
		"  [plan-invalid] releases[0] gone: not a workspace module\n"
	if got.code != 1 || got.stdout != want {
		t.Errorf("exit %d, stdout %q, stderr %q", got.code, got.stdout, got.stderr)
	}
}

func TestPlanThatDoesNotParseIsInvalidAndComparedWithNothing(t *testing.T) {
	r := pending(t)
	r.Write(planfile.FileName, "version: 1\nunknown: true\n")
	r.Commit("chore: release", planfile.FileName)
	onReleaseBranch(r)
	got := checkRepo(t, r)
	if got.code != 1 || strings.Count(got.stdout, "[") != 1 || !strings.Contains(got.stdout, "[plan-invalid] parse .toleo/release.yaml:") {
		t.Errorf("exit %d, stdout %q, stderr %q", got.code, got.stdout, got.stderr)
	}
}

func TestReleaseJSONOutputMatchesTheSchema(t *testing.T) {
	r := pending(t)
	r.Write(planfile.FileName, "version: 1\nreleases:\n  - path: a\n    module: example.com/a\n    previous: v0.1.0\n    version: v0.2.0\n    level: 0\n    tree: \"0000000000000000000000000000000000000000\"\n    reason: changed\n")
	r.Commit("chore: release", planfile.FileName)
	onReleaseBranch(r)
	got := checkRepo(t, r, "--json")
	if got.code != 1 {
		t.Fatalf("exit %d, stderr %q", got.code, got.stderr)
	}
	golden(t, "release-findings.json", got.stdout)
}

// releaseContext returns the context of a release-branch run over the clean
// files plus a plan releasing a, with g as its git.
func releaseContext(t *testing.T, g git.Git) *Context {
	t.Helper()
	dir := newRepo(t, with(clean, map[string]string{
		planfile.FileName: "version: 1\nreleases:\n  - path: a\n    module: example.com/a\n    version: v0.1.0\n    level: 0\n    tree: t\n    reason: changed\n",
	}))
	fsys := os.DirFS(dir)
	cfg, err := config.Load(fsys)
	if err != nil {
		t.Fatal(err)
	}
	ws, err := workspace.Load(fsys, cfg)
	if err != nil {
		t.Fatal(err)
	}
	return &Context{FS: fsys, Config: cfg, Workspace: ws, Git: g, Branch: cfg.Release.Branch, Release: true}
}

func TestReleaseChecksFailWhenGitCannotAnswer(t *testing.T) {
	boom := errors.New("boom")
	empty := gittest.NewFake()
	tagless := gittest.NewFake()
	tagless.AddCommit("chore: start", "", "a/go.mod", "b/go.mod")
	tagless.FailNext("Tags", boom)
	tests := []struct {
		name  string
		check func(*Context) ([]Finding, error)
		g     git.Git
		text  string
	}{
		{"HEAD that does not resolve", changedNotPlanned, empty, "unknown revision"},
		{"history that cannot be collected", changedNotPlanned, tagless, "boom"},
		{"tree that cannot be read", treeDrift, empty, "unknown revision"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := tt.check(releaseContext(t, tt.g)); err == nil || !strings.Contains(err.Error(), tt.text) {
				t.Errorf("err = %v, want it to mention %q", err, tt.text)
			}
		})
	}
}

func TestReleaseCheckFailureFailsTheRun(t *testing.T) {
	g := gittest.NewFake()
	g.SetCurrentBranch(config.DefaultReleaseBranch)
	dir := newRepo(t, with(clean, map[string]string{
		planfile.FileName: "version: 1\nreleases: []\n",
	}))
	got := execute(t, Deps{Git: func(string) git.Git { return g }}, &spec.Env{WorkDir: dir})
	if got.code != 1 || !strings.Contains(got.stderr, "changed-not-planned: unknown revision") {
		t.Errorf("exit %d, stdout %q, stderr %q", got.code, got.stdout, got.stderr)
	}
}

// commitVersion writes a plan releasing the module in dir, "a" or "b", at version and
// commits it.
func commitVersion(t *testing.T, r *gittest.Repo, dir, version string) {
	t.Helper()
	var b bytes.Buffer
	if err := planfile.Write(&b, planfile.File{Version: planfile.SchemaVersion, Releases: []planfile.Release{{
		Path:     dir,
		Module:   "example.com/" + dir,
		Previous: "v0.1.0",
		Version:  version,
		Level:    map[string]int{"b": 1}[dir],
		Tree:     r.Run("rev-parse", "HEAD:"+dir),
		Reason:   planfile.ReasonChanged,
	}}}); err != nil {
		t.Fatal(err)
	}
	r.Write(planfile.FileName, b.String())
	r.Commit("chore: release", planfile.FileName)
}

func TestAStablePlanMustReleaseOrSkipAModuleOnABeta(t *testing.T) {
	r := pending(t)
	r.Tag("a/v0.2.0-beta.1")
	commitVersion(t, r, "b", "v0.1.1")
	got := checkRepo(t, r, "--release")
	want := "[changed-not-planned] a: is on a beta (v0.2.0-beta.1) but is neither released nor skipped by .toleo/release.yaml\n"
	if got.code != 1 || !strings.Contains(got.stdout, want) {
		t.Errorf("exit %d, stdout %q, stderr %q", got.code, got.stdout, got.stderr)
	}
}

func TestABetaPlanOwesNothingToAPromotion(t *testing.T) {
	for _, dir := range []string{"a", "b"} {
		t.Run("releasing "+dir, func(t *testing.T) {
			r := pending(t)
			r.Tag("a/v0.2.0-beta.1")
			commitVersion(t, r, dir, "v0.2.0-beta.1")
			if got := checkRepo(t, r, "--release"); got.code != 0 || got.stdout != "ok\n" {
				t.Errorf("exit %d, stdout %q, stderr %q", got.code, got.stdout, got.stderr)
			}
		})
	}
}
