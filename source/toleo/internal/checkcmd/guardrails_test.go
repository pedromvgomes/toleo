package checkcmd

import (
	"bytes"
	"errors"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/git/gittest"
	"github.com/pedromvgomes/toleo/internal/language"
	"github.com/pedromvgomes/toleo/internal/language/languagetest"
	"github.com/pedromvgomes/toleo/internal/planfile"
	"github.com/pedromvgomes/toleo/internal/workspace"
)

// guardContext returns a Context over a workspace of a and b, where b requires a at bRequire
// and carries bExtra, with a's tags prefixed "a/" and b's bare.
func guardContext(t *testing.T, bRequire, bExtra string, release bool, files fstest.MapFS) (*Context, *gittest.Fake) {
	t.Helper()
	fsys := fstest.MapFS{
		"a/go.mod": {Data: []byte("module example.com/a\n\ngo 1.26\n")},
		"b/go.mod": {Data: []byte("module example.com/b\n\ngo 1.26\n\nrequire example.com/a " + bRequire + "\n" + bExtra)},
	}
	for name, f := range files {
		fsys[name] = f
	}
	cfg := config.Config{Modules: []config.Module{{Path: "a", TagPrefix: "a/"}, {Path: "b"}}}
	ws, err := workspace.Load(fsys, cfg)
	if err != nil {
		t.Fatal(err)
	}
	g := gittest.NewFake()
	g.AddCommit("feat: start", "", "a/go.mod")
	g.AddTag("a/v0.1.0", "HEAD")
	g.AddTag("v1.0.0", "HEAD")
	return &Context{FS: fsys, Config: cfg, Workspace: ws, Git: g, Release: release}, g
}

func planFS(t *testing.T, releases ...planfile.Release) fstest.MapFS {
	t.Helper()
	var b bytes.Buffer
	if err := planfile.Write(&b, planfile.File{Version: planfile.SchemaVersion, Releases: releases}); err != nil {
		t.Fatal(err)
	}
	return fstest.MapFS{planfile.FileName: {Data: b.Bytes()}}
}

