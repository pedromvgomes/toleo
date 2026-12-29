package release

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/git/gittest"
	"github.com/pedromvgomes/toleo/internal/language/languagetest"
	"github.com/pedromvgomes/toleo/internal/plan"
	"github.com/pedromvgomes/toleo/internal/planfile"
	"github.com/pedromvgomes/toleo/internal/workspace"
)

// refused runs a release in r and fails unless the guardrails reject it with
// every one of parts, leaving the working tree as it was.
func refused(t *testing.T, r *gittest.Repo, parts []string, args ...string) {
	t.Helper()
	got := executeIn(t, r.Path(), append([]string{"--no-pr", "--yes", "--json"}, args...)...)
	if got.code == 0 || errorCode(t, got.stdout) != CodeGuard {
		t.Fatalf("exit %d: %s%s", got.code, got.stdout, got.stderr)
	}
	for _, part := range parts {
		if !strings.Contains(got.stdout, part) {
			t.Errorf("error lacks %q:\n%s", part, got.stdout)
		}
	}
	assertClean(t, r)
}

func TestAStableVersionIsRefusedWhenItsSiblingReleasesAPreRelease(t *testing.T) {
	refused(t, npmRepo(t), []string{"prerelease-dependency", "require @acme/a ^1.2.0-beta.1 is on a pre-release: release @acme/a as stable too"},
		"--bump", "packages/a=v1.2.0-beta.1,packages/b=v1.1.1")
	refused(t, commandRepo(t), []string{"prerelease-dependency", "require example.com/a v0.2.0-beta.1 is on a pre-release: release example.com/a as stable too"},
		"--bump", "libs/a=v0.2.0-beta.1,libs/b=v0.2.0")
}

func TestAStableVersionIsRefusedWhileItRequiresASiblingsPreRelease(t *testing.T) {
	npm := npmRepo(t)
	npm.Write("packages/a/package.json", `{"name": "@acme/a", "version": "1.2.0-beta.1"}`+"\n")
	npm.Commit("chore: release a", "packages/a")
	npm.Tag("packages/a/v1.2.0-beta.1")
	npm.Write("packages/b/package.json", `{"name": "@acme/b", "version": "1.1.0", "dependencies": {"@acme/a": "^1.2.0-beta.1"}}`+"\n")
	npm.Commit("feat: use the beta", "packages/b")

	golang := commandRepo(t)
	golang.Tag("libs/a/v0.2.0-beta.1")
	golang.Write("libs/b/go.mod", "module example.com/b\n\ngo 1.22\n\nrequire example.com/a v0.2.0-beta.1\n")
	golang.Commit("feat: use the beta", "libs/b")

	refused(t, npm, []string{"release @acme/a as stable too"}, "--bump", "packages/b=v1.1.1", "--skip", "packages/a")
	refused(t, golang, []string{"release example.com/a as stable too"}, "--bump", "libs/b=v0.2.0", "--skip", "libs/a")

	npm.Tag("packages/a/v1.2.0")
	golang.Tag("libs/a/v0.2.0")
	refused(t, npm, []string{"move the requirement to v1.2.0 in an ordinary change first"}, "--bump", "packages/b=v1.1.1")
	refused(t, golang, []string{"move the requirement to v0.2.0 in an ordinary change first"}, "--bump", "libs/b=v0.2.0")
}

func TestStableAndBetaReleasesThatNeedNoRefusalPass(t *testing.T) {
	for _, bump := range []string{
		"packages/a=v1.2.0-beta.1,packages/b=v1.1.1-beta.1",
		"packages/a=v1.2.0,packages/b=v1.1.1",
	} {
		r := npmRepo(t)
		if got := executeIn(t, r.Path(), "--no-pr", "--yes", "--bump", bump); got.code != 0 {
			t.Errorf("%s: exit %d: %s%s", bump, got.code, got.stdout, got.stderr)
		}
	}
}

func TestAGoModuleThatCascadesFromAPreReleaseIsSuggestedOne(t *testing.T) {
	r := commandRepo(t)
	got := executeIn(t, r.Path(), "--no-pr", "--yes", "--json", "--bump", "libs/a=v0.2.0-beta.1")
	if got.code != 0 {
		t.Fatalf("exit %d: %s%s", got.code, got.stdout, got.stderr)
	}
	if b := report(t, got.stdout).Releases; !slices.ContainsFunc(b, func(r ReportRelease) bool {
		return r.Path == "libs/b" && r.Version == "v0.1.1-beta.1" && r.Reason == planfile.ReasonCascade
	}) {
		t.Errorf("releases %+v, want libs/b at v0.1.1-beta.1", b)
	}
}

