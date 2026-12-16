package publish

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/pedromvgomes/toleo/internal/forge"
	"github.com/pedromvgomes/toleo/internal/forge/forgetest"
	"github.com/pedromvgomes/toleo/internal/git"
	"github.com/pedromvgomes/toleo/internal/git/gittest"
	"github.com/pedromvgomes/toleo/internal/modrewrite"
	"github.com/pedromvgomes/toleo/internal/output"
)

// cleanupWork is a go.work holding the versioned replaces of the fixture's two planned
// versions.
const cleanupWork = "go 1.22\n\nuse (\n\t./libs/a\n\t./services/b\n)\n\n" +
	"replace (\n\texample.com/a v0.2.0 => ./libs/a\n\texample.com/b v0.1.1 => ./services/b\n)\n"

// mergingForge is a forge fake whose pull request from [CleanupBranch] has as its head the
// commit head reports, as a forge reads it from the pushed branch. A merge runs merged with
// that commit.
type mergingForge struct {
	*forgetest.Fake
	head   func() string
	merged func(sha string)
}

func (m mergingForge) MergePR(number int, headSHA, method string) (*forge.PR, error) {
	m.SetHead(CleanupBranch, m.head())
	pr, err := m.Fake.MergePR(number, headSHA, method)
	if err == nil && m.merged != nil {
		m.merged(headSHA)
	}
	return pr, err
}

// cleanupFixture is the command fixture with go.work tracked on main and pushed to origin.
type cleanupFixture struct {
	fixture
	// run is the git runner the command uses, f.repo's unless a test replaces it.
	runner git.Runner
	// moved makes the forge report a head other than the pushed commit.
	moved bool
}

func newCleanupFixture(t *testing.T, tags ...string) *cleanupFixture {
	t.Helper()
	f := newFixture(t, nil)
	f.repo.Write("go.work", cleanupWork)
	f.repo.Commit("chore: add go.work", "go.work")
	f.repo.Run("push", "-q", "origin", "main")
	for _, tag := range tags {
		f.repo.Run("tag", tag, f.merged)
	}
	return &cleanupFixture{fixture: f, runner: f.repo.Runner()}
}

