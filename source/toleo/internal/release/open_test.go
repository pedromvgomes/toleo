package release

import (
	"bytes"
	"errors"
	"github.com/pedromvgomes/toleo/internal/forge"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/pedromvgomes/toleo/internal/forge/forgetest"
	"github.com/pedromvgomes/toleo/internal/git"
	"github.com/pedromvgomes/toleo/internal/git/gittest"
	"github.com/pedromvgomes/toleo/internal/github"
	"github.com/pedromvgomes/toleo/internal/output"
	"github.com/pedromvgomes/toleo/internal/prompt"
)

// openFixture returns a Fake on main, level with origin/main, whose libs/a has a feature
// since every module was tagged, and the OpenDeps of a release of it.
func openFixture() (*gittest.Fake, *forgetest.Fake, OpenDeps) {
	g := tagged()
	g.AddCommit("feat: add x", "", "libs/a/x.go")
	g.SetBranch("origin/main", "HEAD")
	gh := forgetest.NewFake()
	d := OpenDeps{
		Deps:    deps(workspaceFiles(), g, scripted(prompt.ScriptedAnswers{Yes: true}), &writes{}),
		Changes: func() []Change { return []Change{{File: "libs/a/CHANGELOG.md"}, {File: "libs/b/go.mod"}} },
		Forge:   client(gh),
		Effects: output.Real{},
	}
	return g, gh, d
}

// client returns an OpenDeps.Forge that returns gh.
func client(gh forge.Forge) func() (forge.Forge, error) {
	return func() (forge.Forge, error) { return gh, nil }
}

func stepOf(err error) string {
	var e *Error
	if errors.As(err, &e) {
		return e.Step
	}
	return ""
}

func TestOpenCommitsPushesAndOpensThePullRequest(t *testing.T) {
	g, gh, d := openFixture()
	got, err := Open(d, OpenOptions{})
	if err != nil {
		t.Fatal(err)
	}
	subject := "chore(release): libs/a@v0.2.0, libs/b@v0.1.1, libs/c@v0.1.1"
	if got.Base != "main" || got.Branch != "toleo/release" || got.Message != subject || len(got.Releases) != 3 {
		t.Errorf("Opened = %+v", got)
	}
	if want := []string{"origin"}; !reflect.DeepEqual(g.Fetches, want) {
		t.Errorf("Fetches = %v", g.Fetches)
	}
	if len(g.ResetBranches) != 1 || g.ResetBranches[0].Name != "toleo/release" {
		t.Errorf("ResetBranches = %v", g.ResetBranches)
	}
	if len(g.MadeCommits) != 1 || g.MadeCommits[0].Message != subject ||
		!reflect.DeepEqual(g.MadeCommits[0].Paths, []string{"libs/a/CHANGELOG.md", "libs/b/go.mod"}) {
		t.Errorf("MadeCommits = %+v", g.MadeCommits)
	}
	if want := []gittest.PushedBranch{{Remote: "origin", Branch: "toleo/release", Force: true}}; !reflect.DeepEqual(g.PushedBranches, want) {
		t.Errorf("PushedBranches = %v", g.PushedBranches)
	}
	if b, _ := g.CurrentBranch(); b != "main" {
		t.Errorf("branch after Open = %q", b)
	}
	prs := gh.PRs()
	if len(prs) != 1 || prs[0].Head != "toleo/release" || prs[0].Base != "main" || prs[0].Title != subject || prs[0].Body != PRBody(got.Result) {
		t.Fatalf("PRs = %+v", prs)
	}
	want := &PullRequest{Number: 1, URL: prs[0].URL, Title: subject, Body: prs[0].Body, Created: true}
	if !reflect.DeepEqual(got.PullRequest, want) {
		t.Errorf("PullRequest = %+v, want %+v", got.PullRequest, want)
	}
}

func TestOpenUpdatesThePullRequestAlreadyOpen(t *testing.T) {
	g, gh, d := openFixture()
	if _, err := gh.CreatePR("toleo/release", "main", "old", "old body"); err != nil {
		t.Fatal(err)
	}
	got, err := Open(d, OpenOptions{})
	if err != nil {
		t.Fatal(err)
	}
	prs := gh.PRs()
	if len(prs) != 1 || prs[0].Title != got.Message || len(gh.CallsTo("UpdatePR")) != 1 {
		t.Fatalf("PRs = %+v, calls %v", prs, gh.Calls())
	}
	if pr := got.PullRequest; pr.Created || pr.Number != 1 || pr.URL != prs[0].URL {
		t.Errorf("PullRequest = %+v", pr)
	}
	if len(g.PushedBranches) != 1 {
		t.Errorf("PushedBranches = %v", g.PushedBranches)
	}
}

