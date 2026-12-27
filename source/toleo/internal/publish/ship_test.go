package publish

import (
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/pedromvgomes/toleo/internal/forge"
	"github.com/pedromvgomes/toleo/internal/git/gittest"
	"github.com/pedromvgomes/toleo/internal/planfile"
	"github.com/pedromvgomes/toleo/internal/platform/githubactions"
)

const betaTag = "services/b/v0.1.1-beta.1"

// betaFixture is [newFixture] with services/b releasing a pre-release, and a
// commit after the release commit holding the ship workflow content at path.
func betaFixture(t *testing.T, path, content string) fixture {
	t.Helper()
	f := newFixture(t, func(p *planfile.File) { p.Releases[1].Version = "v0.1.1-beta.1" })
	f.ship(path, content)
	return f
}

func (f fixture) ship(path, content string) {
	f.repo.Write(path, content)
	f.repo.Commit("ci: ship", path)
}

func (f fixture) refused(t *testing.T, args ...string) {
	t.Helper()
	got := f.run(t, append(args, "--json")...)
	if got.code == 0 || !strings.Contains(got.stdout, `"code": "ship-contract"`) || !strings.Contains(got.stdout, "services/b v0.1.1-beta.1") {
		t.Errorf("%v = %+v", args, got)
	}
}

func (f fixture) succeeds(t *testing.T, args ...string) {
	t.Helper()
	if got := f.run(t, args...); got.code != 0 {
		t.Errorf("%v = %+v", args, got)
	}
}

func TestPublishRefusesAPendingPreReleaseUntilTheShipWorkflowNamesContract3(t *testing.T) {
	f := betaFixture(t, githubactions.ShipPath, "# toleo-scaffold-contract: 2\n")
	assets := t.TempDir()
	for _, args := range [][]string{{}, {"--plan"}, {"--assets", assets}, {"--dry-run"}, {"--assets", assets, "--dry-run"}} {
		f.refused(t, args...)
	}
	if f.repo.Run("tag", "-l", betaTag, "libs/a/v0.2.0") != "" || len(f.gh.Calls()) != 0 {
		t.Errorf("tags %q, calls %+v", f.repo.Run("tag", "-l"), f.gh.Calls())
	}

	// The workflow is read at HEAD, so a commit after the release commit fixes it.
	f.ship(githubactions.ShipPath, "# toleo-scaffold-contract: 3\n")
	f.succeeds(t)
	if at := f.remoteTag(betaTag); at != f.merged {
		t.Errorf("%s is at %q, want %s", betaTag, at, f.merged)
	}
}

func TestPublishModuleIsRefusedOnlyForItsOwnPreRelease(t *testing.T) {
	f := betaFixture(t, githubactions.ShipPath, "name: mine\n")
	assets := t.TempDir()
	f.succeeds(t, "--assets", assets, "--module", "libs/a")
	f.refused(t, "--assets", assets, "--module", "services/b")
}

// contract2 is [betaFixture] with a ship workflow that names contract 2 and the
// tags given at the release commit, pushed to origin.
func contract2(t *testing.T, tags ...string) fixture {
	t.Helper()
	f := betaFixture(t, githubactions.ShipPath, "# toleo-scaffold-contract: 2\n")
	f.tag(t, tags...)
	return f
}

func (f fixture) tag(t *testing.T, tags ...string) {
	t.Helper()
	for _, tag := range tags {
		f.repo.Run("tag", tag, f.merged)
		f.repo.Run("push", "-q", "origin", tag)
	}
}

func TestPublishPlanAndAssetsRefuseATaggedUnfinishedPreRelease(t *testing.T) {
	for name, draft := range map[string]bool{"missing release": false, "draft release": true} {
		t.Run(name, func(t *testing.T) {
			f := contract2(t, betaTag)
			staged := 0
			if draft {
				if _, err := f.gh.StageRelease(betaTag, f.merged, "b", "notes", forge.Marks{}); err != nil {
					t.Fatal(err)
				}
				staged = 1
			}
			// The assets directory does not exist: the refusal comes before it is read.
			assets := filepath.Join(t.TempDir(), "absent")
			for _, args := range [][]string{{"--plan"}, {"--assets", assets}, {"--assets", assets, "--dry-run"}} {
				f.refused(t, args...)
			}
			if f.repo.Run("tag", "-l", "libs/a/v0.2.0") != "" || len(f.gh.CallsTo("StageRelease")) != staged ||
				len(f.gh.CallsTo("AttachAsset")) != 0 || len(f.gh.CallsTo("PublishRelease")) != 0 {
				t.Errorf("tags %q, calls %+v", f.repo.Run("tag", "-l"), f.gh.Calls())
			}
		})
	}
}