// remoteRef returns the commit ref names in origin, or "" when origin lacks it.
func (f *cleanupFixture) remoteRef(ref string) string {
	out, err := f.repo.Runner()(f.remote, "rev-parse", "--verify", "--quiet", ref+"^{commit}")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// remoteWork returns the go.work on origin's main.
func (f *cleanupFixture) remoteWork(t *testing.T) string {
	t.Helper()
	out, err := f.repo.Runner()(f.remote, "show", "main:go.work")
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func (f *cleanupFixture) cleanup(t *testing.T, args ...string) cmdResult {
	t.Helper()
	gh := mergingForge{Fake: f.gh,
		head: func() string {
			if f.moved {
				return "0000000000000000000000000000000000000001"
			}
			return f.remoteRef("refs/heads/" + CleanupBranch)
		},
		merged: func(sha string) {
			if _, err := f.repo.Runner()(f.remote, "update-ref", "refs/heads/main", sha); err != nil {
				t.Fatal(err)
			}
		},
	}
	d := CommandDeps{Run: f.runner, Forge: func(string, git.Runner, func(string) string) (forge.Forge, error) { return gh, nil }}
	return execute(t, d, f.repo.Path(), nil, append([]string{"--cleanup"}, args...)...)
}

// wantBackOnMain fails unless main is checked out and the working tree is clean.
func (f *cleanupFixture) wantBackOnMain(t *testing.T) {
	t.Helper()
	if b := f.repo.Run("branch", "--show-current"); b != "main" {
		t.Errorf("checked out %q, want main", b)
	}
	if st := f.repo.Run("status", "--porcelain"); st != "" {
		t.Errorf("working tree is not clean: %q", st)
	}
}

func TestCleanupRestoresGoWorkWhenTheCommitFails(t *testing.T) {
	f := newCleanupFixture(t, "libs/a/v0.2.0", "services/b/v0.1.1")
	run := f.runner
	f.runner = func(dir string, args ...string) ([]byte, error) {
		if len(args) > 0 && args[0] == "commit" {
			return nil, errors.New("boom")
		}
		return run(dir, args...)
	}
	got := f.cleanup(t, "--json")
	if got.code == 0 || !strings.Contains(got.stdout, "boom") {
		t.Fatalf("run = %+v, want the commit failure", got)
	}
	f.wantBackOnMain(t)
}

func TestCleanupRestoresGoWorkWhenTheWriteFails(t *testing.T) {
	c := newFakeCleanup(t, cleanupWork)
	c.deps.Dir = filepath.Join(c.repo.dir, "missing")
	_, err := c.run()
	if err == nil || !strings.Contains(err.Error(), "go.work") {
		t.Fatalf("Cleanup error = %v, want the write failure", err)
	}
	if len(c.repo.Restores) != 1 {
		t.Errorf("Restores = %+v, want one", c.repo.Restores)
	}
	if b, _ := c.repo.CurrentBranch(); b != "main" {
		t.Errorf("checked out %q, want main", b)
	}
}

func TestCleanupRestoreFailureJoinsTheCommitFailure(t *testing.T) {
	c := newFakeCleanup(t, cleanupWork)
	c.repo.FailNext("Commit", errors.New("commit boom"))
	c.repo.FailNext("Restore", errors.New("restore boom"))
	_, err := c.run()
	if err == nil || !strings.Contains(err.Error(), "commit boom") || !strings.Contains(err.Error(), "restore boom") {
		t.Errorf("Cleanup error = %v, want both failures", err)
	}
	if len(c.repo.Restores) != 0 {
		t.Errorf("Restores = %+v", c.repo.Restores)
	}
}

func TestCleanupRemovesTheReplacesOfTaggedVersionsAndMerges(t *testing.T) {
	f := newCleanupFixture(t, "libs/a/v0.2.0", "services/b/v0.1.1")
	got := f.cleanup(t, "--json")
	if got.code != 0 {
		t.Fatalf("run = %+v", got)
	}
	for _, want := range []string{`"branch": "toleo/cleanup"`, `"example.com/a v0.2.0 =\u003e ./libs/a"`,
		`"example.com/b v0.1.1 =\u003e ./services/b"`, `"merged": true`, `"number": 1`} {
		if !strings.Contains(got.stdout, want) {
			t.Errorf("stdout lacks %s:\n%s", want, got.stdout)
		}
	}
	if w := f.remoteWork(t); strings.Contains(w, "=>") || !strings.Contains(w, "./services/b") {
		t.Errorf("origin's go.work = %q, want the uses without the replaces", w)
	}
	prs := f.gh.PRs()
	if len(prs) != 1 || prs[0].Title != CleanupTitle || prs[0].Head != CleanupBranch || prs[0].Base != "main" {
		t.Errorf("pull requests = %+v", prs)
	}
	merges := f.gh.CallsTo("MergePR")
	if len(merges) != 1 || merges[0].Args[1] != f.remoteRef("refs/heads/"+CleanupBranch) || merges[0].Args[2] != "squash" {
		t.Errorf("MergePR calls = %+v, want one squash merge of the pushed commit", merges)
	}
	f.wantBackOnMain(t)
}

func TestCleanupPrintsWhatItRemovedAndWhichPullRequestItMerged(t *testing.T) {
	f := newCleanupFixture(t, "libs/a/v0.2.0", "services/b/v0.1.1")
	got := f.cleanup(t)
	want := "removed the go.work replace example.com/a v0.2.0 => ./libs/a\n" +
		"removed the go.work replace example.com/b v0.1.1 => ./services/b\n" +
		"merged pull request #1: https://github.com/fake/repo/pull/1\n"
	if got.code != 0 || got.stdout != want {
		t.Errorf("run = %+v, want %q", got, want)
	}
}

func TestCleanupSecondRunFindsNothingToRemove(t *testing.T) {
	f := newCleanupFixture(t, "libs/a/v0.2.0", "services/b/v0.1.1")
	if got := f.cleanup(t); got.code != 0 {
		t.Fatalf("first run = %+v", got)
	}
	calls := len(f.gh.Calls())
	got := f.cleanup(t)
	if got.code != 0 || got.stdout != "no go.work replaces to remove\n" {
		t.Errorf("second run = %+v", got)
	}
	if n := len(f.gh.Calls()); n != calls {
		t.Errorf("forge calls grew from %d to %d, want none on the second run", calls, n)
	}
}

func TestCleanupMergesWhenAKeptReplaceHasAlignedSpacing(t *testing.T) {
	f := newCleanupFixture(t, "libs/a/v0.2.0")
	f.repo.Write("go.work", "go 1.22\n\nuse (\n\t./libs/a\n\t./services/b\n)\n\n"+
		"replace (\n\texample.com/a v0.2.0 => ./libs/a\n\texample.com/b   v0.1.1 => ./services/b\n)\n")
	f.repo.Commit("chore: align go.work", "go.work")
	f.repo.Run("push", "-q", "origin", "main")
	got := f.cleanup(t, "--json")
	if got.code != 0 || !strings.Contains(got.stdout, `"merged": true`) {
		t.Fatalf("run = %+v, want the cleanup merged", got)
	}
	if w := f.remoteWork(t); strings.Contains(w, "example.com/a v0.2.0") || !strings.Contains(w, "example.com/b v0.1.1 => ./services/b") {
		t.Errorf("origin's go.work = %q, want b's replace alone", w)
	}
}

func TestCleanupMergesWhenADroppedReplaceHasATrailingComment(t *testing.T) {
	f := newCleanupFixture(t, "libs/a/v0.2.0")
	f.repo.Write("go.work", strings.Replace(cleanupWork, "example.com/a v0.2.0 => ./libs/a", "example.com/a v0.2.0 => ./libs/a // local", 1))
	f.repo.Commit("chore: comment go.work", "go.work")
	f.repo.Run("push", "-q", "origin", "main")
	got := f.cleanup(t, "--json")
	if got.code != 0 || !strings.Contains(got.stdout, `"merged": true`) {
		t.Fatalf("run = %+v, want the cleanup merged", got)
	}
	if w := f.remoteWork(t); strings.Contains(w, "example.com/a v0.2.0") {
		t.Errorf("origin's go.work = %q, want a's replace removed", w)
	}
}

func TestDroppedReadsLinesAsTheGoWorkParserDoes(t *testing.T) {
	drop := []modrewrite.WorkReplace{
		{Path: "example.com/a", Version: "v0.2.0", Dir: "libs/my a"},
		{Path: "example.com/c", Version: "v0.3.0", Dir: "libs/c"},
	}
	for line, want := range map[string]bool{
		`example.com/a v0.2.0 => "./libs/my a"`:         true,
		`replace example.com/a v0.2.0 => "./libs/my a"`: true,
		`example.com/a v0.2.0 => "./libs/my a" // x`:    true,
		`example.com/a v0.2.0 => ./libs/my a`:           false,
		`example.com/a v0.2.0 => ./libs/other`:          false,
		`example.com/a v0.2.0 -> ./libs/a`:              false,
		`example.com/a v0.2.0 =>`:                       false,
		`example.com/c v0.3.0 => ./libs/c`:              true,
	} {
		if got := dropped(line, drop); got != want {
			t.Errorf("dropped(%q) = %v, want %v", line, got, want)
		}
	}
}

func TestCleanupLeavesTheReplaceOfAnUntaggedVersion(t *testing.T) {
	f := newCleanupFixture(t, "libs/a/v0.2.0")
	got := f.cleanup(t, "--json")
	if got.code != 0 || strings.Contains(got.stdout, "example.com/b") {
		t.Fatalf("run = %+v, want only a's replace removed", got)
	}
	w := f.remoteWork(t)
	if strings.Contains(w, "example.com/a v0.2.0") || !strings.Contains(w, "example.com/b v0.1.1 => ./services/b") {
		t.Errorf("origin's go.work = %q, want b's replace alone", w)
	}
}

func TestCleanupLeavesAReplaceThatPointsElsewhere(t *testing.T) {
	f := newCleanupFixture(t, "libs/a/v0.2.0")
	work := strings.Replace(cleanupWork, "example.com/a v0.2.0 => ./libs/a", "example.com/a v0.2.0 => ../patched-a", 1)
	f.repo.Write("go.work", work)
	f.repo.Commit("chore: patch a", "go.work")
	f.repo.Run("push", "-q", "origin", "main")
	got := f.cleanup(t, "--json")
	if got.code != 0 || !strings.Contains(got.stdout, `"removed": []`) {
		t.Fatalf("run = %+v, want nothing removed", got)
	}
	if w := f.remoteWork(t); w != work {
		t.Errorf("origin's go.work = %q, want it unchanged", w)
	}
}

func TestCleanupWithNothingToRemoveChangesNothing(t *testing.T) {
	f := newCleanupFixture(t)
	got := f.cleanup(t, "--json")
	if got.code != 0 || !strings.Contains(got.stdout, `"branch": ""`) || !strings.Contains(got.stdout, `"removed": []`) ||
		strings.Contains(got.stdout, "pull_request") {
		t.Errorf("run = %+v, want an empty cleanup", got)
	}
	if f.remoteRef("refs/heads/"+CleanupBranch) != "" || len(f.gh.Calls()) != 0 {
		t.Errorf("origin has %s or the forge was called: %+v", CleanupBranch, f.gh.Calls())
	}
	if out := f.repo.Run("branch", "--list", CleanupBranch); out != "" {
		t.Errorf("local branches = %q, want no %s", out, CleanupBranch)
	}
}

func TestCleanupOfAnUntrackedGoWorkChangesNothing(t *testing.T) {
	f := newFixture(t, nil)
	f.repo.Run("tag", "libs/a/v0.2.0", f.merged)
	f.repo.Write("go.work", cleanupWork)
	c := &cleanupFixture{fixture: f, runner: f.repo.Runner()}
	got := c.cleanup(t)
	if got.code != 0 || got.stdout != "no go.work replaces to remove\n" {
		t.Errorf("run = %+v", got)
	}
	if len(f.gh.Calls()) != 0 || c.remoteRef("refs/heads/"+CleanupBranch) != "" {
		t.Errorf("forge calls %+v, or a branch was pushed", f.gh.Calls())
	}
}

func TestCleanupUpdatesTheOpenPullRequest(t *testing.T) {
	f := newCleanupFixture(t, "libs/a/v0.2.0", "services/b/v0.1.1")
	if _, err := f.gh.CreatePR(CleanupBranch, "main", "old", "old"); err != nil {
		t.Fatal(err)
	}
	if got := f.cleanup(t); got.code != 0 {
		t.Fatalf("run = %+v", got)
	}
	prs := f.gh.PRs()
	if len(prs) != 1 || prs[0].Title != CleanupTitle || !strings.Contains(prs[0].Body, "example.com/a v0.2.0") {
		t.Errorf("pull requests = %+v, want the one open pull request updated", prs)
	}
	if n := len(f.gh.CallsTo("UpdatePR")); n != 1 {
		t.Errorf("UpdatePR calls = %d, want 1", n)
	}
}

func TestCleanupRerunAfterAFailedPullRequestConverges(t *testing.T) {
	f := newCleanupFixture(t, "libs/a/v0.2.0", "services/b/v0.1.1")
	f.gh.Fail("CreatePR", errors.New("service unavailable"))
	got := f.cleanup(t)
	if got.code == 0 || !strings.Contains(got.stderr, "service unavailable") {
		t.Fatalf("failing run = %+v", got)
	}
	if f.remoteRef("refs/heads/"+CleanupBranch) == "" {
		t.Fatal("the branch was not pushed before the pull request failed")
	}
	f.wantBackOnMain(t)

	f.gh.Fail("CreatePR", nil)
	if got := f.cleanup(t); got.code != 0 {
		t.Fatalf("rerun = %+v", got)
	}
	if prs := f.gh.PRs(); len(prs) != 1 || len(f.gh.CallsTo("MergePR")) != 1 {
		t.Errorf("pull requests = %+v, merges %+v; want one, merged", prs, f.gh.CallsTo("MergePR"))
	}
	if strings.Contains(f.remoteWork(t), "=>") {
		t.Error("origin's go.work still holds replaces")
	}
}

func TestCleanupForgeThatRefusesSquashLeavesThePullRequestOpen(t *testing.T) {
	f := newCleanupFixture(t, "libs/a/v0.2.0", "services/b/v0.1.1")
	f.gh.Fail("MergePR", forge.ErrNotMergeable)
	got := f.cleanup(t, "--json")
	if got.code == 0 || !strings.Contains(got.stdout, `"code": "cleanup"`) || !strings.Contains(got.stdout, "refuses to squash-merge") {
		t.Fatalf("run = %+v, want a cleanup error naming the refused squash", got)
	}
	merges := f.gh.CallsTo("MergePR")
	if len(merges) != 1 || merges[0].Args[2] != "squash" {
		t.Errorf("MergePR calls = %+v, want one squash attempt and no other method", merges)
	}
	if open, _ := f.gh.FindOpenPR(CleanupBranch, "main"); open == nil {
		t.Error("the pull request is not open")
	}

	f.gh.Fail("MergePR", nil)
	if got := f.cleanup(t); got.code != 0 {
		t.Fatalf("rerun = %+v", got)
	}
	if prs := f.gh.PRs(); len(prs) != 1 || len(f.gh.CallsTo("UpdatePR")) != 1 {
		t.Errorf("pull requests = %+v, want the open one updated and merged", prs)
	}
}

func TestCleanupRefusesAMovedHead(t *testing.T) {
	f := newCleanupFixture(t, "libs/a/v0.2.0", "services/b/v0.1.1")
	f.moved = true
	got := f.cleanup(t, "--json")
	if got.code == 0 || !strings.Contains(got.stdout, `"code": "cleanup"`) || !strings.Contains(got.stdout, "no longer the pushed commit") {
		t.Fatalf("run = %+v, want a cleanup error naming the moved head", got)
	}
	if open, _ := f.gh.FindOpenPR(CleanupBranch, "main"); open == nil || !strings.Contains(f.remoteWork(t), "=>") {
		t.Error("the pull request is not open, or origin's main changed")
	}
}

func TestCleanupGuardRefusesADiffBeyondTheExpectedRemovals(t *testing.T) {
	tests := map[string]struct {
		// tamper runs before the git command args in dir, run through run, and may
		// change them.
		tamper func(run git.Runner, dir string, args []string) []string
		want   string
	}{
		"an extra file": {
			tamper: func(run git.Runner, dir string, args []string) []string {
				if args[0] != "commit" {
					return args
				}
				if err := os.WriteFile(filepath.Join(dir, "extra.txt"), []byte("x\n"), 0o644); err != nil {
					panic(err)
				}
				if _, err := run(dir, "add", "extra.txt"); err != nil {
					panic(err)
				}
				return append(args, "extra.txt")
			},
			want: "change extra.txt, go.work, not go.work alone",
		},
		"an extra removed line": {
			tamper: func(_ git.Runner, dir string, args []string) []string {
				if args[0] == "add" {
					p := filepath.Join(dir, "go.work")
					data, _ := os.ReadFile(p)
					if err := os.WriteFile(p, []byte(strings.Replace(string(data), "\t./services/b\n", "", 1)), 0o644); err != nil {
						panic(err)
					}
				}
				return args
			},
			want: `removes \"./services/b\"`,
		},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			f := newCleanupFixture(t, "libs/a/v0.2.0", "services/b/v0.1.1")
			inner := f.runner
			f.runner = func(dir string, args ...string) ([]byte, error) {
				return inner(dir, tc.tamper(inner, dir, args)...)
			}
			got := f.cleanup(t, "--json")
			if got.code == 0 || !strings.Contains(got.stdout, `"code": "cleanup"`) || !strings.Contains(got.stdout, tc.want) ||
				!strings.Contains(got.stdout, "left open unmerged") {
				t.Fatalf("run = %+v, want the guard refusing %s", got, tc.want)
			}
			if open, _ := f.gh.FindOpenPR(CleanupBranch, "main"); open == nil || len(f.gh.CallsTo("MergePR")) != 0 {
				t.Errorf("pull request open %v, merges %+v; want it open and unmerged", open != nil, f.gh.CallsTo("MergePR"))
			}
		})
	}
}