func TestOpenOnAnotherBaseComparesWithThatBranch(t *testing.T) {
	g, gh, d := openFixture()
	g.SetCurrentBranch("next")
	g.SetBranch("next", "HEAD")
	g.SetBranch("origin/next", "HEAD")
	got, err := Open(d, OpenOptions{Base: "next"})
	if err != nil || got.Base != "next" {
		t.Fatalf("Open = %+v, %v", got, err)
	}
	if prs := gh.PRs(); len(prs) != 1 || prs[0].Base != "next" {
		t.Errorf("PRs = %+v", prs)
	}
	if !reflect.DeepEqual(g.Switches, []string{"next"}) {
		t.Errorf("Switches = %v", g.Switches)
	}
}

func TestOpenInADryRunChangesNoBranchRemoteOrPullRequest(t *testing.T) {
	for _, existing := range []bool{false, true} {
		g, gh, d := openFixture()
		if existing {
			if _, err := gh.CreatePR("toleo/release", "main", "old", "old body"); err != nil {
				t.Fatal(err)
			}
		}
		var printed bytes.Buffer
		d.Effects = output.NewDryRun(&printed)
		before := len(gh.Calls())
		got, err := Open(d, OpenOptions{})
		if err != nil {
			t.Fatal(err)
		}
		if len(g.ResetBranches)+len(g.Switches)+len(g.MadeCommits)+len(g.PushedBranches) != 0 {
			t.Errorf("dry run changed the repository: %+v", g)
		}
		if calls := gh.Calls()[before:]; len(calls) != 1 || calls[0].Method != "FindOpenPR" {
			t.Errorf("dry run calls = %v", calls)
		}
		action := "would open a pull request from toleo/release into main\n"
		if existing {
			action = "would update pull request #1\n"
		}
		want := "would reset branch toleo/release to main\n" +
			"would commit \"chore(release): libs/a@v0.2.0, libs/b@v0.1.1, libs/c@v0.1.1\" on toleo/release\n" +
			"would force-push toleo/release to origin\n" + action
		if printed.String() != want {
			t.Errorf("printed %q, want %q", printed.String(), want)
		}
		pr := got.PullRequest
		if pr == nil || pr.Body != PRBody(got.Result) || pr.Created == existing || (pr.URL != "") != existing {
			t.Errorf("existing %v: PullRequest = %+v", existing, pr)
		}
	}
}

