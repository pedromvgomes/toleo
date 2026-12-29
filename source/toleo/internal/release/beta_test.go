package release

import (
	"io"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/forge/forgetest"
	"github.com/pedromvgomes/toleo/internal/git/gittest"
	"github.com/pedromvgomes/toleo/internal/plan"
	"github.com/pedromvgomes/toleo/internal/planfile"
	"github.com/pedromvgomes/toleo/internal/platform/githubactions"
	"github.com/pedromvgomes/toleo/internal/prompt"
	"github.com/pedromvgomes/toleo/internal/version"
	"github.com/pedromvgomes/toleo/internal/workspace"
)

// merge commits the release pull request of res in g and tags every release on it.
func merge(g *gittest.Fake, res Result) {
	files := []string{planfile.FileName}
	for _, r := range res.Releases {
		files = append(files, r.Dir+"/CHANGELOG.md")
	}
	g.AddCommit("chore(release): release", "", files...)
	for _, r := range res.Releases {
		g.AddTag(r.Dir+"/"+r.Version, "HEAD")
	}
}

func TestBetasCountFromTheLastStableVersionAndAPlainReleasePromotesThem(t *testing.T) {
	g := tagged()
	g.AddCommit("chore: release 1.1.0", "", "libs/a/go.mod")
	g.AddTag("libs/a/v1.1.0", "HEAD")

	for _, step := range []struct {
		commit string
		beta   bool
		want   []string
	}{
		{"feat: add x", true, []string{"libs/a@v1.2.0-beta.1/changed", "libs/b@v0.1.1-beta.1/cascade", "libs/c@v0.1.1-beta.1/cascade"}},
		{"fix: mend x", true, []string{"libs/a@v1.2.0-beta.2/changed", "libs/b@v0.1.1-beta.2/cascade", "libs/c@v0.1.1-beta.2/cascade"}},
		{"", false, []string{"libs/a@v1.2.0/promotion", "libs/b@v0.1.1/cascade", "libs/c@v0.1.1/cascade"}},
	} {
		if step.commit != "" {
			g.AddCommit(step.commit, "", "libs/a/a.go")
		}
		p := &fake{}
		res, err := Prepare(deps(workspaceFiles(), g, p, &writes{}), Options{Beta: step.beta})
		if err != nil {
			t.Fatal(err)
		}
		if got := dirs(res.Releases); !slices.Equal(got, step.want) {
			t.Fatalf("after %q: releases %v, want %v", step.commit, got, step.want)
		}
		if !step.beta {
			want := []string{"fix: mend x", "feat: add x", "promotes v1.2.0-beta.2"}
			if got := p.reasons["libs/a"]; !slices.Equal(got, want) {
				t.Errorf("reasons %q, want %q", got, want)
			}
			if err := planfile.Validate(withTrees(res.File()), mustWorkspace(t)); err != nil {
				t.Errorf("plan: %v", err)
			}
		}
		merge(g, res)
	}
}

func TestAForcedPromotionIsAPromotionWithoutAForcedReleaseNote(t *testing.T) {
	g := tagged()
	g.AddCommit("feat: add x", "", "libs/d/d.go")
	g.AddTag("libs/d/v0.2.0-beta.1", "HEAD")

	res, err := Prepare(deps(workspaceFiles(), g, &fake{}, &writes{}), Options{Force: []string{"libs/d"}})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := dirs(res.Releases), []string{"libs/d@v0.2.0/promotion"}; !slices.Equal(got, want) {
		t.Fatalf("releases %v, want %v", got, want)
	}
	if notes := res.Releases[0].Notes; !strings.Contains(notes, "- add x") || strings.Contains(notes, "Forced release") {
		t.Errorf("notes %q", notes)
	}
}

func TestAnUnchangedBetaGivenAnotherPreReleaseIsAnOverride(t *testing.T) {
	for note, force := range map[string][]string{
		"- No changes since v0.2.0-beta.1\n":                 nil,
		"- Forced release; no changes since v0.2.0-beta.1\n": {"libs/d"},
	} {
		g := tagged()
		g.AddCommit("feat: add x", "", "libs/d/d.go")
		g.AddTag("libs/d/v0.2.0-beta.1", "HEAD")

		res, err := Prepare(deps(workspaceFiles(), g, versions(map[string]string{"libs/d": "v0.2.0-rc.1"}), &writes{}), Options{Force: force})
		if err != nil {
			t.Fatal(err)
		}
		if got, want := dirs(res.Releases), []string{"libs/d@v0.2.0-rc.1/override"}; !slices.Equal(got, want) {
			t.Fatalf("force %v: releases %v, want %v", force, got, want)
		}
		if got, want := res.Releases[0].Notes, "## v0.2.0-rc.1 - 2026-12-02\n\n### Other changes\n\n"+note; got != want {
			t.Errorf("force %v: notes %q, want %q", force, got, want)
		}
	}
}