func TestCleanupDryRunRecordsTheStepsAndChangesNothing(t *testing.T) {
	f := newCleanupFixture(t, "libs/a/v0.2.0", "services/b/v0.1.1")
	got := f.cleanup(t, "--dry-run")
	want := "would reset branch toleo/cleanup to origin/main\n" +
		"would commit \"" + CleanupTitle + "\" on toleo/cleanup\n" +
		"would force-push toleo/cleanup to origin\n" +
		"would open a pull request from toleo/cleanup into main\n" +
		"would squash-merge the pull request from toleo/cleanup into main\n"
	if got.code != 0 || got.stdout != want {
		t.Errorf("run = %+v, want %q", got, want)
	}
	if f.remoteRef("refs/heads/"+CleanupBranch) != "" || f.repo.Run("branch", "--list", CleanupBranch) != "" {
		t.Error("the cleanup branch exists")
	}
	if calls := f.gh.Calls(); len(calls) != 1 || calls[0].Method != "FindOpenPR" {
		t.Errorf("forge calls = %+v, want the lookup alone", calls)
	}
	f.wantBackOnMain(t)
}

func TestCleanupUsageErrors(t *testing.T) {
	tests := map[string][]string{
		"--plan and --cleanup exclude each other":        {"--plan"},
		"--assets and --cleanup exclude each other":      {"--assets", "dist"},
		"--finalize and --cleanup exclude each other":    {"--finalize"},
		"--cleanup and --verify-only exclude each other": {"--verify-only", "--tags", "v1.0.0"},
		"--verify and --cleanup exclude each other":      {"--verify"},
		"--tags needs --verify-only or --finalize":       {"--tags", "v1.0.0"},
		"--module needs --assets or --finalize":          {"--module", "libs/a"},
		"--build needs --verify or --verify-only":        {"--build"},
	}
	for want, args := range tests {
		t.Run(want, func(t *testing.T) {
			f := newCleanupFixture(t, "libs/a/v0.2.0")
			got := f.cleanup(t, append(args, "--json")...)
			if got.code == 0 || !strings.Contains(got.stdout, `"code": "usage"`) || !strings.Contains(got.stdout, want) {
				t.Errorf("run = %+v, want the usage error %q", got, want)
			}
			if len(f.gh.Calls()) != 0 {
				t.Errorf("forge calls = %+v, want none", f.gh.Calls())
			}
		})
	}
}

