package publish

import (
	"errors"
	"strings"
	"testing"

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

func TestPublishDoesNotRefuseATaggedPreRelease(t *testing.T) {
	f := betaFixture(t, githubactions.ShipPath, "# toleo-scaffold-contract: 2\n")
	f.repo.Run("tag", "libs/a/v0.2.0", f.merged)
	f.repo.Run("tag", betaTag, f.merged)
	f.repo.Run("push", "-q", "origin", "libs/a/v0.2.0", betaTag)
	f.succeeds(t, "--plan")
	f.succeeds(t, "--assets", t.TempDir())
	f.succeeds(t)
	f.succeeds(t, "--finalize")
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