func TestAnUnchangedBetaThatJoinsAsAPreReleaseIsJoined(t *testing.T) {
	g := npmTagged()
	g.AddTag("packages/b/v1.1.1-beta.1", "HEAD")
	g.AddCommit("feat: add x", "", "packages/a/a.ts")

	res, err := Prepare(deps(npmFS(), g, versions(map[string]string{"packages/a": "v1.2.0-beta.1"}), &writes{}), Options{})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"packages/a@v1.2.0-beta.1/changed", "packages/b@v1.1.1-beta.2/joined", "packages/c@v1.1.1-beta.1/joined"}
	if got := dirs(res.Releases); !slices.Equal(got, want) {
		t.Errorf("releases %v, want %v", got, want)
	}
}

func TestNotesCoverTheCommitsOfTheirChannel(t *testing.T) {
	for name, c := range map[string]struct {
		beta    bool
		version string
		since   bool // whether the notes hold the commit the beta already released
	}{
		"beta":                    {beta: true, version: "v0.2.0-beta.2"},
		"rc typed on a plain run": {version: "v0.2.0-rc.1"},
		"promotion to stable":     {version: "v0.2.0", since: true},
	} {
		g := tagged()
		g.AddCommit("feat: add x", "", "libs/d/d.go")
		g.AddTag("libs/d/v0.2.0-beta.1", "HEAD")
		g.AddCommit("fix: mend x", "", "libs/d/d.go")

		res, err := Prepare(deps(workspaceFiles(), g, versions(map[string]string{"libs/d": c.version}), &writes{}), Options{Beta: c.beta})
		if err != nil {
			t.Fatal(err)
		}
		notes := res.Releases[0].Notes
		if !strings.Contains(notes, "- mend x") || strings.Contains(notes, "- add x") != c.since || strings.Contains(notes, "Promotes") {
			t.Errorf("%s: notes %q", name, notes)
		}
	}
}

func TestAPathMovedToANewMajorAfterABetaListsTheCommitsOfItsChannel(t *testing.T) {
	const feat, move = "feat: add x", "feat!: move to v2"
	for name, c := range map[string]struct {
		beta    bool
		version string
		reasons []string
		since   bool // whether the notes hold the commit the beta already released
	}{
		"stable":                  {version: "v2.0.0", reasons: []string{move, feat}, since: true},
		"pre-release, plain run":  {version: "v2.0.0-beta.1", reasons: []string{move, feat}},
		"pre-release, a beta run": {beta: true, version: "v2.0.0-beta.1", reasons: []string{move}},
	} {
		t.Run(name, func(t *testing.T) {
			fsys := workspaceFiles()
			fsys["libs/d/go.mod"] = &fstest.MapFile{Data: []byte("module example.com/d/v2\n\ngo 1.22\n")}
			g := tagged()
			g.AddCommit(feat, "", "libs/d/d.go")
			g.AddTag("libs/d/v0.2.0-beta.1", "HEAD")
			g.AddCommit(move, "", "libs/d/go.mod")

			p := versions(map[string]string{"libs/d": c.version})
			res, err := Prepare(deps(fsys, g, p, &writes{}), Options{Beta: c.beta})
			if err != nil {
				t.Fatal(err)
			}
			if got, want := dirs(res.Releases), []string{"libs/d@" + c.version + "/changed"}; !slices.Equal(got, want) {
				t.Fatalf("releases %v, want %v", got, want)
			}
			notes := res.Releases[0].Notes
			if !strings.Contains(notes, "- move to v2") || strings.Contains(notes, "- add x") != c.since || strings.Contains(notes, "Promotes") {
				t.Errorf("notes %q", notes)
			}
			if got := p.reasons["libs/d"]; !slices.Equal(got, c.reasons) {
				t.Errorf("reasons %q, want %q", got, c.reasons)
			}
		})
	}
}

