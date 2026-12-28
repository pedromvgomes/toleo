package publish

import (
	"testing"

	"github.com/pedromvgomes/toleo/internal/git/gittest"
	"github.com/pedromvgomes/toleo/internal/planfile"
)

// onlyB is a plan that releases b alone, as one edited to drop a does.
func onlyB(path, module, previous, version string) planfile.File {
	return planfile.File{Version: planfile.SchemaVersion, Releases: []planfile.Release{
		{Path: path, Module: module, Previous: previous, Version: version, Level: 1, Tree: "tree-b", Reason: planfile.ReasonChanged},
	}}
}

func TestPublishRefusesAStableGoModuleThatRequiresAPreRelease(t *testing.T) {
	r := newRepo()
	r.git.SetFile(r.merged, "libs/b/go.mod", []byte("module example.com/b\n\ngo 1.22\n\nrequire example.com/a v0.2.0-beta.1\n"))
	d := Deps{FS: planFS(t, onlyB("libs/b", "example.com/b", "v0.1.0", "v0.2.0")), Git: r.git}

	_, err := Determine(d, Options{})
	wantCode(t, err, CodeGuard, "[unreleased-dependency] libs/b: require example.com/a v0.2.0-beta.1")

	r.git.AddTag("libs/a/v0.2.0-beta.1", r.start)
	_, err = Determine(d, Options{})
	wantCode(t, err, CodeGuard, "[prerelease-dependency] libs/b: require example.com/a v0.2.0-beta.1", "release example.com/a as stable too")

	r.git.AddTag("libs/a/v0.2.0", r.start)
	_, err = Determine(d, Options{})
	wantCode(t, err, CodeGuard, "move the requirement to v0.2.0 in an ordinary change first")
}

func TestPublishRefusesAStableTypeScriptPackageThatRequiresAPreRelease(t *testing.T) {
	const config = `version: 1
modules:
  - path: packages/a
    language: typescript
    tag_prefix: packages/a/
  - path: packages/b
    language: typescript
    tag_prefix: packages/b/
`
	files := map[string]string{
		".toleo.yaml":             config,
		"package.json":            `{"workspaces": ["packages/*"]}`,
		"package-lock.json":       "{}",
		"packages/a/package.json": `{"name": "a", "version": "1.2.0-beta.1"}`,
		"packages/b/package.json": `{"name": "b", "version": "1.1.1", "dependencies": {"a": "^1.2.0-beta.1"}}`,
	}
	g := gittest.NewFake()
	merged := g.AddCommit("chore: release", "", planfile.FileName)
	for name, content := range files {
		g.SetFile(merged, name, []byte(content))
	}
	g.SetTreeHash(merged, "packages/b", "tree-b")
	d := Deps{FS: planFS(t, onlyB("packages/b", "b", "v1.1.0", "v1.1.1")), Git: g}

	_, err := Determine(d, Options{Branch: "HEAD"})
	wantCode(t, err, CodeGuard, "[prerelease-dependency] packages/b: require a ^1.2.0-beta.1", "release a as stable too")

	g.AddTag("packages/a/v1.2.0", merged)
	_, err = Determine(d, Options{Branch: "HEAD"})
	wantCode(t, err, CodeGuard, "move the requirement to v1.2.0 in an ordinary change first")
}