func TestCleanupCommandReportsAPlanThatCannotBeRead(t *testing.T) {
	f := newCleanupFixture(t, "libs/a/v0.2.0")
	f.repo.Write(".toleo/release.yaml", "not: [a plan")
	got := f.cleanup(t, "--json")
	if got.code == 0 || !strings.Contains(got.stdout, `"code": "plan"`) {
		t.Errorf("run = %+v, want the plan error", got)
	}
}

// fakeRepo is a gittest.Fake whose commits record the go.work written to dir, as git
// commits the working tree.
type fakeRepo struct {
	*gittest.Fake
	dir string
}

func (r fakeRepo) Commit(message string, paths []string) (string, error) {
	sha, err := r.Fake.Commit(message, paths)
	if err == nil {
		data, _ := os.ReadFile(filepath.Join(r.dir, "go.work"))
		r.SetFile(sha, "go.work", data)
	}
	return sha, err
}

// fakeCleanup is a fake repository whose origin/main tracks work, and the forge and
// result [Cleanup] runs with: the release of libs/a v0.2.0, tagged.
type fakeCleanup struct {
	repo fakeRepo
	gh   *forgetest.Fake
	deps CleanupDeps
	res  Result
	base string
}

func newFakeCleanup(t *testing.T, work string) *fakeCleanup {
	t.Helper()
	g := gittest.NewFake()
	base := g.AddCommit("chore: base", "", "go.work")
	g.SetFile(base, "go.work", []byte(work))
	g.SetBranch("origin/main", base)
	c := &fakeCleanup{repo: fakeRepo{Fake: g, dir: t.TempDir()}, gh: forgetest.NewFake(), base: base}
	gh := mergingForge{Fake: c.gh, head: func() string { sha, _ := g.ResolveRev(CleanupBranch); return sha }}
	c.deps = CleanupDeps{Git: c.repo, Forge: func() (forge.Forge, error) { return gh, nil }, Effects: output.Real{}, Dir: c.repo.dir}
	c.res = Result{Releases: []Release{{Path: "libs/a", Module: "example.com/a", Version: "v0.2.0", Tag: "libs/a/v0.2.0", Tagged: true}}}
	return c
}