func TestAPromotionWithNothingToListSaysWhatItPromotes(t *testing.T) {
	forced := tagged()
	forced.AddCommit("chore(release): release", "", planfile.FileName, "libs/d/CHANGELOG.md")
	forced.AddTag("libs/d/v0.1.1-beta.1", "HEAD")

	unstable := gittest.NewFake()
	unstable.AddCommit("chore(release): release", "", "libs/a/go.mod", "libs/b/go.mod", "libs/c/go.mod", "libs/d/go.mod", planfile.FileName)
	for _, p := range released[:3] {
		unstable.AddTag(p+"v0.1.0", "HEAD")
	}
	unstable.AddTag("libs/d/v0.1.0-beta.1", "HEAD")

	for want, g := range map[string]*gittest.Fake{
		"- Promotes v0.1.1-beta.1; no changes since v0.1.0\n": forced,
		"- Promotes v0.1.0-beta.1\n":                          unstable,
	} {
		res, err := Prepare(deps(workspaceFiles(), g, &fake{}, &writes{}), Options{})
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Releases) != 1 || !strings.HasSuffix(res.Releases[0].Notes, "### Other changes\n\n"+want) {
			t.Errorf("releases %+v, want notes ending %q", res.Releases, want)
		}
	}
}

func TestAPromotionKeepsTheBetaSectionsOfTheChangelog(t *testing.T) {
	r, _, gh := prRepo(t)
	got := executeWith(t, prDeps(r, gh), r.Path(), "--beta", "--no-pr", "--yes", "--json")
	if got.code != 0 {
		t.Fatalf("beta: %+v", got)
	}
	betas := report(t, got.stdout).Releases
	r.Commit("chore(release): release", ".")
	for _, rel := range betas {
		r.Tag(rel.Path + "/" + rel.Version)
	}
	beta := readFile(t, r, "libs/a/CHANGELOG.md")

	got = executeWith(t, prDeps(r, gh), r.Path(), "--no-pr", "--yes", "--json")
	if got.code != 0 {
		t.Fatalf("promotion: %+v", got)
	}
	log := readFile(t, r, "libs/a/CHANGELOG.md")
	_, section, _ := strings.Cut(beta, "## v0.2.0-beta.1 ")
	stable := strings.Index(log, "## v0.2.0 ")
	kept := strings.Index(log, "## v0.2.0-beta.1 "+section)
	if section == "" || stable < 0 || kept < stable {
		t.Errorf("changelog %q, want the v0.2.0 section above the sections of %q", log, beta)
	}
}

func TestADeselectedPromotionIsRecordedAsSkipped(t *testing.T) {
	g := tagged()
	g.AddCommit("feat: add x", "", "libs/d/d.go")
	g.AddTag("libs/d/v0.2.0-beta.1", "HEAD")
	p := &fake{selectFn: func([]string) ([]string, error) { return nil, nil }}

	res, err := Prepare(deps(workspaceFiles(), g, p, &writes{}), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if want := []planfile.Skip{{Path: "libs/d", Reason: DefaultSkipReason}}; !reflect.DeepEqual(res.Skipped, want) || len(res.Releases) != 0 {
		t.Errorf("skipped %v releases %v", res.Skipped, res.Releases)
	}
}

func TestABetaWithNothingSinceTheLastOneReleasesNothing(t *testing.T) {
	g := tagged()
	g.AddCommit("feat: add x", "", "libs/d/d.go")
	g.AddTag("libs/d/v0.2.0-beta.1", "HEAD")
	p := &fake{}

	res, err := Prepare(deps(workspaceFiles(), g, p, &writes{}), Options{Beta: true})
	if err != nil || len(res.Releases) != 0 || len(p.asked) != 0 {
		t.Errorf("releases %v, asked %v, error %v", res.Releases, p.asked, err)
	}
}

func TestEveryModuleOfABetaRunIsSuggestedABeta(t *testing.T) {
	// a changes and migrates, which pulls b, c and d in; d is forced as well.
	g := tagged()
	g.AddCommit("feat!: drop the old api", "", "libs/a/a.go")
	res, err := Prepare(deps(migratingFiles(), g, versions(map[string]string{"libs/a": "v2.0.0-beta.1"}), &writes{}),
		Options{Beta: true, Force: []string{"libs/d"}})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"libs/a@v2.0.0-beta.1/changed", "libs/b@v0.1.1-beta.1/cascade", "libs/d@v0.1.1-beta.1/cascade", "libs/c@v0.1.1-beta.1/cascade"}
	if got := dirs(res.Releases); !slices.Equal(got, want) {
		t.Errorf("releases %v, want %v", got, want)
	}

	res, err = Prepare(deps(workspaceFiles(), tagged(), &fake{}, &writes{}), Options{Beta: true, Force: []string{"libs/d"}})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := dirs(res.Releases), []string{"libs/d@v0.1.1-beta.1/override"}; !slices.Equal(got, want) {
		t.Errorf("releases %v, want %v", got, want)
	}

	npm := npmTagged()
	npm.AddCommit("feat: add x", "", "packages/a/a.ts")
	res, err = Prepare(deps(npmFS(), npm, &fake{}, &writes{}), Options{Beta: true})
	if err != nil {
		t.Fatal(err)
	}
	want = []string{"packages/a@v1.2.0-beta.1/changed", "packages/b@v1.1.1-beta.1/joined", "packages/c@v1.1.1-beta.1/joined"}
	if got := dirs(res.Releases); !slices.Equal(got, want) {
		t.Errorf("releases %v, want %v", got, want)
	}
}