func TestGuardrailsJudgeEveryModuleAgainstCurrentTagsOffTheReleaseBranch(t *testing.T) {
	c, _ := guardContext(t, "v0.9.0", "replace example.com/a => ../a\n", false, nil)
	got, err := releaseGuardrails(c)
	if err != nil {
		t.Fatal(err)
	}
	want := []Finding{
		{ID: "local-path", Severity: Error, Module: "b", Message: "replace example.com/a => ../a"},
		{ID: "replace-directive", Severity: Error, Module: "b", Message: "replace example.com/a => ../a"},
		{ID: "unreleased-dependency", Severity: Error, Module: "b", Message: "require example.com/a v0.9.0"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("findings = %+v, want %+v", got, want)
	}
}

func TestGuardrailsPassATaggedRequireOffTheReleaseBranch(t *testing.T) {
	c, _ := guardContext(t, "v0.1.0", "", false, nil)
	if got, err := releaseGuardrails(c); err != nil || got != nil {
		t.Errorf("findings = %+v, %v; want none", got, err)
	}
}

func TestGuardrailsJudgeThePlannedReleasesOnTheReleaseBranch(t *testing.T) {
	plan := planFS(t, planfile.Release{Path: "a", Version: "v0.2.0"}, planfile.Release{Path: "b", Version: "v1.1.0"})
	c, _ := guardContext(t, "v0.1.0", "", true, plan)
	got, err := releaseGuardrails(c)
	if err != nil {
		t.Fatal(err)
	}
	want := []Finding{
		{ID: "stale-dependency", Severity: Error, Module: "b", Message: "require example.com/a v0.1.0, releasing as v0.2.0"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("findings = %+v, want %+v", got, want)
	}
}

func TestGuardrailsPassTheRequireOfThePlannedVersionOnTheReleaseBranch(t *testing.T) {
	plan := planFS(t, planfile.Release{Path: "a", Version: "v0.2.0"}, planfile.Release{Path: "b", Version: "v1.1.0"})
	c, _ := guardContext(t, "v0.2.0", "", true, plan)
	if got, err := releaseGuardrails(c); err != nil || got != nil {
		t.Errorf("findings = %+v, %v; want none", got, err)
	}
}

func TestGuardrailsIgnoreAPlannedModuleOutsideTheWorkspace(t *testing.T) {
	plan := planFS(t, planfile.Release{Path: "z", Version: "v0.2.0"})
	c, _ := guardContext(t, "v0.1.0", "", true, plan)
	if got, err := releaseGuardrails(c); err != nil || got != nil {
		t.Errorf("findings = %+v, %v; want none", got, err)
	}
}

func TestGuardrailsOnTheReleaseBranchWithoutAPlanFindNothing(t *testing.T) {
	c, _ := guardContext(t, "v0.9.0", "", true, nil)
	if got, err := releaseGuardrails(c); err != nil || got != nil {
		t.Errorf("findings = %+v, %v; want none", got, err)
	}
}

func TestGuardrailsLeaveGoDirectiveLowerToTheBuiltInCheck(t *testing.T) {
	c, _ := guardContext(t, "v0.1.0", "", false, fstest.MapFS{
		"a/go.mod": {Data: []byte("module example.com/a\n\ngo 1.27\n")},
	})
	if got, err := releaseGuardrails(c); err != nil || got != nil {
		t.Errorf("findings = %+v, %v; want none", got, err)
	}
	violations, err := check(c, []language.Unit{c.Workspace.Module("b").Unit("")}, map[string][]string{"a": {"v0.1.0"}})
	if err != nil || len(violations) != 1 || violations[0].ID != goDirectiveLowerID {
		t.Fatalf("check = %+v, %v; want one %s violation", violations, err, goDirectiveLowerID)
	}
}

func TestGuardrailsReportGoDirectiveLowerWhereTheBuiltInCheckSkipsIt(t *testing.T) {
	c, _ := guardContext(t, "v0.1.0", "", false, fstest.MapFS{
		"a/go.mod": {Data: []byte("module example.com/a\n\ngo 1.27\n")},
		"b/go.mod": {Data: []byte("module example.com/b\n\nrequire example.com/a v0.1.0\n")},
	})
	got, err := releaseGuardrails(c)
	want := []Finding{{ID: "go-directive-lower", Severity: Error, Module: "b", Message: "go 1.16 is lower than go 1.27 of example.com/a"}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("findings = %+v, %v; want %+v", got, err, want)
	}
}

func TestGuardrailsReportTagsGitCannotList(t *testing.T) {
	c, g := guardContext(t, "v0.1.0", "", false, nil)
	g.FailNext("Tags", errors.New("boom"))
	if _, err := releaseGuardrails(c); err == nil || err.Error() != "boom" {
		t.Errorf("err = %v, want boom", err)
	}
}

func TestGuardrailsNeverJudgeAModuleOfAnotherLanguage(t *testing.T) {
	languagetest.Use(t, languagetest.Stub{})
	fsys := fstest.MapFS{"a/go.mod": {Data: []byte("module example.com/a\n\ngo 1.26\n")}}
	cfg := config.Config{Modules: []config.Module{{Path: "a", TagPrefix: "a/"}, {Path: "s", Language: languagetest.StubName, TagPrefix: "s/"}}}
	ws, err := workspace.Load(fsys, cfg)
	if err != nil {
		t.Fatal(err)
	}
	fsys[planfile.FileName] = planFS(t, planfile.Release{Path: "s", Version: "v1.0.0"})[planfile.FileName]
	for _, release := range []bool{false, true} {
		c := &Context{FS: fsys, Config: cfg, Workspace: ws, Git: gittest.NewFake(), Release: release}
		if got, err := releaseGuardrails(c); err != nil || got != nil {
			t.Errorf("release=%v: findings = %+v, %v; want none", release, got, err)
		}
	}
}

func TestGuardrailsFailForALanguageWithoutStages(t *testing.T) {
	languagetest.Use(t, languagetest.Stub{})
	language.UnregisterStages(languagetest.StubName)
	fsys := fstest.MapFS{}
	cfg := config.Config{Modules: []config.Module{{Path: "s", Language: languagetest.StubName}}}
	ws, err := workspace.Load(fsys, cfg)
	if err != nil {
		t.Fatal(err)
	}
	c := &Context{FS: fsys, Config: cfg, Workspace: ws, Git: gittest.NewFake()}
	if _, err := releaseGuardrails(c); err == nil || !strings.Contains(err.Error(), `"stub"`) {
		t.Errorf("err = %v", err)
	}
	c.Release = true
	c.FS = planFS(t, planfile.Release{Path: "s", Version: "v1.0.0"})
	if _, err := releaseGuardrails(c); err == nil || !strings.Contains(err.Error(), `"stub"`) {
		t.Errorf("release: err = %v", err)
	}
}