func (c *fakeCleanup) run() (Cleaned, error) {
	return Cleanup(c.deps, c.res, CleanupOptions{Base: "main"})
}

func TestCleanupMergesThroughTheFakes(t *testing.T) {
	c := newFakeCleanup(t, cleanupWork)
	got, err := c.run()
	if err != nil || !got.Merged || !slices.Equal(got.Removed, []string{"example.com/a v0.2.0 => ./libs/a"}) {
		t.Fatalf("Cleanup = %+v, %v", got, err)
	}
	if b, _ := c.repo.CurrentBranch(); b != "main" {
		t.Errorf("checked out %q, want main", b)
	}
	prs := c.gh.PRs()
	wantBody := "Removes the go.work replaces of the versions whose tags exist:\n\n- `example.com/a v0.2.0 => ./libs/a`\n"
	if len(prs) != 1 || prs[0].Body != wantBody {
		t.Errorf("pull requests = %+v, want body %q", prs, wantBody)
	}
}

func TestCleanupBranchReturnsNoCommitWhenThePushFails(t *testing.T) {
	c := newFakeCleanup(t, cleanupWork)
	c.repo.FailNext("Push", errors.New("boom"))
	sha, err := cleanupBranch(c.deps, c.base, "origin/main", []byte(cleanupWork), "main")
	if err == nil || sha != "" {
		t.Errorf("cleanupBranch = %q, %v, want no commit and an error", sha, err)
	}
}