func TestAStableVersionInABetaRunIsRefusedAsUsage(t *testing.T) {
	g := tagged()
	g.AddCommit("feat: add x", "", "libs/a/a.go")
	w := &writes{}

	_, err := Prepare(deps(workspaceFiles(), g, versions(map[string]string{"libs/a": "v0.2.0"}), w), Options{Beta: true})
	if stepOf(err) != CodeUsage || len(w.calls) != 0 {
		t.Errorf("error %v, writes %d", err, len(w.calls))
	}
}

func TestABetaTheShipWorkflowCannotTakeIsRefusedBeforeAnyQuestion(t *testing.T) {
	fsys := workspaceFiles()
	fsys[githubactions.ShipPath] = &fstest.MapFile{Data: []byte(shipContract2)}
	g := tagged()
	g.AddCommit("feat: add x", "", "libs/a/a.go")
	p := &fake{}

	_, err := Prepare(deps(fsys, g, p, &writes{}), Options{Beta: true})
	if stepOf(err) != StepShipContract || len(p.asked) != 0 {
		t.Errorf("error %v, asked %v", err, p.asked)
	}
}

func TestReleaseBetaIsRefusedFromABaseOtherThanTheDefaultBranch(t *testing.T) {
	for _, args := range [][]string{{"--no-pr"}, {}} {
		r, _, gh := prRepo(t)
		got := executeWith(t, prDeps(r, gh), r.Path(), append([]string{"--beta", "--base", "old", "--yes", "--json"}, args...)...)
		if got.code == 0 || errorCode(t, got.stdout) != CodeUsage {
			t.Errorf("%v: %+v", args, got)
		}
		assertClean(t, r)
		if len(gh.PRs()) != 0 {
			t.Errorf("%v: pull requests %+v", args, gh.PRs())
		}
	}
}

func TestReleaseBetaFromTheDefaultBranchWritesBetas(t *testing.T) {
	r, _, gh := prRepo(t)
	got := executeWith(t, prDeps(r, gh), r.Path(), "--beta", "--base", "main", "--no-pr", "--yes", "--json")
	if got.code != 0 {
		t.Fatalf("%+v", got)
	}
	if rel := report(t, got.stdout).Releases[0]; rel.Version != "v0.2.0-beta.1" {
		t.Errorf("release %+v", rel)
	}
}

func TestReleaseBetaWithTheDefaultBranchAsBaseOpensAPullRequest(t *testing.T) {
	r, _, gh := prRepo(t)
	got := executeWith(t, prDeps(r, gh), r.Path(), "--beta", "--base", "main", "--yes", "--json")
	if got.code != 0 {
		t.Fatalf("%+v", got)
	}
	if rep := report(t, got.stdout); rep.Base != "main" || rep.Releases[0].Version != "v0.2.0-beta.1" || len(gh.PRs()) != 1 {
		t.Errorf("report %+v, pull requests %+v", rep, gh.PRs())
	}
}