func TestAGoModuleKeepsItsStableSuggestionWhenItsRequirementIsNotPinned(t *testing.T) {
	fsys := workspaceFiles()
	fsys[".toleo.yaml"].Data = []byte(strings.Replace(toleoYAML, "tag_prefix: libs/a/\n", "tag_prefix: libs/a/\n    distribution: assets\n", 1))
	g := tagged()
	g.AddCommit("feat: add x", "", "libs/a/a.go")
	res, err := Prepare(deps(fsys, g, versions(map[string]string{"libs/a": "v0.2.0-beta.1", "libs/b": "v0.1.1-beta.1"}), &writes{}), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if got := res.Releases[1]; got.Dir != "libs/b" || got.Suggested != "v0.1.1" {
		t.Errorf("release %+v, want libs/b suggested v0.1.1", got)
	}
	// c requires a, which stays at its version, and b, which is pinned.
	if got := res.Releases[2]; got.Dir != "libs/c" || got.Suggested != "v0.1.1-beta.1" {
		t.Errorf("release %+v, want libs/c suggested v0.1.1-beta.1", got)
	}
}

// secondBeta returns an npm repository whose a is tagged v1.2.0-beta.1 and b, which requires a
// by spec, v1.1.1-beta.1, each with a change since.
func secondBeta(t *testing.T, spec string) *gittest.Repo {
	t.Helper()
	r := npmRepo(t)
	lock, err := os.ReadFile(filepath.Join(r.Path(), "package-lock.json"))
	if err != nil {
		t.Fatal(err)
	}
	r.Write("package-lock.json", strings.NewReplacer(
		`"@acme/a", "version": "1.1.0"`, `"@acme/a", "version": "1.2.0-beta.1"`,
		`"@acme/b", "version": "1.1.0", "dependencies": {"@acme/a": "^1.1.0"}`, `"@acme/b", "version": "1.1.1-beta.1", "dependencies": {"@acme/a": "`+spec+`"}`,
	).Replace(string(lock)))
	r.Write("packages/a/package.json", `{"name": "@acme/a", "version": "1.2.0-beta.1"}`+"\n")
	r.Write("packages/b/package.json", `{"name": "@acme/b", "version": "1.1.1-beta.1", "dependencies": {"@acme/a": "`+spec+`"}}`+"\n")
	r.Commit("chore: release a and b", ".")
	r.Tag("packages/a/v1.2.0-beta.1")
	r.Tag("packages/b/v1.1.1-beta.1")
	r.Write("packages/a/a.ts", "export const x = 2\n")
	r.Commit("fix: repair x", "packages/a")
	r.Write("packages/b/b.ts", "export const y = 1\n")
	r.Commit("fix: repair y", "packages/b")
	return r
}

func TestAChangedPackageIsSuggestedWhatItsUpdatedRangeOfAPreReleaseAllows(t *testing.T) {
	for spec, want := range map[string]string{
		"^1.2.0-beta.1":           "v1.1.1-beta.2",
		"^1.1.0 || ^1.2.0-beta.1": "v1.1.1",
	} {
		r := secondBeta(t, spec)
		got := executeIn(t, r.Path(), "--no-pr", "--yes", "--json", "--bump", "packages/a=v1.2.0-beta.2")
		if got.code != 0 {
			t.Fatalf("%s: exit %d: %s%s", spec, got.code, got.stdout, got.stderr)
		}
		if b := report(t, got.stdout).Releases[1]; b.Path != "packages/b" || b.Version != want || len(b.Joined) != 0 {
			t.Errorf("%s: release %+v, want %s", spec, b, want)
		}
	}
}

func TestAChangedPnpmPackageIsSuggestedWhatItsUpdatedRangeOfAPreReleaseAllows(t *testing.T) {
	for spec, want := range map[string]string{"^1.1.0": "v1.1.1-beta.1", "workspace:^": "v1.1.1-beta.1", ">=1.0.0": "v1.1.1"} {
		g := npmTagged()
		g.AddCommit("feat: add x", "", "packages/a/a.ts")
		g.AddCommit("fix: repair y", "", "packages/b/b.ts")
		fsys := npmFS()
		delete(fsys, "package-lock.json")
		fsys["pnpm-lock.yaml"] = &fstest.MapFile{Data: []byte("lockfileVersion: '9.0'\n")}
		fsys["pnpm-workspace.yaml"] = &fstest.MapFile{Data: []byte("packages:\n  - packages/*\n")}
		fsys["packages/b/package.json"].Data = []byte(`{"name": "@acme/b", "version": "1.1.0", "dependencies": {"@acme/a": "` + spec + `"}}`)

		res, err := Prepare(deps(fsys, g, versions(map[string]string{"packages/a": "v1.2.0-beta.1"}), &writes{}), Options{})
		if err != nil {
			t.Fatal(err)
		}
		if got := res.Releases[1]; got.Version != want || got.Joined != nil {
			t.Errorf("%s: release %+v, want %s", spec, got, want)
		}
	}
}

func TestPrepareFailsAtTheWorkspaceStepWhenAnUpdatedRangeCannotBeJudged(t *testing.T) {
	boom := errors.New("boom")
	languagetest.Use(t, failingRanges{requires: boom})
	g := npmTagged()
	g.AddCommit("feat: add x", "", "packages/a/a.ts")
	g.AddCommit("fix: repair y", "", "packages/b/b.ts")
	fsys := npmFS()
	fsys["packages/b/package.json"].Data = []byte(`{"name": "@acme/b", "version": "1.1.0", "dependencies": {"@acme/a": "*"}}`)
	w := &writes{}
	_, err := Prepare(deps(fsys, g, versions(map[string]string{"packages/a": "v1.2.0-beta.1"}), w), Options{})
	if stepOf(err) != StepWorkspace || !errors.Is(err, boom) || len(w.calls) != 0 {
		t.Errorf("error %v, writes %d", err, len(w.calls))
	}

	cfg, err := config.Load(fsys)
	if err != nil {
		t.Fatal(err)
	}
	ws, err := workspace.Load(fsys, cfg)
	if err != nil {
		t.Fatal(err)
	}
	d := newDecider(Deps{FS: fsys, Now: time.Now}, cfg, ws)
	d.releasing["packages/a"] = "v1.2.0-beta.1"
	if rel, ok, err := d.decide(plan.Module{Dir: "packages/b", Current: "v1.1.0", Changed: true}, nil); ok || !errors.Is(err, boom) {
		t.Errorf("decide = %+v, %v, %v, want no release", rel, ok, err)
	}
}