func TestCleanupReportsEachFailure(t *testing.T) {
	boom := errors.New("boom")
	tests := map[string]struct {
		setup func(c *fakeCleanup)
		want  string
	}{
		"fetch":         {func(c *fakeCleanup) { c.repo.FailNext("Fetch", boom) }, "boom"},
		"resolve base":  {func(c *fakeCleanup) { c.repo.FailNext("ResolveRev", boom) }, "boom"},
		"list the tree": {func(c *fakeCleanup) { c.repo.FailNext("ListTree", boom) }, "boom"},
		"read go.work":  {func(c *fakeCleanup) { c.repo.FailNext("ShowFile", boom) }, "boom"},
		"go.work does not parse": {func(c *fakeCleanup) {
			c.repo.SetFile(c.base, "go.work", []byte("replace (\n"))
		}, "go.work at origin/main"},
		"status":         {func(c *fakeCleanup) { c.repo.FailNext("StatusClean", boom) }, "boom"},
		"dirty":          {func(c *fakeCleanup) { c.repo.SetClean(false) }, "uncommitted changes"},
		"current branch": {func(c *fakeCleanup) { c.repo.FailNext("CurrentBranch", boom) }, "boom"},
		"forge": {func(c *fakeCleanup) {
			c.deps.Forge = func() (forge.Forge, error) { return nil, boom }
		}, "boom"},
		"reset branch": {func(c *fakeCleanup) { c.repo.FailNext("ResetBranch", boom) }, "boom"},
		"write go.work": {func(c *fakeCleanup) {
			c.deps.Dir = filepath.Join(c.repo.dir, "missing")
		}, "no such file"},
		"commit":          {func(c *fakeCleanup) { c.repo.FailNext("Commit", boom) }, "boom"},
		"push":            {func(c *fakeCleanup) { c.repo.FailNext("Push", boom) }, "boom"},
		"switch back":     {func(c *fakeCleanup) { c.repo.FailNext("Switch", boom) }, "boom"},
		"find the PR":     {func(c *fakeCleanup) { c.gh.Fail("FindOpenPR", boom) }, "boom"},
		"open the PR":     {func(c *fakeCleanup) { c.gh.Fail("CreatePR", boom) }, "boom"},
		"log":             {func(c *fakeCleanup) { c.repo.FailNext("Log", boom) }, "boom"},
		"merge":           {func(c *fakeCleanup) { c.gh.Fail("MergePR", boom) }, "boom"},
		"read pushed":     {func(c *fakeCleanup) { c.deps.Git = failPushedRead{c.repo} }, "boom"},
		"unmerged switch": {func(c *fakeCleanup) { c.repo.FailNext("Switch", boom); c.repo.FailNext("Push", boom) }, "boom"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			c := newFakeCleanup(t, cleanupWork)
			tc.setup(c)
			_, err := c.run()
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("Cleanup error = %v, want one naming %q", err, tc.want)
			}
		})
	}
}

