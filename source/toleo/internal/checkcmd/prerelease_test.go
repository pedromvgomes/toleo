package checkcmd

import (
	"strings"
	"testing"
	"testing/fstest"

	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/git/gittest"
	"github.com/pedromvgomes/toleo/internal/planfile"
	"github.com/pedromvgomes/toleo/internal/workspace"
)

// wantGuardrail fails unless the guardrails of c report one finding, of id and
// with message holding part.
func wantGuardrail(t *testing.T, c *Context, id, part string) {
	t.Helper()
	got, err := releaseGuardrails(c)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ID != id || got[0].Severity != Error || !strings.Contains(got[0].Message, part) {
		t.Errorf("findings = %+v, want one %s with %q", got, id, part)
	}
}

func TestGuardrailsRefuseAGoPlanThatDropsTheSiblingOfAPreRelease(t *testing.T) {
	plan := planFS(t, planfile.Release{Path: "b", Version: "v1.1.0"})
	c, g := guardContext(t, "v0.2.0-beta.1", "", true, plan)
	wantGuardrail(t, c, "unreleased-dependency", "require example.com/a v0.2.0-beta.1")

	g.AddTag("a/v0.2.0-beta.1", "HEAD")
	wantGuardrail(t, c, "prerelease-dependency", "release example.com/a as stable too")

	g.AddTag("a/v0.2.0", "HEAD")
	wantGuardrail(t, c, "prerelease-dependency", "move the requirement to v0.2.0 in an ordinary change first")
}

func TestGuardrailsRefuseATypeScriptPlanThatDropsTheSiblingOfAPreRelease(t *testing.T) {
	fsys := planFS(t, planfile.Release{Path: "packages/b", Version: "v1.1.1"})
	for name, content := range map[string]string{
		"package.json":            `{"workspaces": ["packages/*"]}`,
		"package-lock.json":       "{}",
		"packages/a/package.json": `{"name": "a", "version": "1.2.0-beta.1"}`,
		"packages/b/package.json": `{"name": "b", "version": "1.1.1", "dependencies": {"a": "^1.2.0-beta.1"}}`,
	} {
		fsys[name] = &fstest.MapFile{Data: []byte(content)}
	}
	cfg := config.Config{Modules: []config.Module{
		{Path: "packages/a", Language: config.LanguageTypeScript, TagPrefix: "a/"},
		{Path: "packages/b", Language: config.LanguageTypeScript, TagPrefix: "b/"},
	}}
	ws, err := workspace.Load(fstest.MapFS(fsys), cfg)
	if err != nil {
		t.Fatal(err)
	}
	g := gittest.NewFake()
	g.AddCommit("feat: start", "", "packages/a/package.json")
	c := &Context{FS: fsys, Config: cfg, Workspace: ws, Git: g, Release: true}
	wantGuardrail(t, c, "prerelease-dependency", "require a ^1.2.0-beta.1 is on a pre-release: release a as stable too")

	g.AddTag("a/v1.2.0", "HEAD")
	wantGuardrail(t, c, "prerelease-dependency", "move the requirement to v1.2.0 in an ordinary change first")
}