func TestReleaseBetaNeedsAKnownDefaultBranch(t *testing.T) {
	for _, args := range [][]string{{"--no-pr"}, {"--no-pr", "--base", "main"}, {"--base", "main"}} {
		r := commandRepo(t)
		got := executeIn(t, r.Path(), append([]string{"--beta", "--yes", "--json"}, args...)...)
		if got.code == 0 || errorCode(t, got.stdout) != StepBase ||
			!strings.Contains(got.stdout, "run `git remote set-head origin --auto`") || strings.Contains(got.stdout, "--base") {
			t.Errorf("%v: %+v", args, got)
		}
		assertClean(t, r)
	}
}

func TestReleaseBetaInPlaceIsRefusedOnABranchOtherThanTheDefaultBranch(t *testing.T) {
	for _, args := range [][]string{nil, {"--base", "main"}} {
		r, _, gh := prRepo(t)
		r.Run("checkout", "-q", "-b", "side")
		got := executeWith(t, prDeps(r, gh), r.Path(), append([]string{"--beta", "--no-pr", "--yes", "--json"}, args...)...)
		if got.code == 0 || errorCode(t, got.stdout) != CodeUsage ||
			!strings.Contains(got.stdout, "default branch main only, but side is checked out") {
			t.Errorf("%v: %+v", args, got)
		}
		assertClean(t, r)
	}
}

func TestReleaseBetaInPlaceNeedsACheckedOutBranch(t *testing.T) {
	r, _, gh := prRepo(t)
	r.Run("checkout", "-q", "--detach")
	got := executeWith(t, prDeps(r, gh), r.Path(), "--beta", "--no-pr", "--yes", "--json")
	if got.code == 0 || errorCode(t, got.stdout) != StepGit {
		t.Errorf("%+v", got)
	}
	assertClean(t, r)
}

func TestReleaseStableInPlaceIsWrittenOnAnyBranch(t *testing.T) {
	r, _, gh := prRepo(t)
	r.Run("checkout", "-q", "-b", "side")
	got := executeWith(t, prDeps(r, gh), r.Path(), "--no-pr", "--yes", "--json")
	if got.code != 0 {
		t.Fatalf("%+v", got)
	}
	if rel := report(t, got.stdout).Releases[0]; rel.Version != "v0.2.0" {
		t.Errorf("release %+v", rel)
	}
}

func mustWorkspace(t *testing.T) *workspace.Workspace {
	t.Helper()
	fsys := workspaceFiles()
	cfg, err := config.Load(fsys)
	if err != nil {
		t.Fatal(err)
	}
	ws, err := loadWorkspace(fsys, cfg)
	if err != nil {
		t.Fatal(err)
	}
	return ws
}

func TestABetaDecisionOnAStableVersionReleasesNothing(t *testing.T) {
	d := newDecider(deps(workspaceFiles(), tagged(), versions(map[string]string{"libs/d": "v0.2.0"}), &writes{}),
		config.Config{}, mustWorkspace(t))
	d.beta = true
	pm := plan.Module{Dir: "libs/d", Current: "v0.1.0", Target: "v0.1.1", Changed: true}
	_, ok, err := d.decide(pm, nil)
	if ok || stepOf(err) != CodeUsage {
		t.Errorf("decide = %v, %v, want false and step %s", ok, err, CodeUsage)
	}
	if v, err := d.confirmVersion(pm, d.ws.Module(pm.Dir), "v0.1.1-beta.1", nil); v != "" || stepOf(err) != CodeUsage {
		t.Errorf("confirmVersion = %q, %v, want no version and step %s", v, err, CodeUsage)
	}
}

// takenOnSide is prRepo with libs/a/v0.2.0-beta.1 tagged on a branch that main does not contain.
func takenOnSide(t *testing.T) (*gittest.Repo, *forgetest.Fake) {
	t.Helper()
	r, _, gh := prRepo(t)
	r.Run("checkout", "-q", "-b", "side")
	r.Write("libs/a/side.go", "package a\n")
	r.Commit("fix: mend the side", "libs/a")
	r.Tag("libs/a/v0.2.0-beta.1")
	r.Run("checkout", "-q", "main")
	return r, gh
}

func TestABetaSkipsAVersionTaggedOnAnotherBranch(t *testing.T) {
	for _, args := range [][]string{nil, {"--bump", "libs/a=minor"}} {
		r, gh := takenOnSide(t)
		got := executeWith(t, prDeps(r, gh), r.Path(), append([]string{"--beta", "--no-pr", "--yes", "--json"}, args...)...)
		if got.code != 0 {
			t.Fatalf("%v: %+v", args, got)
		}
		if rel := report(t, got.stdout).Releases[0]; rel.Version != "v0.2.0-beta.2" || rel.Previous != "v0.1.0" {
			t.Errorf("%v: release %+v, want v0.2.0-beta.2 after v0.1.0", args, rel)
		}
	}
}