// failPushedRead fails to read go.work at any commit but origin/main's.
type failPushedRead struct{ fakeRepo }

func (f failPushedRead) ShowFile(rev, path string) ([]byte, error) {
	if base, _ := f.ResolveRev("origin/main"); rev != base {
		return nil, errors.New("boom")
	}
	return f.fakeRepo.ShowFile(rev, path)
}

func TestCleanupRefusesADetachedHead(t *testing.T) {
	c := newFakeCleanup(t, cleanupWork)
	c.repo.FailNext("CurrentBranch", errors.New("boom"))
	_, err := c.run()
	var oe *output.Error
	if !errors.As(err, &oe) || oe.Code != CodeCleanup || !strings.Contains(oe.Message, "detached") || !strings.Contains(oe.Message, "boom") {
		t.Errorf("Cleanup error = %v, want a %q error naming the detached HEAD and the cause", err, CodeCleanup)
	}
}

func TestCleanupCheckJudgesThePushedGoWork(t *testing.T) {
	drop := []modrewrite.WorkReplace{{Path: "example.com/a", Version: "v0.2.0", Dir: "libs/a"}}
	removed, err := modrewrite.RemoveWorkReplaces([]byte(cleanupWork), drop)
	if err != nil {
		t.Fatal(err)
	}
	tests := map[string]struct {
		pushed string
		want   string
	}{
		"the expected removal": {string(removed), ""},
		"an added line":        {string(removed) + "\nuse ./c\n", `adds "use ./c"`},
		"a removed use":        {strings.Replace(string(removed), "\t./libs/a\n", "", 1), `removes "./libs/a"`},
		"another removed replace": {strings.Replace(string(removed), "\texample.com/b v0.1.1 => ./services/b\n", "", 1),
			`removes "example.com/b v0.1.1 => ./services/b"`},
		"a blank line":     {string(removed) + "\n", "not the expected removal"},
		"a truncated file": {strings.TrimSuffix(strings.TrimSpace(string(removed)), ")"), "not the expected removal"},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			g := gittest.NewFake()
			base := g.AddCommit("base", "", "go.work")
			g.SetFile(base, "go.work", []byte(cleanupWork))
			sha := g.AddCommit(CleanupTitle, "", "go.work")
			g.SetFile(sha, "go.work", []byte(tc.pushed))
			err := checkCleanup(g, base, sha, []byte(cleanupWork), drop)
			if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
				t.Errorf("checkCleanup = %v, want %q", err, tc.want)
			}
		})
	}
}