func TestPublishPlanRefusesATaggedUnfinishedOlderLine(t *testing.T) {
	f := newFixture(t, nil)
	f.ship(githubactions.ShipPath, "# toleo-scaffold-contract: 2\n")
	f.tag(t, "services/b/v0.1.1", "services/b/v2.0.0")
	got := f.run(t, "--plan", "--json")
	if got.code == 0 || !strings.Contains(got.stdout, `"code": "ship-contract"`) || !strings.Contains(got.stdout, "services/b v0.1.1") {
		t.Errorf("--plan = %+v", got)
	}
}

func TestPublishDoesNotRefuseAPublishedPreRelease(t *testing.T) {
	f := contract2(t, betaTag)
	if _, err := f.gh.PublishRelease(betaTag, f.merged, "b", "notes", forge.Marks{}); err != nil {
		t.Fatal(err)
	}
	f.succeeds(t, "--plan")
	f.succeeds(t, "--assets", t.TempDir())
}

func TestPublishDoesNotRefuseAnUnfinishedNewestStableVersion(t *testing.T) {
	f := newFixture(t, nil)
	f.ship(githubactions.ShipPath, "# toleo-scaffold-contract: 2\n")
	f.tag(t, "libs/a/v0.2.0", "services/b/v0.1.1")
	f.succeeds(t, "--plan")
	f.succeeds(t, "--assets", t.TempDir())
}

func TestPublishModuleIsRefusedOnlyForItsOwnUnfinishedPreRelease(t *testing.T) {
	f := contract2(t, "libs/a/v0.2.0", betaTag)
	assets := t.TempDir()
	f.succeeds(t, "--assets", assets, "--module", "libs/a")
	f.refused(t, "--assets", assets, "--module", "services/b")
}

func TestPublishBareAndFinalizeFinishATaggedPreRelease(t *testing.T) {
	for _, args := range [][]string{nil, {"--finalize"}} {
		f := contract2(t, "libs/a/v0.2.0", betaTag)
		f.succeeds(t, args...)
		if rel, err := f.gh.FindRelease(betaTag); err != nil || !rel.Final {
			t.Errorf("%v: release of %s = %+v, %v", args, betaTag, rel, err)
		}
	}
}

func TestPublishRefusesAPendingPreReleaseWhenGitHubCannotBeReached(t *testing.T) {
	f := contract2(t, "libs/a/v0.2.0")
	f.gh.Fail("FindRelease", errors.New("service unavailable"))
	f.refused(t, "--plan")
	f.refused(t, "--assets", t.TempDir())
}

func TestPublishPlanListsATaggedPreReleaseWhenTheShipWorkflowNamesContract3(t *testing.T) {
	f := betaFixture(t, githubactions.ShipPath, "# toleo-scaffold-contract: 3\n")
	f.tag(t, betaTag)
	if got := entryTags(planOfRun(t, f).Unfinished); !slices.Equal(got, []string{betaTag}) {
		t.Errorf("unfinished = %q, want %s", got, betaTag)
	}
}

func TestPublishFinalizeIsNeverRefused(t *testing.T) {
	f := betaFixture(t, githubactions.ShipPath, "# toleo-scaffold-contract: 2\n")
	f.succeeds(t, "--finalize")
}

func TestPublishOfStableVersionsIgnoresAContract2ShipWorkflow(t *testing.T) {
	f := newFixture(t, nil)
	f.ship(githubactions.ShipPath, "# toleo-scaffold-contract: 2\n")
	f.succeeds(t)
}

func TestPublishRefusesAPendingOlderLineUntilTheShipWorkflowNamesContract3(t *testing.T) {
	f := newFixture(t, nil)
	f.ship(githubactions.ShipPath, "# toleo-scaffold-contract: 2\n")
	f.repo.Run("tag", "services/b/v2.0.0", f.merged)
	got := f.run(t, "--plan", "--json")
	if got.code == 0 || !strings.Contains(got.stdout, `"code": "ship-contract"`) ||
		!strings.Contains(got.stdout, "services/b v0.1.1") || strings.Contains(got.stdout, "libs/a v0.2.0") {
		t.Errorf("contract 2: %+v", got)
	}
	f.ship(githubactions.ShipPath, "# toleo-scaffold-contract: 3\n")
	f.succeeds(t, "--plan")
}

func TestPublishFailsOnAShipWorkflowThatCannotBeRead(t *testing.T) {
	f := betaFixture(t, githubactions.ShipPath+"/x", "x")
	got := f.run(t, "--plan", "--json")
	if got.code == 0 || !strings.Contains(got.stdout, `"code": "git"`) {
		t.Errorf("--plan = %+v", got)
	}

	g := gittest.NewFake()
	g.FailNext("ListTree", errors.New("boom"))
	wantCode(t, checkShip(g, []Release{{Path: "a", Version: "v1.0.0-beta.1", Channel: "beta"}}), CodeGit, "boom")
}