func TestOpenPublishesNothingOfAPrivateFileAChangelogLinksTo(t *testing.T) {
	const secret = "private-token"
	private := filepath.Join(t.TempDir(), "private")
	if err := os.WriteFile(private, []byte(secret+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	r := releaseRepo(t)
	linkTo(t, r, "libs/a/CHANGELOG.md", private)
	r.Commit("feat: link the changelog", ".")
	r.AddBareRemote(Remote)
	r.Run("push", "-q", Remote, "main")
	head := r.Run("rev-parse", "HEAD")

	gh := forgetest.NewFake()
	w := newTestWriter(r, nil, nil, output.Real{})
	_, err := Open(OpenDeps{
		Deps: Deps{FS: os.DirFS(r.Path()), Git: r.Git(), Prompter: scripted(prompt.ScriptedAnswers{Yes: true}),
			Now: func() time.Time { return now }, Write: w.Write},
		Changes: w.Changes, Forge: client(gh), Effects: output.Real{},
	}, OpenOptions{Base: "main"})
	if stepOf(err) != StepWrite || !strings.Contains(err.Error(), "libs/a/CHANGELOG.md is a symbolic link") {
		t.Fatalf("err = %v (step %q), want the link refused", err, stepOf(err))
	}
	if strings.Contains(err.Error(), secret) || strings.Contains(err.Error(), private) {
		t.Errorf("err = %v, want neither the target nor its content", err)
	}
	if got := r.Run("rev-parse", "toleo/release"); got != head {
		t.Errorf("toleo/release = %s, want no commit on top of %s", got, head)
	}
	if got := r.Run("ls-remote", "--heads", Remote, "toleo/release"); got != "" {
		t.Errorf("pushed %s", got)
	}
	if len(gh.PRs()) != 0 {
		t.Errorf("PRs = %+v, want none", gh.PRs())
	}
	assertLink(t, r, "libs/a/CHANGELOG.md", private)
	assertUntouched(t, r)
}

func TestOpenWithNothingToReleaseOpensNothingAndSwitchesBack(t *testing.T) {
	g := tagged()
	g.SetBranch("origin/main", "HEAD")
	gh := forgetest.NewFake()
	got, err := Open(OpenDeps{Deps: deps(workspaceFiles(), g, scripted(prompt.ScriptedAnswers{Yes: true}), &writes{}),
		Forge: client(gh), Effects: output.Real{}}, OpenOptions{})
	if err != nil || got.PullRequest != nil || got.Message != "" || len(got.Releases) != 0 {
		t.Fatalf("Open = %+v, %v", got, err)
	}
	if len(g.MadeCommits)+len(g.PushedBranches)+len(gh.Calls()) != 0 || !reflect.DeepEqual(g.Switches, []string{"main"}) {
		t.Errorf("commits %v, pushes %v, calls %v, switches %v", g.MadeCommits, g.PushedBranches, gh.Calls(), g.Switches)
	}
}

func TestOpenRefusesABaseItCannotReleaseFrom(t *testing.T) {
	tests := []struct {
		name  string
		setup func(g *gittest.Fake, d *OpenDeps, o *OpenOptions)
		step  string
		msg   string
	}{
		{"dirty", func(g *gittest.Fake, _ *OpenDeps, _ *OpenOptions) { g.SetClean(false) }, StepDirty, "uncommitted changes"},
		{"no configuration", func(_ *gittest.Fake, d *OpenDeps, _ *OpenOptions) { d.FS = fstest.MapFS{} }, StepConfig, ".toleo.yaml"},
		{"unknown default branch", func(g *gittest.Fake, _ *OpenDeps, _ *OpenOptions) { g.SetDefaultBranch("") }, StepBase,
			"pass --base, or run `git remote set-head origin --auto`"},
		{"another branch checked out", func(g *gittest.Fake, _ *OpenDeps, _ *OpenOptions) { g.SetCurrentBranch("feature") }, StepBase,
			"feature is checked out: switch to the base branch main, or pass --base feature"},
		{"ahead", func(g *gittest.Fake, _ *OpenDeps, _ *OpenOptions) { g.SetBranch("origin/main", "libs/a/v0.1.0") }, StepBase,
			"main has commits origin/main does not: push them before releasing"},
		{"release branch is the base", func(g *gittest.Fake, d *OpenDeps, _ *OpenOptions) {
			fsys := workspaceFiles()
			fsys[".toleo.yaml"] = &fstest.MapFile{Data: []byte(toleoYAML + "release:\n  branch: main\n")}
			d.FS = fsys
		}, StepBase, "the release branch main is the base branch"},
	}
	for _, tt := range tests {
		g, gh, d := openFixture()
		var o OpenOptions
		tt.setup(g, &d, &o)
		_, err := Open(d, o)
		if stepOf(err) != tt.step || !strings.Contains(err.Error(), tt.msg) {
			t.Errorf("%s: err = %v (step %q), want step %q with %q", tt.name, err, stepOf(err), tt.step, tt.msg)
		}
		if len(g.ResetBranches)+len(g.Switches)+len(gh.Calls()) != 0 {
			t.Errorf("%s: changed something: resets %v, switches %v, calls %v", tt.name, g.ResetBranches, g.Switches, gh.Calls())
		}
	}
}

// failingAncestry is a Git whose IsAncestor fails when its ancestor is HEAD.
type failingAncestry struct{ *gittest.Fake }

func (f failingAncestry) IsAncestor(ancestor, rev string) (bool, error) {
	if ancestor == "HEAD" {
		return false, errors.New("boom")
	}
	return f.Fake.IsAncestor(ancestor, rev)
}

// behindRemote is a Git whose HEAD lacks every commit of the remote-tracking branch.
type behindRemote struct{ *gittest.Fake }

func (f behindRemote) IsAncestor(ancestor, rev string) (bool, error) {
	return ancestor == "HEAD", nil
}

func TestOpenFailsAtTheGitStepThatFails(t *testing.T) {
	boom := errors.New("boom")
	for _, method := range []string{"StatusClean", "DefaultBranch", "CurrentBranch", "Fetch", "IsAncestor",
		"ResetBranch", "ResolveRev", "Commit", "Push"} {
		g, gh, d := openFixture()
		g.FailNext(method, boom)
		_, err := Open(d, OpenOptions{})
		want := StepGit
		if method == "DefaultBranch" {
			want = StepBase
		}
		if !errors.Is(err, boom) || stepOf(err) != want {
			t.Errorf("failing %s: err = %v (step %q)", method, err, stepOf(err))
		}
		if len(gh.CallsTo("CreatePR")) != 0 {
			t.Errorf("failing %s: opened a pull request", method)
		}
		if switched := len(g.Switches) == 1; switched != (len(g.ResetBranches) == 1) {
			t.Errorf("failing %s: resets %v, switches %v", method, g.ResetBranches, g.Switches)
		}
	}

	g, _, d := openFixture()
	d.Git = failingAncestry{g}
	if _, err := Open(d, OpenOptions{}); stepOf(err) != StepGit || !strings.Contains(err.Error(), "boom") {
		t.Errorf("failing the second ancestry check: err = %v", err)
	}
}

func TestOpenReportsAFailureToSwitchBack(t *testing.T) {
	g, gh, d := openFixture()
	g.FailNext("Switch", errors.New("boom"))
	_, err := Open(d, OpenOptions{})
	if stepOf(err) != StepGit || !strings.Contains(err.Error(), "boom") || len(gh.PRs()) != 1 {
		t.Errorf("err = %v, PRs %v", err, gh.PRs())
	}
}

func TestCheckBaseReturnsNoBaseWhenItCannotReleaseFrom(t *testing.T) {
	boom := errors.New("boom")
	tests := []struct {
		name  string
		setup func(g *gittest.Fake) git.Git
		step  string
	}{
		{"default branch fails", func(g *gittest.Fake) git.Git { g.FailNext("DefaultBranch", boom); return g }, StepBase},
		{"unknown default branch", func(g *gittest.Fake) git.Git { g.SetDefaultBranch(""); return g }, StepBase},
		{"current branch fails", func(g *gittest.Fake) git.Git { g.FailNext("CurrentBranch", boom); return g }, StepGit},
		{"another branch checked out", func(g *gittest.Fake) git.Git { g.SetCurrentBranch("feature"); return g }, StepBase},
		{"fetch fails", func(g *gittest.Fake) git.Git { g.FailNext("Fetch", boom); return g }, StepGit},
		{"first ancestry check fails", func(g *gittest.Fake) git.Git { g.FailNext("IsAncestor", boom); return g }, StepGit},
		{"behind", func(g *gittest.Fake) git.Git { return behindRemote{g} }, StepBase},
		{"second ancestry check fails", func(g *gittest.Fake) git.Git { return failingAncestry{g} }, StepGit},
		{"ahead", func(g *gittest.Fake) git.Git { g.SetBranch("origin/main", "libs/a/v0.1.0"); return g }, StepBase},
	}
	for _, tt := range tests {
		g, _, _ := openFixture()
		base, err := checkBase(tt.setup(g), "")
		if base != "" || stepOf(err) != tt.step {
			t.Errorf("%s: checkBase = %q, %v (step %q); want \"\" and step %q", tt.name, base, err, stepOf(err), tt.step)
		}
	}
	g, _, _ := openFixture()
	if base, err := checkBase(g, ""); base != "main" || err != nil {
		t.Errorf("checkBase = %q, %v; want main", base, err)
	}
}

func TestOpenMakesTheGitHubClientAfterItsChecksAndBeforeChangingAnyBranch(t *testing.T) {
	g, _, d := openFixture()
	d.Forge = func() (forge.Forge, error) { return nil, github.ErrNoToken }
	_, err := Open(d, OpenOptions{})
	if !errors.Is(err, github.ErrNoToken) || stepOf(err) != StepGitHub {
		t.Errorf("err = %v (step %q)", err, stepOf(err))
	}
	if n := len(g.ResetBranches) + len(g.Switches) + len(g.MadeCommits) + len(g.PushedBranches); n != 0 {
		t.Errorf("resets %v, switches %v, commits %v, pushes %v", g.ResetBranches, g.Switches, g.MadeCommits, g.PushedBranches)
	}

	g, _, d = openFixture()
	g.SetClean(false)
	d.Forge = func() (forge.Forge, error) {
		t.Error("made a client for a dirty tree")
		return nil, github.ErrNoToken
	}
	if _, err := Open(d, OpenOptions{}); stepOf(err) != StepDirty {
		t.Errorf("dirty tree: err = %v (step %q)", err, stepOf(err))
	}
}

func TestOpenFailsAtTheGitHubCallThatFails(t *testing.T) {
	for _, tc := range []struct {
		method   string
		existing bool
	}{{"FindOpenPR", false}, {"CreatePR", false}, {"UpdatePR", true}} {
		g, gh, d := openFixture()
		if tc.existing {
			if _, err := gh.CreatePR("toleo/release", "main", "old", "old body"); err != nil {
				t.Fatal(err)
			}
		}
		gh.Fail(tc.method, forge.ErrUnauthorized)
		_, err := Open(d, OpenOptions{})
		if !errors.Is(err, forge.ErrUnauthorized) || stepOf(err) != StepGitHub {
			t.Errorf("failing %s: err = %v", tc.method, err)
		}
		if !reflect.DeepEqual(g.Switches, []string{"main"}) {
			t.Errorf("failing %s: switches %v", tc.method, g.Switches)
		}
	}
}

func TestOpenChecksTheForcedModulesBeforeResettingTheReleaseBranch(t *testing.T) {
	g, _, d := openFixture()
	_, err := Open(d, OpenOptions{Options: Options{Force: []string{"libs/nope"}}})
	if stepOf(err) != StepForce {
		t.Errorf("err = %v (step %q), want a force error", err, stepOf(err))
	}
	if n := len(g.ResetBranches) + len(g.Switches); n != 0 {
		t.Errorf("resets %v, switches %v: the release branch was touched", g.ResetBranches, g.Switches)
	}
}

func TestOpenReportsAnUnloadableWorkspaceBeforeResettingTheReleaseBranchWhenModulesAreForced(t *testing.T) {
	g, _, d := openFixture()
	delete(d.FS.(fstest.MapFS), "libs/a/go.mod")
	_, err := Open(d, OpenOptions{Options: Options{Force: []string{"libs/a"}}})
	if stepOf(err) != StepWorkspace {
		t.Errorf("err = %v (step %q), want a workspace error", err, stepOf(err))
	}
	if n := len(g.ResetBranches) + len(g.Switches); n != 0 {
		t.Errorf("resets %v, switches %v: the release branch was touched", g.ResetBranches, g.Switches)
	}
}

func TestOpenReportsAWorkspaceThatCannotBeReleasedBeforeResettingTheReleaseBranchWhenModulesAreForced(t *testing.T) {
	g, _, d := openFixture()
	d.FS.(fstest.MapFS)[".toleo.yaml"] = &fstest.MapFile{Data: []byte(strings.Replace(toleoYAML, "path: libs/d\n    language: go\n    tag_prefix: libs/d/\n", "path: libs/d\n    language: go\n    tag_prefix: libs/d/\n    bump_on: [libs/b]\n", 1))}
	_, err := Open(d, OpenOptions{Options: Options{Force: []string{"libs/a"}}})
	if stepOf(err) != StepWorkspace {
		t.Errorf("err = %v (step %q), want a workspace error", err, stepOf(err))
	}
	if n := len(g.ResetBranches) + len(g.Switches); n != 0 {
		t.Errorf("resets %v, switches %v: the release branch was touched", g.ResetBranches, g.Switches)
	}
}

func TestOpenReportsAWorkspaceThatCannotBeReleasedBeforeResettingTheReleaseBranchWithoutForce(t *testing.T) {
	g, _, d := openFixture()
	d.FS.(fstest.MapFS)[".toleo.yaml"] = &fstest.MapFile{Data: []byte(strings.Replace(toleoYAML, "path: libs/d\n    language: go\n    tag_prefix: libs/d/\n", "path: libs/d\n    language: go\n    tag_prefix: libs/d/\n    bump_on: [libs/b]\n", 1))}
	_, err := Open(d, OpenOptions{})
	if stepOf(err) != StepWorkspace {
		t.Errorf("err = %v (step %q), want a workspace error", err, stepOf(err))
	}
	if n := len(g.ResetBranches) + len(g.Switches); n != 0 {
		t.Errorf("resets %v, switches %v: the release branch was touched", g.ResetBranches, g.Switches)
	}
}

func TestAnUnknownDefaultBranchNamesNoBranch(t *testing.T) {
	g := gittest.NewFake()
	g.SetDefaultBranch("")
	if got, err := defaultBranch(g, ""); got != "" || stepOf(err) != StepBase {
		t.Errorf("defaultBranch = %q, %v, want no branch and step %s", got, err, StepBase)
	}
}