func TestCleanupCheckRefusesAPushedGoWorkThatRemovesAReplaceElsewhere(t *testing.T) {
	drop := []modrewrite.WorkReplace{{Path: "example.com/a", Version: "v0.2.0", Dir: "libs/a"}}
	before := strings.Replace(cleanupWork, "example.com/a v0.2.0 => ./libs/a", "example.com/a v0.2.0 => ../patched-a", 1)
	pushed := strings.Replace(cleanupWork, "\texample.com/a v0.2.0 => ./libs/a\n", "", 1)
	g := gittest.NewFake()
	base := g.AddCommit("base", "", "go.work")
	g.SetFile(base, "go.work", []byte(before))
	sha := g.AddCommit(CleanupTitle, "", "go.work")
	g.SetFile(sha, "go.work", []byte(pushed))
	err := checkCleanup(g, base, sha, []byte(before), drop)
	if err == nil || !strings.Contains(err.Error(), `removes "example.com/a v0.2.0 => ../patched-a"`) {
		t.Errorf("checkCleanup = %v, want a refusal naming the replace", err)
	}
}

func TestCleanupCheckRefusesMoreThanOneCommit(t *testing.T) {
	g := gittest.NewFake()
	base := g.AddCommit("base", "", "go.work")
	g.AddCommit("one", "", "go.work")
	sha := g.AddCommit("two", "", "go.work")
	err := checkCleanup(g, base, sha, []byte(cleanupWork), nil)
	if err == nil || !strings.Contains(err.Error(), "change go.work, go.work, not go.work alone") {
		t.Errorf("checkCleanup = %v", err)
	}
}
