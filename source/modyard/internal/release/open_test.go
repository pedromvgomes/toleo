package release

import (
	"bytes"
	"errors"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/vipengele/modyard/internal/git/gittest"
	"github.com/vipengele/modyard/internal/github"
	"github.com/vipengele/modyard/internal/github/githubtest"
	"github.com/vipengele/modyard/internal/output"
	"github.com/vipengele/modyard/internal/prompt"
)

// openFixture returns a Fake on main, level with origin/main, whose libs/a has a feature
// since every module was tagged, and the OpenDeps of a release of it.
func openFixture() (*gittest.Fake, *githubtest.Fake, OpenDeps) {
	g := tagged()
	g.AddCommit("feat: add x", "", "libs/a/x.go")
	g.SetBranch("origin/main", "HEAD")
	gh := githubtest.NewFake()
	d := OpenDeps{
		Deps:    deps(workspaceFiles(), g, scripted(prompt.ScriptedAnswers{Yes: true}), &writes{}),
		Changes: func() []Change { return []Change{{File: "libs/a/CHANGELOG.md"}, {File: "libs/b/go.mod"}} },
		GitHub:  gh,
		Effects: output.Real{},
	}
	return g, gh, d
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
	if got.Base != "main" || got.Branch != "modyard/release" || got.Message != subject || len(got.Releases) != 3 {
		t.Errorf("Opened = %+v", got)
	}
	if want := []string{"origin"}; !reflect.DeepEqual(g.Fetches, want) {
		t.Errorf("Fetches = %v", g.Fetches)
	}
	if len(g.ResetBranches) != 1 || g.ResetBranches[0].Name != "modyard/release" {
		t.Errorf("ResetBranches = %v", g.ResetBranches)
	}
	if len(g.MadeCommits) != 1 || g.MadeCommits[0].Message != subject ||
		!reflect.DeepEqual(g.MadeCommits[0].Paths, []string{"libs/a/CHANGELOG.md", "libs/b/go.mod"}) {
		t.Errorf("MadeCommits = %+v", g.MadeCommits)
	}
	if want := []gittest.PushedBranch{{Remote: "origin", Branch: "modyard/release", Force: true}}; !reflect.DeepEqual(g.PushedBranches, want) {
		t.Errorf("PushedBranches = %v", g.PushedBranches)
	}
	if b, _ := g.CurrentBranch(); b != "main" {
		t.Errorf("branch after Open = %q", b)
	}
	prs := gh.PRs()
	if len(prs) != 1 || prs[0].Head != "modyard/release" || prs[0].Base != "main" || prs[0].Title != subject || prs[0].Body != PRBody(got.Result) {
		t.Fatalf("PRs = %+v", prs)
	}
	want := &PullRequest{Number: 1, URL: prs[0].URL, Title: subject, Body: prs[0].Body, Created: true}
	if !reflect.DeepEqual(got.PullRequest, want) {
		t.Errorf("PullRequest = %+v, want %+v", got.PullRequest, want)
	}
}

func TestOpenUpdatesThePullRequestAlreadyOpen(t *testing.T) {
	g, gh, d := openFixture()
	if _, err := gh.CreatePR("modyard/release", "main", "old", "old body"); err != nil {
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
			if _, err := gh.CreatePR("modyard/release", "main", "old", "old body"); err != nil {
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
		action := "would open a pull request from modyard/release into main\n"
		if existing {
			action = "would update pull request #1\n"
		}
		want := "would reset branch modyard/release to main\n" +
			"would commit \"chore(release): libs/a@v0.2.0, libs/b@v0.1.1, libs/c@v0.1.1\" on modyard/release\n" +
			"would force-push modyard/release to origin\n" + action
		if printed.String() != want {
			t.Errorf("printed %q, want %q", printed.String(), want)
		}
		pr := got.PullRequest
		if pr == nil || pr.Body != PRBody(got.Result) || pr.Created == existing || (pr.URL != "") != existing {
			t.Errorf("existing %v: PullRequest = %+v", existing, pr)
		}
	}
}

func TestOpenWithNothingToReleaseOpensNothingAndSwitchesBack(t *testing.T) {
	g := tagged()
	g.SetBranch("origin/main", "HEAD")
	gh := githubtest.NewFake()
	got, err := Open(OpenDeps{Deps: deps(workspaceFiles(), g, scripted(prompt.ScriptedAnswers{Yes: true}), &writes{}),
		GitHub: gh, Effects: output.Real{}}, OpenOptions{})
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
		{"no configuration", func(_ *gittest.Fake, d *OpenDeps, _ *OpenOptions) { d.FS = fstest.MapFS{} }, StepConfig, ".modyard.yaml"},
		{"unknown default branch", func(g *gittest.Fake, _ *OpenDeps, _ *OpenOptions) { g.SetDefaultBranch("") }, StepBase,
			"pass --base, or run `git remote set-head origin --auto`"},
		{"another branch checked out", func(g *gittest.Fake, _ *OpenDeps, _ *OpenOptions) { g.SetCurrentBranch("feature") }, StepBase,
			"feature is checked out: switch to the base branch main, or pass --base feature"},
		{"ahead", func(g *gittest.Fake, _ *OpenDeps, _ *OpenOptions) { g.SetBranch("origin/main", "libs/a/v0.1.0") }, StepBase,
			"main has commits origin/main does not: push them before releasing"},
		{"release branch is the base", func(g *gittest.Fake, d *OpenDeps, _ *OpenOptions) {
			fsys := workspaceFiles()
			fsys[".modyard.yaml"] = &fstest.MapFile{Data: []byte(modyardYAML + "release:\n  branch: main\n")}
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

func TestOpenFailsAtTheGitHubCallThatFails(t *testing.T) {
	for _, tc := range []struct {
		method   string
		existing bool
	}{{"FindOpenPR", false}, {"CreatePR", false}, {"UpdatePR", true}} {
		g, gh, d := openFixture()
		if tc.existing {
			if _, err := gh.CreatePR("modyard/release", "main", "old", "old body"); err != nil {
				t.Fatal(err)
			}
		}
		gh.Fail(tc.method, github.ErrUnauthorized)
		_, err := Open(d, OpenOptions{})
		if !errors.Is(err, github.ErrUnauthorized) || stepOf(err) != StepGitHub {
			t.Errorf("failing %s: err = %v", tc.method, err)
		}
		if !reflect.DeepEqual(g.Switches, []string{"main"}) {
			t.Errorf("failing %s: switches %v", tc.method, g.Switches)
		}
	}
}
