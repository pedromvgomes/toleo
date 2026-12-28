package release

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	cli "go.vipengele.org/cli/core"
	"go.vipengele.org/cli/spec"

	"github.com/pedromvgomes/toleo/internal/checkcmd"
	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/git"
	"github.com/pedromvgomes/toleo/internal/git/gittest"
	"github.com/pedromvgomes/toleo/internal/language"
	"github.com/pedromvgomes/toleo/internal/language/languagetest"
	"github.com/pedromvgomes/toleo/internal/language/typescript"
	"github.com/pedromvgomes/toleo/internal/planfile"
	"github.com/pedromvgomes/toleo/internal/prompt"
	"github.com/pedromvgomes/toleo/internal/statuscmd"
)

// The npm workspace: b requires a, c requires b exactly and in two sections, and the root
// and app, which are no modules, require a.
const npmConfig = `version: 1
modules:
  - path: packages/a
    language: typescript
    tag_prefix: packages/a/
  - path: packages/b
    language: typescript
    tag_prefix: packages/b/
  - path: packages/c
    language: typescript
    tag_prefix: packages/c/
`

var npmFiles = map[string]string{
	".toleo.yaml": npmConfig,
	"package.json": `{"name": "root", "private": true, "workspaces": ["packages/*"],
  "devDependencies": {"@acme/a": ">=1.0.0"}}`,
	"package-lock.json":         "{}",
	"packages/a/package.json":   `{"name": "@acme/a", "version": "1.1.0"}`,
	"packages/b/package.json":   `{"name": "@acme/b", "version": "1.1.0", "dependencies": {"@acme/a": "^1.1.0"}}`,
	"packages/c/package.json":   `{"name": "@acme/c", "version": "1.1.0", "dependencies": {"@acme/b": "1.1.0"}, "peerDependencies": {"@acme/b": "1.1.0"}}`,
	"packages/app/package.json": `{"name": "app", "private": true, "dependencies": {"@acme/a": "^1.0.0 || ^0.9.0"}}`,
}

func npmFS() fstest.MapFS {
	fsys := fstest.MapFS{}
	for name, content := range npmFiles {
		fsys[name] = &fstest.MapFile{Data: []byte(content)}
	}
	return fsys
}

// npmTagged returns a Fake whose packages are all tagged v1.1.0 at its first commit.
func npmTagged() *gittest.Fake {
	g := gittest.NewFake()
	start := g.AddCommit("chore: start", "", "packages/a/package.json", "packages/b/package.json", "packages/c/package.json")
	for name, content := range npmFiles {
		g.SetFile(start, name, []byte(content))
	}
	for _, p := range []string{"a", "b", "c"} {
		g.AddTag("packages/"+p+"/v1.1.0", "HEAD")
	}
	return g
}

// versions answers the version question of the modules it names and accepts the suggestion
// for the others.
func versions(answers map[string]string) *fake {
	return &fake{versionFn: func(module, _, suggested string) (string, error) {
		if v, ok := answers[module]; ok {
			return v, nil
		}
		return suggested, nil
	}}
}

func TestAPreReleaseMakesTheChainOfDependentsThatExcludeItJoinAsPreReleases(t *testing.T) {
	g := npmTagged()
	g.AddCommit("feat: add x", "", "packages/a/a.ts")
	p := versions(map[string]string{"packages/a": "v1.2.0-beta.1"})
	w := &writes{}

	res, err := Prepare(deps(npmFS(), g, p, w), Options{})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"packages/a@v1.2.0-beta.1/changed", "packages/b@v1.1.1-beta.1/joined", "packages/c@v1.1.1-beta.1/joined"}
	if got := dirs(res.Releases); !slices.Equal(got, want) {
		t.Fatalf("releases %v, want %v", got, want)
	}
	if got, want := res.Releases[1].Joined, []Dependent{{Dir: "packages/b", Requires: "packages/a", Version: "^1.1.0"}}; !reflect.DeepEqual(got, want) {
		t.Errorf("b joined %+v, want %+v", got, want)
	}
	if got, want := res.Releases[2].Joined, []Dependent{{Dir: "packages/c", Requires: "packages/b", Version: "1.1.0"}}; !reflect.DeepEqual(got, want) {
		t.Errorf("c joined %+v, want %+v", got, want)
	}
	wantRanges := []Dependent{
		{Dir: ".", Requires: "packages/a", Version: ">=1.0.0"},
		{Dir: "packages/app", Requires: "packages/a", Version: "^1.0.0 || ^0.9.0"},
	}
	if !reflect.DeepEqual(res.UpdatedRanges, wantRanges) {
		t.Errorf("updated ranges %+v, want %+v", res.UpdatedRanges, wantRanges)
	}
	wantReason := []string{"joins because `packages/b` requires `^1.1.0` of `packages/a`, which excludes 1.2.0-beta.1"}
	if got := p.reasons["packages/b"]; !slices.Equal(got, wantReason) {
		t.Errorf("reasons %q, want %q", got, wantReason)
	}
	if err := planfile.Validate(withTrees(res.File()), w.calls[0].Workspace); err != nil {
		t.Errorf("plan: %v", err)
	}
}

// withTrees fills the tree hashes a writer computes.
func withTrees(f planfile.File) planfile.File {
	for i := range f.Releases {
		f.Releases[i].Tree = "tree"
	}
	return f
}

func TestASkippedModuleThatExcludesAStableMajorJoins(t *testing.T) {
	g := npmTagged()
	g.AddCommit("feat!: drop x", "", "packages/a/a.ts")
	g.AddCommit("fix: repair y", "", "packages/b/b.ts")
	w := &writes{}

	res, err := Prepare(deps(npmFS(), g, scripted(prompt.ScriptedAnswers{Yes: true, Skip: []string{"packages/b"}, Bump: map[string]string{"packages/a": "major"}}), w),
		Options{SkipReasons: map[string]string{"packages/b": "not yet"}})
	if err != nil {
		t.Fatal(err)
	}
	// a is at v1.1.0, so the scripted major is v2.0.0.
	want := []string{"packages/a@v2.0.0/changed", "packages/b@v1.1.1/changed", "packages/c@v1.1.1/joined"}
	if got := dirs(res.Releases); !slices.Equal(got, want) {
		t.Errorf("releases %v, want %v", got, want)
	}
	if res.Skipped != nil {
		t.Errorf("skipped %+v", res.Skipped)
	}
}