func TestATypedVersionTaggedOnAnotherBranchIsRefused(t *testing.T) {
	r, gh := takenOnSide(t)
	got := executeWith(t, prDeps(r, gh), r.Path(), "--beta", "--no-pr", "--yes", "--json", "--bump", "libs/a=v0.2.0-beta.1")
	if got.code == 0 || errorCode(t, got.stdout) != StepVersion ||
		!strings.Contains(got.stdout, "libs/a/v0.2.0-beta.1 is already tagged: pass --bump libs/a=") {
		t.Errorf("%+v", got)
	}
	assertClean(t, r)
}

func TestATakenAnswerAtThePromptIsAskedAgainAndKeepsTheEarlierAnswers(t *testing.T) {
	g := tagged()
	g.AddCommit("feat!: drop the old api", "", "libs/a/a.go", "libs/d/d.go")
	g.AddTag("libs/d/v2.0.0", "HEAD")
	p := prompt.NewInteractive(strings.NewReader(strings.Join([]string{
		"0",                      // the preselected modules
		"v0.3.0", "edited for a", // libs/a
		"", "", // libs/b
		"v2.0.0", "v0.4.0", "edited for d", // libs/d
		"", "", // libs/c
	}, "\n")+"\n"), io.Discard, true)

	res, err := Prepare(deps(workspaceFiles(), g, p, &writes{}), Options{})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, rel := range res.Releases {
		got[rel.Dir] = rel.Version + " " + rel.Notes
	}
	if got["libs/a"] != "v0.3.0 edited for a" || got["libs/d"] != "v0.4.0 edited for d" {
		t.Errorf("releases %q", got)
	}
}

func TestATakenPreReleaseInitialVersionIsSkipped(t *testing.T) {
	d := newDecider(deps(workspaceFiles(), tagged(), &fake{}, &writes{}), config.Config{}, mustWorkspace(t))
	pm := plan.Module{Dir: "libs/a", Target: "v0.1.0-rc.1", Next: "v0.1.0-rc.2", Taken: []string{"v0.1.0-rc.1"}, Changed: true}
	if v, err := d.suggest(pm, d.ws.Module(pm.Dir), nil, false); err != nil || v != "v0.1.0-rc.2" {
		t.Errorf("suggest = %q, %v, want v0.1.0-rc.2", v, err)
	}
}

func TestATakenVersionIsRefusedBeforeItsMigration(t *testing.T) {
	g := tagged()
	g.AddCommit("feat!: drop the old api", "", "libs/a/a.go")
	// A path without a /v2 suffix takes no v2 tag as its release, and the name is taken all the same.
	g.AddTag("libs/a/v2.0.0", "HEAD")
	p := versions(map[string]string{"libs/a": "v2.0.0"})
	w := &writes{}

	_, err := Prepare(deps(migratingFiles(), g, p, w), Options{})
	if stepOf(err) != StepVersion || len(w.calls) != 0 || slices.ContainsFunc(p.asked, func(q string) bool { return strings.HasPrefix(q, "confirm") }) {
		t.Errorf("error %v, writes %d, asked %v", err, len(w.calls), p.asked)
	}
}

func TestADecisionThatCannotTakeItsVersionReleasesNothing(t *testing.T) {
	d := newDecider(deps(workspaceFiles(), tagged(), &fake{}, &writes{}), config.Config{}, mustWorkspace(t))
	pm := plan.Module{Dir: "libs/d", Current: "v0.1.0", Target: "v0.1.1", Taken: []string{"v0.1.0", "v0.1.1"}, Bump: version.Patch, Changed: true}
	_, ok, err := d.decide(pm, nil)
	if ok || stepOf(err) != StepVersion {
		t.Errorf("decide = %v, %v, want false and step %s", ok, err, StepVersion)
	}
	if v, err := d.confirmVersion(pm, d.ws.Module(pm.Dir), "v0.1.1", nil); v != "" || stepOf(err) != StepVersion {
		t.Errorf("confirmVersion = %q, %v, want no version and step %s", v, err, StepVersion)
	}
}
