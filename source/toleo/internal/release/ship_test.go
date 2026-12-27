package release

import (
	"errors"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/git/gittest"
	"github.com/pedromvgomes/toleo/internal/platform/githubactions"
	"github.com/pedromvgomes/toleo/internal/prompt"
)

const (
	shipContract2 = "# toleo-scaffold-contract: 2\n"
	shipContract3 = "# toleo-scaffold-contract: 3\n"
)

func TestPrepareRefusesAPreReleaseBeforeWritingWhileTheShipWorkflowNamesContract2(t *testing.T) {
	for name, c := range map[string]struct {
		file    string
		content string
		bump    string
		tag     string
		refused bool
	}{
		"beta, contract 2":       {githubactions.ShipPath, shipContract2, "v0.2.0-beta.1", "", true},
		"beta, unreadable":       {githubactions.ShipPath + "/x", "x", "v0.2.0-beta.1", "", true},
		"beta, contract 3":       {githubactions.ShipPath, shipContract3, "v0.2.0-beta.1", "", false},
		"stable, contract 2":     {githubactions.ShipPath, shipContract2, "v0.2.0", "", false},
		"older line, contract 2": {githubactions.ShipPath, shipContract2, "v0.2.0", "libs/a/v2.0.0", true},
		"older line, contract 3": {githubactions.ShipPath, shipContract3, "v0.2.0", "libs/a/v2.0.0", false},
		"beta, no ship stage":    {"README.md", "x", "v0.2.0-beta.1", "", false},
	} {
		fsys := workspaceFiles()
		fsys[c.file] = &fstest.MapFile{Data: []byte(c.content)}
		g := tagged()
		if c.tag != "" {
			// A tag of another major is not the module's latest release here.
			g.AddTag(c.tag, "HEAD")
		}
		g.AddCommit("feat: add x", "", "libs/a/a.go")
		w := &writes{}
		_, err := Prepare(deps(fsys, g, scripted(prompt.ScriptedAnswers{Yes: true, Bump: map[string]string{"libs/a": c.bump}}), w), Options{})
		if !c.refused {
			if err != nil || len(w.calls) != 1 {
				t.Errorf("%s: error %v, writes %d", name, err, len(w.calls))
			}
			continue
		}
		if stepOf(err) != StepShipContract || !strings.Contains(err.Error(), githubactions.ShipPath) || len(w.calls) != 0 {
			t.Errorf("%s: error %v, writes %d", name, err, len(w.calls))
		}
	}
}

func TestCheckShipFailsOnTagsThatCannotBeListed(t *testing.T) {
	ws, err := loadWorkspace(workspaceFiles(), config.Config{Modules: []config.Module{{Path: "libs/a", Language: config.LanguageGo}}})
	if err != nil {
		t.Fatal(err)
	}
	g := gittest.NewFake()
	g.FailNext("Tags", errors.New("boom"))
	err = checkShip(Deps{Git: g}, ws, []Release{{Dir: "libs/a", Version: "v1.0.0"}})
	if stepOf(err) != StepGit || !strings.Contains(err.Error(), "boom") {
		t.Errorf("error %v", err)
	}
}

func TestReleaseCommandRefusesAPreReleaseAndChangesNothing(t *testing.T) {
	for _, args := range [][]string{{"--no-pr"}, {}, {"--dry-run"}} {
		r, remote, gh := prRepo(t)
		r.Write(githubactions.ShipPath, shipContract2)
		r.Commit("ci: ship", githubactions.ShipPath)
		r.Run("push", "-q", "origin", "main")

		got := executeWith(t, prDeps(r, gh), r.Path(), append([]string{"--yes", "--bump", "libs/a=v0.2.0-beta.1", "--json"}, args...)...)

		if got.code == 0 || errorCode(t, got.stdout) != "ship-contract" || !strings.Contains(got.stdout, "libs/a v0.2.0-beta.1") {
			t.Errorf("%v: %+v", args, got)
		}
		assertClean(t, r)
		if branches := remoteRun(t, remote, "branch", "--list", "toleo/release"); branches != "" || len(gh.PRs()) != 0 {
			t.Errorf("%v: pushed %q, pull requests %+v", args, branches, gh.PRs())
		}
	}
}