func TestAModuleDoesNotJoinForASiblingNameOfAnotherWorkspaceRoot(t *testing.T) {
	// web/p/m requires the unlisted web/p/x, which shares its name with api/p/x.
	files := map[string]string{
		".toleo.yaml": `version: 1
modules:
  - path: api/p/x
    language: typescript
    tag_prefix: api/p/x/
  - path: web/p/m
    language: typescript
    tag_prefix: web/p/m/
`,
		"api/package.json":      `{"workspaces": ["p/*"]}`,
		"api/package-lock.json": `{}`,
		"api/p/x/package.json":  `{"name": "x", "version": "1.1.0"}`,
		"web/package.json":      `{"workspaces": ["p/*"]}`,
		"web/package-lock.json": `{}`,
		"web/p/x/package.json":  `{"name": "x", "version": "1.1.0"}`,
		"web/p/m/package.json":  `{"name": "m", "version": "1.1.0", "dependencies": {"x": "^1.0.0"}}`,
	}
	fsys := fstest.MapFS{}
	g := gittest.NewFake()
	start := g.AddCommit("chore: start", "", "api/p/x/package.json", "web/p/m/package.json")
	for name, content := range files {
		fsys[name] = &fstest.MapFile{Data: []byte(content)}
		g.SetFile(start, name, []byte(content))
	}
	g.AddTag("api/p/x/v1.1.0", "HEAD")
	g.AddTag("web/p/m/v1.1.0", "HEAD")
	g.AddCommit("feat!: drop y", "", "api/p/x/x.ts")

	res, err := Prepare(deps(fsys, g, scripted(prompt.ScriptedAnswers{Yes: true, Skip: []string{"web/p/m"}, Bump: map[string]string{"api/p/x": "v2.0.0"}}), &writes{}), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if got := dirs(res.Releases); !slices.Equal(got, []string{"api/p/x@v2.0.0/changed"}) {
		t.Errorf("releases %v", got)
	}
}

func TestAChangedModuleThatJoinsAPreReleaseIsSuggestedAPreReleaseOfItsTarget(t *testing.T) {
	g := npmTagged()
	g.AddCommit("feat: add x", "", "packages/a/a.ts")
	g.AddCommit("feat: add y", "", "packages/b/b.ts")

	res, err := Prepare(deps(npmFS(), g, versions(map[string]string{"packages/a": "v1.2.0-beta.1"}), &writes{}), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if got := res.Releases[1]; got.Version != "v1.2.0-beta.1" || got.Reason != planfile.ReasonChanged || len(got.Joined) != 1 {
		t.Errorf("release %+v", got)
	}
}

func TestANeverReleasedModuleJoinsAtItsInitialVersion(t *testing.T) {
	for bump, want := range map[string]string{"v1.2.0-beta.1": "v0.3.0-beta.1", "v2.0.0": "v0.3.0"} {
		g := npmTagged()
		// b's history starts at a commit that does not touch it, so it has no change.
		start := g.AddCommit("feat: add x", "", "packages/a/a.ts")
		fsys := npmFS()
		fsys[".toleo.yaml"] = &fstest.MapFile{Data: []byte(strings.Replace(npmConfig, "tag_prefix: packages/b/\n",
			"tag_prefix: packages/new/\n    initial_version: v0.3.0\n    bootstrap_sha: "+start+"\n", 1))}

		res, err := Prepare(deps(fsys, g, versions(map[string]string{"packages/a": bump}), &writes{}), Options{})
		if err != nil {
			t.Fatal(err)
		}
		if got := res.Releases[1]; got.Previous != "" || got.Version != want || got.Reason != planfile.ReasonJoined {
			t.Errorf("%s: release %+v, want %s", bump, got, want)
		}
	}
}

// cascadeFS is the npm workspace with c requiring b in a range that admits its next patch and
// naming it in bump_on, and d doing the same with c. b joins when a releases as v2.0.0.
func cascadeFS() fstest.MapFS {
	fsys := npmFS()
	fsys[".toleo.yaml"] = &fstest.MapFile{Data: []byte(npmConfig + `    bump_on: [packages/b]
  - path: packages/d
    language: typescript
    tag_prefix: packages/d/
    bump_on: [packages/c]
`)}
	fsys["packages/c/package.json"] = &fstest.MapFile{Data: []byte(`{"name": "@acme/c", "version": "1.1.0", "dependencies": {"@acme/b": "^1.1.0"}}`)}
	fsys["packages/d/package.json"] = &fstest.MapFile{Data: []byte(`{"name": "@acme/d", "version": "1.1.0", "dependencies": {"@acme/c": "^1.1.0"}}`)}
	return fsys
}

// cascadeTagged is npmTagged with d tagged too and a feature in a.
func cascadeTagged() *gittest.Fake {
	g := npmTagged()
	g.AddCommit("feat: add d", "", "packages/d/package.json")
	g.AddTag("packages/d/v1.1.0", "HEAD")
	g.AddCommit("feat: add x", "", "packages/a/a.ts")
	return g
}

func TestAJoinedModuleCascadesAlongBumpOn(t *testing.T) {
	p := versions(map[string]string{"packages/a": "v2.0.0"})
	w := &writes{}

	res, err := Prepare(deps(cascadeFS(), cascadeTagged(), p, w), Options{})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"packages/a@v2.0.0/changed", "packages/b@v1.1.1/joined", "packages/c@v1.1.1/cascade", "packages/d@v1.1.1/cascade"}
	if got := dirs(res.Releases); !slices.Equal(got, want) {
		t.Errorf("releases %v, want %v", got, want)
	}
	if res.Skipped != nil {
		t.Errorf("skipped %+v", res.Skipped)
	}
	if got, want := p.reasons["packages/c"], []string{"bump_on packages/b, releasing as v1.1.1"}; !slices.Equal(got, want) {
		t.Errorf("reasons %q, want %q", got, want)
	}
	if err := planfile.Validate(withTrees(res.File()), w.calls[0].Workspace); err != nil {
		t.Errorf("plan: %v", err)
	}
}

func TestASkippedDependentOfAJoinedModuleIsRecordedAndEndsTheCascade(t *testing.T) {
	for reason, opts := range map[string]Options{
		DefaultSkipReason: {},
		"not yet":         {SkipReasons: map[string]string{"packages/c": "not yet"}},
	} {
		p := scripted(prompt.ScriptedAnswers{Yes: true, Skip: []string{"packages/c"}, Bump: map[string]string{"packages/a": "v2.0.0"}})
		res, err := Prepare(deps(cascadeFS(), cascadeTagged(), p, &writes{}), opts)
		if err != nil {
			t.Fatal(err)
		}
		if got, want := dirs(res.Releases), []string{"packages/a@v2.0.0/changed", "packages/b@v1.1.1/joined"}; !slices.Equal(got, want) {
			t.Errorf("releases %v, want %v", got, want)
		}
		if want := []planfile.Skip{{Path: "packages/c", Reason: reason}}; !slices.Equal(res.Skipped, want) {
			t.Errorf("skipped %+v, want %+v", res.Skipped, want)
		}
	}
}

func TestANeverReleasedDependentOfAJoinedModuleCascadesAtItsInitialVersion(t *testing.T) {
	g := cascadeTagged()
	// c's history starts at a commit that does not touch it, so it has no change.
	start := g.AddCommit("feat: add y", "", "packages/a/b.ts")
	fsys := cascadeFS()
	fsys[".toleo.yaml"].Data = []byte(strings.Replace(string(fsys[".toleo.yaml"].Data), "tag_prefix: packages/c/\n",
		"tag_prefix: packages/new/\n    initial_version: v0.3.0\n    bootstrap_sha: "+start+"\n", 1))

	res, err := Prepare(deps(fsys, g, versions(map[string]string{"packages/a": "v2.0.0"}), &writes{}), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if got := res.Releases[2]; got.Previous != "" || got.Version != "v0.3.0" || got.Reason != planfile.ReasonCascade {
		t.Errorf("release %+v", got)
	}
}

func TestADependentOfAMigratedModuleCascadesAlongBumpOn(t *testing.T) {
	fsys := workspaceFiles()
	fsys[".toleo.yaml"].Data = []byte(strings.Replace(toleoYAML, "    bump_on: [libs/a]\n", "", 1))
	fsys["libs/c/go.mod"].Data = []byte("module example.com/c\n\ngo 1.22\n\nrequire example.com/b v0.1.0\n")
	g := tagged()
	g.AddCommit("feat: add x", "", "libs/a/a.go")

	res, err := Prepare(deps(fsys, g, versions(map[string]string{"libs/a": "v2.0.0"}), &writes{}), Options{})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"libs/a@v2.0.0/changed", "libs/b@v0.1.1/cascade", "libs/d@v0.1.1/cascade", "libs/c@v0.1.1/cascade"}
	if got := dirs(res.Releases); !slices.Equal(got, want) {
		t.Errorf("releases %v, want %v", got, want)
	}
}

func TestANeverReleasedDependentOfAMigratedModuleWithoutAReasonOfItsOwnIsSuggestedAPatch(t *testing.T) {
	g := tagged()
	// d's history starts at a commit that does not touch it, so it has no change.
	start := g.AddCommit("feat: add x", "", "libs/a/a.go")
	fsys := workspaceFiles()
	fsys[".toleo.yaml"].Data = []byte(strings.Replace(toleoYAML, "tag_prefix: libs/d/\n",
		"tag_prefix: libs/new/\n    initial_version: v0.3.0\n    bootstrap_sha: "+start+"\n", 1))

	res, err := Prepare(deps(fsys, g, versions(map[string]string{"libs/a": "v2.0.0"}), &writes{}), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if got := dirs(res.Releases); !slices.Contains(got, "libs/d@v0.0.1/cascade") {
		t.Errorf("releases %v", got)
	}
}

func TestPrepareFailsAtThePromptStepWhenADependentOfAJoinedModuleCannotBeSelected(t *testing.T) {
	boom := errors.New("boom")
	p := versions(map[string]string{"packages/a": "v2.0.0"})
	p.selectFn = func(options []string) ([]string, error) {
		if slices.Contains(options, "packages/c") {
			return nil, boom
		}
		return options, nil
	}
	w := &writes{}
	_, err := Prepare(deps(cascadeFS(), cascadeTagged(), p, w), Options{})
	if stepOf(err) != StepPrompt || !errors.Is(err, boom) || len(w.calls) != 0 {
		t.Errorf("error %v, writes %d", err, len(w.calls))
	}
}

func TestNothingJoinsInAPnpmWorkspace(t *testing.T) {
	g := npmTagged()
	g.AddCommit("feat!: drop x", "", "packages/a/a.ts")
	fsys := npmFS()
	delete(fsys, "package-lock.json")
	fsys["pnpm-lock.yaml"] = &fstest.MapFile{Data: []byte("lockfileVersion: '9.0'\n")}
	fsys["pnpm-workspace.yaml"] = &fstest.MapFile{Data: []byte("packages:\n  - packages/*\n")}

	res, err := Prepare(deps(fsys, g, versions(map[string]string{"packages/a": "v2.0.0"}), &writes{}), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if got := dirs(res.Releases); !slices.Equal(got, []string{"packages/a@v2.0.0/changed"}) || res.UpdatedRanges != nil {
		t.Errorf("releases %v, updated ranges %+v", got, res.UpdatedRanges)
	}
}

func TestNothingJoinsInAGoRepository(t *testing.T) {
	g := tagged()
	g.AddCommit("feat: add x", "", "libs/a/a.go")

	res, err := Prepare(deps(workspaceFiles(), g, versions(map[string]string{"libs/a": "v0.2.0-beta.1"}), &writes{}), Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range res.Releases {
		if r.Joined != nil || r.Dir == "libs/d" {
			t.Errorf("release %+v", r)
		}
	}
	if res.UpdatedRanges != nil {
		t.Errorf("updated ranges %+v", res.UpdatedRanges)
	}
}

// failingRanges is the TypeScript loader whose range questions fail.
type failingRanges struct {
	typescript.Loader
	admits, requires, excluded error
}

func (f failingRanges) Admits(fsys fs.FS, dir string, r language.Require, version string) (bool, error) {
	if f.admits != nil {
		return false, f.admits
	}
	return f.Loader.Admits(fsys, dir, r, version)
}

func (f failingRanges) RequiresPrerelease(fs.FS, string, language.Require, string) (bool, error) {
	return false, f.requires
}

func (f failingRanges) ExcludedRequires(fs.FS, []config.Module, map[string]string, func(string) bool) ([]language.ExcludedRequire, error) {
	return nil, f.excluded
}

func TestPrepareFailsAtTheWorkspaceStepWhenARangeCannotBeJudged(t *testing.T) {
	boom := errors.New("boom")
	for name, loader := range map[string]failingRanges{"admits": {admits: boom}, "excluded": {excluded: boom}} {
		t.Run(name, func(t *testing.T) {
			languagetest.Use(t, loader)
			g := npmTagged()
			g.AddCommit("feat: add x", "", "packages/a/a.ts")
			w := &writes{}
			_, err := Prepare(deps(npmFS(), g, &fake{}, w), Options{})
			if stepOf(err) != StepWorkspace || !errors.Is(err, boom) || len(w.calls) != 0 {
				t.Errorf("error %v, writes %d", err, len(w.calls))
			}
		})
	}
}

// npmRepo returns a repository holding the npm workspace, its packages tagged v1.1.0 and a
// with a feature since.
func npmRepo(t *testing.T) *gittest.Repo {
	t.Helper()
	r := gittest.NewRepo(t)
	for name, content := range npmFiles {
		r.Write(name, content+"\n")
	}
	r.Write("package-lock.json", `{
  "name": "root",
  "lockfileVersion": 3,
  "packages": {
    "": {"name": "root", "devDependencies": {"@acme/a": ">=1.0.0"}},
    "packages/a": {"name": "@acme/a", "version": "1.1.0"},
    "packages/app": {"name": "app", "dependencies": {"@acme/a": "^1.0.0 || ^0.9.0"}},
    "packages/b": {"name": "@acme/b", "version": "1.1.0", "dependencies": {"@acme/a": "^1.1.0"}},
    "packages/c": {"name": "@acme/c", "version": "1.1.0", "dependencies": {"@acme/b": "1.1.0"}, "peerDependencies": {"@acme/b": "1.1.0"}}
  }
}
`)
	r.Commit("chore: start", ".")
	for _, p := range []string{"a", "b", "c"} {
		r.Tag("packages/" + p + "/v1.1.0")
	}
	r.Write("packages/a/a.ts", "export const x = 1\n")
	r.Commit("feat: add x", "packages/a")
	return r
}

func TestReleaseWritesAndReportsTheDependentsThatJoin(t *testing.T) {
	const beta = "packages/a=v1.2.0-beta.1"
	const sentence = "joins because `packages/b` requires `^1.1.0` of `packages/a`, which excludes 1.2.0-beta.1"
	const ranged = "`packages/app` isn't released and only its range is updated, because it requires " +
		"`^1.0.0 || ^0.9.0` of `packages/a`, which excludes 1.2.0-beta.1"

	r := npmRepo(t)
	got := executeIn(t, r.Path(), "--no-pr", "--yes", "--bump", beta)
	if got.code != 0 {
		t.Fatalf("exit %d: %s%s", got.code, got.stdout, got.stderr)
	}
	for _, line := range []string{
		"release packages/b: v1.1.0 -> v1.1.1-beta.1 (joined)\njoined packages/b: " + sentence + "\n",
		"updated range: " + ranged + "\n",
	} {
		if !strings.Contains(got.stdout, line) {
			t.Errorf("output lacks %q:\n%s", line, got.stdout)
		}
	}
	for file, wants := range map[string][]string{
		"packages/b/package.json":   {`"version": "1.1.1-beta.1"`, `"@acme/a": "^1.2.0-beta.1"`},
		"packages/c/package.json":   {`"version": "1.1.1-beta.1"`, `"@acme/b": "1.1.1-beta.1"`},
		"packages/app/package.json": {`"@acme/a": "^1.0.0 || ^0.9.0 || ^1.2.0-beta.1"`},
		"package-lock.json": {`">=1.0.0 || ^1.2.0-beta.1"`, `"^1.0.0 || ^0.9.0 || ^1.2.0-beta.1"`, `"^1.2.0-beta.1"`,
			`"1.1.1-beta.1"`},
		planfile.FileName: {"reason: joined", "version: v1.1.1-beta.1"},
	} {
		content := readFile(t, r, file)
		for _, want := range wants {
			if !strings.Contains(content, want) {
				t.Errorf("%s lacks %q:\n%s", file, want, content)
			}
		}
	}

	r = npmRepo(t)
	got = executeIn(t, r.Path(), "--no-pr", "--yes", "--bump", beta, "--json", "--dry-run")
	rep := report(t, got.stdout)
	if want := []ReportDependent{{Path: "packages/b", Requires: "packages/a", Version: "^1.1.0"}}; !reflect.DeepEqual(rep.Releases[1].Joined, want) {
		t.Errorf("joined %+v, want %+v", rep.Releases[1].Joined, want)
	}
	if len(rep.UpdatedRanges) != 2 || !strings.Contains(got.stdout, `"joined": []`) {
		t.Errorf("report:\n%s", got.stdout)
	}

	remote := r.AddBareRemote("origin")
	r.Run("push", "-q", "origin", "main")
	r.Run("remote", "set-head", "origin", "main")
	_, _, gh := prRepo(t)
	got = executeWith(t, prDeps(r, gh), r.Path(), "--yes", "--bump", beta, "--dry-run")
	if got.code != 0 {
		t.Fatalf("exit %d with %s: %s%s", got.code, remote, got.stdout, got.stderr)
	}
	for _, part := range []string{
		"| packages/b | v1.1.0 | v1.1.1-beta.1 | 1 | joined |",
		"## packages/b v1.1.1-beta.1\n\n" + sentence + "\n\n",
		"Ranges updated without a release:\n\n- `.` isn't released",
		"- " + ranged + "\n",
	} {
		if !strings.Contains(got.stdout, part) {
			t.Errorf("pull request lacks %q:\n%s", part, got.stdout)
		}
	}
}

// failingListing is a git whose file listings fail.
type failingListing struct {
	git.Git
	err error
}

func (f failingListing) ListTree(string, string) ([]string, error) { return nil, f.err }

func TestPrepareFailsAtTheGitStepWhenTheTrackedFilesCannotBeListed(t *testing.T) {
	boom := errors.New("boom")
	g := npmTagged()
	g.AddCommit("feat: add x", "", "packages/a/a.ts")
	w := &writes{}
	d := deps(npmFS(), g, &fake{}, w)
	d.Git = failingListing{Git: g, err: boom}
	_, err := Prepare(d, Options{})
	if stepOf(err) != StepGit || !errors.Is(err, boom) || len(w.calls) != 0 {
		t.Errorf("error %v, writes %d", err, len(w.calls))
	}
}

// nestedConfig lists a, ui, and the chain of card and page that cascades from ui.
const nestedConfig = `version: 1
modules:
  - path: packages/a
    language: typescript
    tag_prefix: packages/a/
  - path: packages/card
    language: typescript
    tag_prefix: packages/card/
    bump_on: [packages/ui]
  - path: packages/page
    language: typescript
    tag_prefix: packages/page/
    bump_on: [packages/card]
  - path: packages/ui
    language: typescript
    tag_prefix: packages/ui/
`

// nestedFiles is an npm workspace whose packages/ui holds two packages that are no modules and
// require a.
func nestedFiles() map[string]string {
	return map[string]string{
		".toleo.yaml":                      nestedConfig,
		"package.json":                     `{"name": "root", "private": true, "workspaces": ["packages/*", "packages/*/*"]}`,
		"packages/a/package.json":          `{"name": "@acme/a", "version": "1.1.0"}`,
		"packages/card/package.json":       `{"name": "@acme/card", "version": "1.1.0", "dependencies": {"@acme/ui": "^1.1.0"}}`,
		"packages/page/package.json":       `{"name": "@acme/page", "version": "1.1.0", "dependencies": {"@acme/card": "^1.1.0"}}`,
		"packages/ui/package.json":         `{"name": "@acme/ui", "version": "1.1.0"}`,
		"packages/ui/demo/package.json":    `{"name": "demo", "private": true, "dependencies": {"@acme/a": "^1.0.0"}}`,
		"packages/ui/example/package.json": `{"name": "example", "private": true, "dependencies": {"@acme/a": "^1.0.0"}, "devDependencies": {"@acme/a": "^1.1.0"}}`,
		"package-lock.json": `{
  "name": "root",
  "lockfileVersion": 3,
  "packages": {
    "": {"name": "root"},
    "packages/a": {"name": "@acme/a", "version": "1.1.0"},
    "packages/card": {"name": "@acme/card", "version": "1.1.0", "dependencies": {"@acme/ui": "^1.1.0"}},
    "packages/page": {"name": "@acme/page", "version": "1.1.0", "dependencies": {"@acme/card": "^1.1.0"}},
    "packages/ui": {"name": "@acme/ui", "version": "1.1.0"},
    "packages/ui/demo": {"name": "demo", "dependencies": {"@acme/a": "^1.0.0"}},
    "packages/ui/example": {"name": "example", "dependencies": {"@acme/a": "^1.0.0"}, "devDependencies": {"@acme/a": "^1.1.0"}}
  }
}
`,
	}
}

// cascadeFiles is the workspace of cascadeFS with the lockfile a release edits.
func cascadeFiles() map[string]string {
	files := map[string]string{}
	for name, f := range cascadeFS() {
		files[name] = string(f.Data)
	}
	files["package-lock.json"] = `{
  "name": "root",
  "lockfileVersion": 3,
  "packages": {
    "": {"name": "root", "devDependencies": {"@acme/a": ">=1.0.0"}},
    "packages/a": {"name": "@acme/a", "version": "1.1.0"},
    "packages/app": {"name": "app", "dependencies": {"@acme/a": "^1.0.0 || ^0.9.0"}},
    "packages/b": {"name": "@acme/b", "version": "1.1.0", "dependencies": {"@acme/a": "^1.1.0"}},
    "packages/c": {"name": "@acme/c", "version": "1.1.0", "dependencies": {"@acme/b": "^1.1.0"}},
    "packages/d": {"name": "@acme/d", "version": "1.1.0", "dependencies": {"@acme/c": "^1.1.0"}}
  }
}
`
	return files
}

// rootedFiles is the workspace of nestedFiles with only the root and a as modules.
func rootedFiles() map[string]string {
	files := nestedFiles()
	files[".toleo.yaml"] = `version: 1
modules:
  - path: .
    language: typescript
  - path: packages/a
    language: typescript
    tag_prefix: packages/a/
`
	return files
}

// polyglotFiles is the workspace of rootedFiles whose root is a Go module and whose root
// package.json requires a.
func polyglotFiles() map[string]string {
	files := rootedFiles()
	files[".toleo.yaml"] = strings.Replace(files[".toleo.yaml"], "path: .\n    language: typescript", "path: .\n    language: go", 1)
	files["go.mod"] = "module example.com/root\n\ngo 1.22\n"
	files["package.json"] = strings.Replace(files["package.json"], `"private": true`, `"private": true, "devDependencies": {"@acme/a": "^1.1.0"}`, 1)
	files["package-lock.json"] = strings.Replace(files["package-lock.json"], `"": {"name": "root"}`, `"": {"name": "root", "devDependencies": {"@acme/a": "^1.1.0"}}`, 1)
	return files
}

// releaseCommit returns a repository holding files, with a v1.1.0 tag for each prefix of
// tags, a feature in packages/a and in each file of also, and the commit of the release that
// takes packages/a to version.
func releaseCommit(t *testing.T, files map[string]string, tags []string, version string, also []string, args ...string) *gittest.Repo {
	t.Helper()
	r := gittest.NewRepo(t)
	for name, content := range files {
		r.Write(name, content)
	}
	r.Commit("chore: start", ".")
	for _, p := range tags {
		r.Tag(p + "v1.1.0")
	}
	for _, f := range append([]string{"packages/a/a.ts"}, also...) {
		r.Write(f, "export const x = 1\n")
	}
	r.Commit("feat: add x", ".")

	got := executeIn(t, r.Path(), append([]string{"--no-pr", "--yes", "--bump", "packages/a=" + version}, args...)...)
	if got.code != 0 {
		t.Fatalf("exit %d: %s%s", got.code, got.stdout, got.stderr)
	}
	r.Commit("chore(release): packages/a@"+version, ".")
	return r
}

// tagReleases tags HEAD with the versions of its plan.
func tagReleases(t *testing.T, r *gittest.Repo) {
	t.Helper()
	f, err := planfile.Read(os.DirFS(r.Path()))
	if err != nil {
		t.Fatal(err)
	}
	for _, rel := range f.Releases {
		r.Tag(strings.TrimPrefix(rel.Path+"/", "./") + rel.Version)
	}
}

// runCommand runs cmd in the repository r and returns its exit code and output.
func runCommand(r *gittest.Repo, cmd *spec.Command, args ...string) (int, string) {
	var out bytes.Buffer
	app := cli.New(spec.Identity{Name: "toleo", Owner: "toleo", Repo: "toleo", EnvPrefix: "TOLEO", DirName: "toleo"})
	app.Add(cmd)
	env := &spec.Env{WorkDir: r.Path(), Stdout: &out, Stderr: &out, Terminal: func(spec.Stream) bool { return false }}
	code := app.ExecuteArgs(env, append([]string{cmd.Name}, args...))
	return code, out.String()
}

// The history status starts at a revision of the caller's leaves out the same files as the
// one it starts at a tag.
func TestStatusSinceARevisionCountsAReleaseCommitForTheReleasedModulesOnly(t *testing.T) {
	r := releaseCommit(t, nestedFiles(), []string{"packages/a/", "packages/card/", "packages/page/", "packages/ui/"}, "v2.0.0", nil)
	code, out := runCommand(r, statuscmd.Command(), "--json", "--since", "HEAD^")
	if code != 0 || strings.Count(out, `"changed": true`) != 1 {
		t.Errorf("status exits %d, and one module changed since HEAD^:\n%s", code, out)
	}
}

func TestAReleaseCommitChangesAnUnplannedModuleOnlyThroughAnEditTheReleaseDidNotMake(t *testing.T) {
	for name, tc := range map[string]struct {
		files map[string]string
		// tags are the prefixes of the modules' v1.1.0 tags.
		tags    []string
		version string
		// also are files that change with packages/a before the release.
		also []string
		args []string
		// file holds updated once the release is written.
		file, updated string
		// unplanned is a module the plan neither releases nor skips.
		unplanned string
	}{
		"range updated inside a module that does not release": {
			files:   nestedFiles(),
			tags:    []string{"packages/a/", "packages/card/", "packages/page/", "packages/ui/"},
			version: "v2.0.0",
			file:    "packages/ui/example/package.json",
			updated: "2.0.0",

			unplanned: "packages/ui",
		},
		"cascade from a skipped dependent of a joined module": {
			files:   cascadeFiles(),
			tags:    []string{"packages/a/", "packages/b/", "packages/c/", "packages/d/"},
			version: "v2.0.0",
			args:    []string{"--skip", "packages/c"},
			file:    "packages/b/package.json",
			updated: `"version": "1.1.1"`,

			unplanned: "packages/d",
		},
		"root module whose lockfile the release edits": {
			files:   rootedFiles(),
			tags:    []string{"", "packages/a/"},
			version: "v1.2.0",
			file:    "package-lock.json",
			updated: `"version": "1.2.0"`,

			unplanned: ".",
		},
		"range updated in a module nested in a releasing one": {
			files:   enclosedFiles(),
			tags:    []string{"packages/", "packages/a/", "packages/ui/"},
			version: "v2.0.0",
			also:    []string{"packages/index.ts"},
			file:    "packages/ui/example/package.json",
			updated: "2.0.0",

			unplanned: "packages/ui",
		},
		"Go module whose package.json the release edits": {
			files:   polyglotFiles(),
			tags:    []string{"", "packages/a/"},
			version: "v2.0.0",
			file:    "package.json",
			updated: `"@acme/a": "^2.0.0"`,

			unplanned: ".",
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := releaseCommit(t, tc.files, tc.tags, tc.version, tc.also, tc.args...)
			if content := readFile(t, r, tc.file); !strings.Contains(content, tc.updated) {
				t.Fatalf("%s is not updated: %s", tc.file, content)
			}
			released := r.Run("rev-parse", "HEAD")

			if code, out := runCommand(r, checkcmd.Command(checkcmd.Deps{}), "--release"); code != 0 || strings.Contains(out, checkcmd.IDChangedNotPlanned) {
				t.Errorf("check exits %d:\n%s", code, out)
			}

			r.Write(tc.unplanned+"/late.ts", "export const late = 1\n")
			r.Run("add", ".")
			r.Run("commit", "-q", "--amend", "--no-edit")
			if code, out := runCommand(r, checkcmd.Command(checkcmd.Deps{}), "--release"); code == 0 || !strings.Contains(out, "["+checkcmd.IDChangedNotPlanned+"] "+tc.unplanned+": changed") {
				t.Errorf("check with a source of %s in the release commit exits %d:\n%s", tc.unplanned, code, out)
			}
			r.Run("reset", "-q", "--hard", released)

			tagReleases(t, r)
			if code, out := runCommand(r, statuscmd.Command(), "--json"); code != 0 || strings.Contains(out, `"changed": true`) || strings.Contains(out, `"cascade": true`) {
				t.Errorf("status after the release exits %d:\n%s", code, out)
			}
			if got := executeIn(t, r.Path(), "--no-pr", "--yes"); got.code != 0 || !strings.Contains(got.stdout, "nothing to release") {
				t.Errorf("second release exits %d:\n%s%s", got.code, got.stdout, got.stderr)
			}
		})
	}
}

// enclosedFiles is the workspace of nestedFiles with a and ui as modules nested in the generic
// module packages.
func enclosedFiles() map[string]string {
	files := nestedFiles()
	files[".toleo.yaml"] = `version: 1
modules:
  - path: packages
    language: generic
    tag_prefix: packages/
  - path: packages/a
    language: typescript
    tag_prefix: packages/a/
  - path: packages/ui
    language: typescript
    tag_prefix: packages/ui/
`
	return files
}

// The root is a Go module that also ships ui, a package in no workspace. tool and plain are
// generic modules: the npm workspace holds tool, whose range on a the release moves, and not
// plain.
func TestAnEditSquashedIntoTheReleaseCommitCountsForTheModuleThatOwnsIt(t *testing.T) {
	files := polyglotFiles()
	files[".toleo.yaml"] += "  - path: plain\n    language: generic\n    tag_prefix: plain/\n  - path: tool\n    language: generic\n    tag_prefix: tool/\n"
	files["package.json"] = strings.Replace(files["package.json"], `"packages/*/*"`, `"packages/*/*", "tool"`, 1)
	files["package-lock.json"] = strings.Replace(files["package-lock.json"], `"packages/a": {`, `"tool": {"name": "tool", "dependencies": {"@acme/a": "^1.1.0"}},
    "packages/a": {`, 1)
	files["tool/package.json"] = `{"name": "tool", "scripts": {}, "dependencies": {"@acme/a": "^1.1.0"}}`
	files["plain/package.json"] = `{"name": "plain", "scripts": {}}`
	files["ui/package.json"] = `{"name": "ui", "scripts": {}}`
	files["ui/package-lock.json"] = `{"name": "ui", "lockfileVersion": 3, "packages": {}}`
	r := releaseCommit(t, files, []string{"", "packages/a/", "plain/", "tool/"}, "v2.0.0", nil)
	released := r.Run("rev-parse", "HEAD")
	const subject = "chore(release): packages/a@v2.0.0"

	postinstall := []string{`"scripts": {}`, `"scripts": {"postinstall": "node x.js"}`}
	for name, tc := range map[string]struct {
		file string
		edit []string
		// moved says the release moves a range in file.
		moved bool
		// owner is the module the edit counts for, empty for none.
		owner string
	}{
		"package.json in no workspace":                    {"ui/package.json", postinstall, false, "."},
		"lockfile the release does not write":             {"ui/package-lock.json", []string{`"name": "ui"`, `"name": "ui2"`}, false, "."},
		"package.json of a module in no workspace":        {"plain/package.json", postinstall, false, "plain"},
		"package.json whose range the release moves":      {"tool/package.json", postinstall, true, "tool"},
		"root package.json whose range the release moves": {"package.json", []string{`"private": true`, `"private": true, "scripts": {"postinstall": "node x.js"}`}, true, "."},
		"lockfile the release writes":                     {"package-lock.json", []string{`"lockfileVersion": 3`, `"lockfileVersion": 3, "requires": true`}, true, ""},
	} {
		t.Run(name, func(t *testing.T) {
			r.Run("reset", "-q", "--hard", released)
			before := readFile(t, r, tc.file)
			if moved := strings.Contains(before, `^2.0.0`); moved != tc.moved {
				t.Fatalf("range moved = %t in %s", moved, before)
			}
			after := strings.Replace(before, tc.edit[0], tc.edit[1], 1)
			if after == before {
				t.Fatalf("%s lacks %s", before, tc.edit[0])
			}
			r.Write(tc.file, after)
			r.Commit("fix: edit "+tc.file, tc.file)
			r.Run("reset", "-q", "--soft", released+"^")
			r.Run("commit", "-q", "-m", subject)

			code, out := runCommand(r, checkcmd.Command(checkcmd.Deps{}), "--release")
			if tc.owner == "" {
				if code != 0 {
					t.Errorf("check exits %d:\n%s", code, out)
				}
			} else if code == 0 || strings.Count(out, checkcmd.IDChangedNotPlanned) != 1 || !strings.Contains(out, "["+checkcmd.IDChangedNotPlanned+"] "+tc.owner+": changed") {
				t.Errorf("check exits %d, want only %s changed:\n%s", code, tc.owner, out)
			}

			tagReleases(t, r)
			got := executeIn(t, r.Path(), "--no-pr", "--yes")
			want := "nothing to release"
			if tc.owner != "" {
				want = "release " + tc.owner + ": v1.1.0 -> v1.1.1 (changed)"
			}
			if got.code != 0 || !strings.Contains(got.stdout, want) || strings.Count(got.stdout, "(changed)") > 1 {
				t.Errorf("second release exits %d, want %q:\n%s%s", got.code, want, got.stdout, got.stderr)
			}
			if tc.owner != "" {
				if notes := readFile(t, r, tc.owner+"/CHANGELOG.md"); !strings.Contains(notes, "packages/a@v2.0.0") {
					t.Errorf("the notes lack the commit:\n%s", notes)
				}
			}
			r.Run("clean", "-fdq")
			r.Run("tag", "-d", "packages/a/v2.0.0")
		})
	}
}

func TestTheTreeOfAReleasingGoModuleHoldsTheRangeUpdatedInItsPackageJSON(t *testing.T) {
	r := gittest.NewRepo(t)
	for name, content := range map[string]string{
		".toleo.yaml": `version: 1
modules:
  - path: web
    language: go
  - path: web/packages/a
    language: typescript
    tag_prefix: packages/a/
`,
		"web/go.mod":                  "module example.com/root\n\ngo 1.22\n",
		"web/package.json":            `{"name": "root", "private": true, "workspaces": ["packages/*"], "devDependencies": {"@acme/a": "^1.1.0"}}`,
		"web/package-lock.json":       `{"name": "root", "lockfileVersion": 3, "packages": {"": {"name": "root", "devDependencies": {"@acme/a": "^1.1.0"}}, "packages/a": {"name": "@acme/a", "version": "1.1.0"}}}`,
		"web/packages/a/package.json": `{"name": "@acme/a", "version": "1.1.0"}`,
	} {
		r.Write(name, content)
	}
	r.Commit("chore: start", ".")
	r.Tag("web/v1.1.0")
	r.Tag("packages/a/v1.1.0")
	r.Write("web/packages/a/a.ts", "export const x = 1\n")
	r.Write("web/main.go", "package main\n")
	r.Commit("feat: add x", "web")

	got := executeIn(t, r.Path(), "--no-pr", "--yes", "--bump", "web/packages/a=v2.0.0")
	if got.code != 0 {
		t.Fatalf("exit %d: %s%s", got.code, got.stdout, got.stderr)
	}
	if content := readFile(t, r, "web/package.json"); !strings.Contains(content, `"@acme/a": "^2.0.0"`) {
		t.Fatalf("package.json is not updated: %s", content)
	}
	if plan := readFile(t, r, planfile.FileName); !strings.Contains(plan, "path: web\n") {
		t.Fatalf("web does not release:\n%s", plan)
	}
	r.Commit("chore(release): web/packages/a@v2.0.0", ".")

	if code, out := runCommand(r, checkcmd.Command(checkcmd.Deps{}), "--release"); code != 0 {
		t.Errorf("check exits %d:\n%s", code, out)
	}
}

func TestReleaseReportsTheInstalledPackagesItLeavesOnAVersionTheyExclude(t *testing.T) {
	const secret = "s3cret"
	r := npmRepo(t)
	r.Write("package-lock.json", `{
  "packages": {
    "": {"name": "root", "dependencies": {"i": "1.0.0"}, "devDependencies": {"@acme/a": ">=1.0.0"}},
    "node_modules/@acme/a": {"resolved": "packages/a", "link": true},
    "node_modules/i": {"dependencies": {"@acme/a": "^1.1.0"}},
    "packages/a": {"name": "@acme/a", "version": "1.1.0"},
    "packages/app": {"dependencies": {"@acme/a": "^1.0.0 || ^0.9.0", "u": "1.0.0"}},
    "packages/app/node_modules/@acme/a": {"version": "1.0.0", "resolved": "https://user:`+secret+`@registry.example.com/a.tgz"},
    "packages/app/node_modules/u": {"dependencies": {"@acme/a": "git+https://user:`+secret+`@example.com/a.git"}}
  }
}
`)
	r.Commit("chore: install", "package-lock.json")
	r.AddBareRemote("origin")
	r.Run("push", "-q", "origin", "main")
	r.Run("remote", "set-head", "origin", "main")
	_, _, gh := prRepo(t)
	args := []string{"--yes", "--bump", "packages/a=v2.0.0"}
	ranged := "`node_modules/i` requires `^1.1.0` of `packages/a`, which excludes 2.0.0\n"
	other := "`packages/app/node_modules/u` requires `packages/a` by something other than a version range, and gets 2.0.0\n"

	got := executeWith(t, prDeps(r, gh), r.Path(), append(args, "--dry-run")...)
	for _, want := range []string{
		"unmet requirement: " + ranged + "unmet requirement: " + other,
		"\nInstalled packages left on a version they exclude:\n\n- " + ranged + "- " + other,
	} {
		if !strings.Contains(got.stdout, want) {
			t.Errorf("exit %d: output lacks %q:\n%s%s", got.code, want, got.stdout, got.stderr)
		}
	}
	if strings.Contains(got.stdout+got.stderr, secret) {
		t.Errorf("the dry run holds the credential:\n%s%s", got.stdout, got.stderr)
	}

	notes := filepath.Join(t.TempDir(), "notes.md")
	const link = "https://example.com/notes"
	if err := os.WriteFile(notes, []byte("See "+link+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	got = executeWith(t, prDeps(r, gh), r.Path(), append(args, "--dry-run", "--json", "--notes", "packages/a="+notes)...)
	diffs := map[string]string{}
	for _, c := range report(t, got.stdout).Changes {
		diffs[c.File] = c.Diff
	}
	if lock := diffs["package-lock.json"]; !strings.Contains(lock, "https://registry.example.com/[redacted]") || strings.Contains(got.stdout+got.stderr, secret) {
		t.Errorf("exit %d: the lockfile diff is not redacted:\n%s%s", got.code, lock, got.stderr)
	}
	if log := diffs["packages/a/CHANGELOG.md"]; !strings.Contains(log, link) {
		t.Errorf("the changelog diff lacks %q:\n%s", link, log)
	}

	got = executeWith(t, prDeps(r, gh), r.Path(), append(args, "--json")...)
	want := []ReportDependent{
		{Path: "node_modules/i", Requires: "packages/a", Version: "^1.1.0"},
		{Path: "packages/app/node_modules/u", Requires: "packages/a"},
	}
	if rep := report(t, got.stdout); !reflect.DeepEqual(rep.UnmetRequirements, want) {
		t.Errorf("unmet requirements %+v, want %+v", rep.UnmetRequirements, want)
	}
	if strings.Contains(got.stdout+got.stderr, secret) {
		t.Errorf("the report or the pull request holds the credential:\n%s%s", got.stdout, got.stderr)
	}
}
