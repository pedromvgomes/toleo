package guard

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"

	cli "go.vipengele.org/cli/core"
	"go.vipengele.org/cli/spec"

	"github.com/toleomoja/toleomoja/internal/checkcmd"
	"github.com/toleomoja/toleomoja/internal/config"
	"github.com/toleomoja/toleomoja/internal/git"
	"github.com/toleomoja/toleomoja/internal/git/gittest"
	"github.com/toleomoja/toleomoja/internal/planfile"
	"github.com/toleomoja/toleomoja/internal/workspace"
)

// context returns a Context over a workspace of a and b, where b requires a at
// bRequire and carries bExtra, with a's tags prefixed "a/" and b's bare.
func context(t *testing.T, bRequire, bExtra string, release bool, files fstest.MapFS) (*checkcmd.Context, *gittest.Fake) {
	t.Helper()
	fsys := fstest.MapFS{
		"a/go.mod": {Data: []byte("module example.com/a\n\ngo 1.26\n")},
		"b/go.mod": {Data: []byte("module example.com/b\n\ngo 1.26\n\nrequire example.com/a " + bRequire + "\n" + bExtra)},
	}
	for name, f := range files {
		fsys[name] = f
	}
	cfg := config.Config{Modules: []config.Module{{Path: "a", TagPrefix: "a/", Fetchable: true}, {Path: "b", Fetchable: true}}}
	ws, err := workspace.Load(fsys, cfg)
	if err != nil {
		t.Fatal(err)
	}
	g := gittest.NewFake()
	g.AddCommit("feat: start", "", "a/go.mod")
	g.AddTag("a/v0.1.0", "HEAD")
	g.AddTag("v1.0.0", "HEAD")
	return &checkcmd.Context{FS: fsys, Config: cfg, Workspace: ws, Git: g, Release: release}, g
}

func planFS(t *testing.T, releases ...planfile.Release) fstest.MapFS {
	t.Helper()
	var b bytes.Buffer
	if err := planfile.Write(&b, planfile.File{Version: planfile.SchemaVersion, Releases: releases}); err != nil {
		t.Fatal(err)
	}
	return fstest.MapFS{planfile.FileName: {Data: b.Bytes()}}
}

func TestRunJudgesEveryModuleAgainstCurrentTagsOffTheReleaseBranch(t *testing.T) {
	c, _ := context(t, "v0.9.0", "replace example.com/a => ../a\n", false, nil)
	got, err := run(c)
	if err != nil {
		t.Fatal(err)
	}
	want := []checkcmd.Finding{
		{ID: LocalPath, Severity: checkcmd.Error, Module: "b", Message: "replace example.com/a => ../a"},
		{ID: ReplaceDirective, Severity: checkcmd.Error, Module: "b", Message: "replace example.com/a => ../a"},
		{ID: UnreleasedDependency, Severity: checkcmd.Error, Module: "b", Message: "require example.com/a v0.9.0"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("findings = %+v, want %+v", got, want)
	}
}

func TestRunPassesATaggedRequireOffTheReleaseBranch(t *testing.T) {
	c, _ := context(t, "v0.1.0", "", false, nil)
	if got, err := run(c); err != nil || got != nil {
		t.Errorf("run = %+v, %v; want no findings", got, err)
	}
}

func TestRunJudgesThePlannedReleasesOnTheReleaseBranch(t *testing.T) {
	plan := planFS(t, planfile.Release{Path: "a", Version: "v0.2.0"}, planfile.Release{Path: "b", Version: "v1.1.0"})
	c, _ := context(t, "v0.1.0", "", true, plan)
	got, err := run(c)
	if err != nil {
		t.Fatal(err)
	}
	want := []checkcmd.Finding{
		{ID: StaleDependency, Severity: checkcmd.Error, Module: "b", Message: "require example.com/a v0.1.0, releasing as v0.2.0"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("findings = %+v, want %+v", got, want)
	}
}

func TestRunOnTheReleaseBranchPassesTheRequireOfThePlannedVersion(t *testing.T) {
	plan := planFS(t, planfile.Release{Path: "a", Version: "v0.2.0"}, planfile.Release{Path: "b", Version: "v1.1.0"})
	c, _ := context(t, "v0.2.0", "", true, plan)
	if got, err := run(c); err != nil || got != nil {
		t.Errorf("run = %+v, %v; want no findings", got, err)
	}
}

func TestRunOnTheReleaseBranchWithoutAPlanFindsNothing(t *testing.T) {
	c, _ := context(t, "v0.9.0", "", true, nil)
	if got, err := run(c); err != nil || got != nil {
		t.Errorf("run = %+v, %v; want no findings", got, err)
	}
}

func TestRunLeavesGoDirectiveLowerToTheBuiltInCheck(t *testing.T) {
	c, _ := context(t, "v0.1.0", "", false, fstest.MapFS{
		"a/go.mod": {Data: []byte("module example.com/a\n\ngo 1.27\n")},
	})
	if got, err := run(c); err != nil || got != nil {
		t.Errorf("run = %+v, %v; want no findings", got, err)
	}
	if v := Check(*c.Workspace, map[string]string{"b": ""}, map[string][]string{"a": {"v0.1.0"}}); len(v) != 1 || v[0].ID != GoDirectiveLower {
		t.Fatalf("Check = %+v, want one %s violation", v, GoDirectiveLower)
	}
}

func TestRunReportsGoDirectiveLowerWhereTheBuiltInCheckSkipsIt(t *testing.T) {
	c, _ := context(t, "v0.1.0", "", false, fstest.MapFS{
		"a/go.mod": {Data: []byte("module example.com/a\n\ngo 1.27\n")},
		"b/go.mod": {Data: []byte("module example.com/b\n\nrequire example.com/a v0.1.0\n")},
	})
	got, err := run(c)
	want := []checkcmd.Finding{{ID: GoDirectiveLower, Severity: checkcmd.Error, Module: "b", Message: "go 1.16 is lower than go 1.27 of example.com/a"}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("run = %+v, %v; want %+v", got, err, want)
	}
}

func TestRunReportsTagsGitCannotList(t *testing.T) {
	c, g := context(t, "v0.1.0", "", false, nil)
	g.FailNext("Tags", errors.New("boom"))
	if _, err := run(c); err == nil || err.Error() != "boom" {
		t.Errorf("err = %v, want boom", err)
	}
}

func TestRegisterAddsTheCheckToToleomojaCheckOnce(t *testing.T) {
	Register()
	Register()
	dir := t.TempDir()
	files := map[string]string{
		".toleomoja.yaml": "version: 1\nmodules:\n  - path: a\n  - path: b\n",
		"a/go.mod":        "module example.com/a\n\ngo 1.26\n",
		"b/go.mod":        "module example.com/b\n\ngo 1.26\n\nreplace example.com/a => ../a\n",
	}
	for name, content := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var stdout, stderr bytes.Buffer
	env := &spec.Env{WorkDir: dir, Stdout: &stdout, Stderr: &stderr, Terminal: func(spec.Stream) bool { return false }}
	app := cli.New(spec.Identity{Name: "toleomoja", Owner: "toleomoja", Repo: "toleomoja", EnvPrefix: "TOLEOMOJA", DirName: "toleomoja"})
	app.Add(checkcmd.Command(checkcmd.Deps{Git: func(string) git.Git { return gittest.NewFake() }}))
	if code := app.ExecuteArgs(env, []string{"check"}); code != 1 {
		t.Errorf("exit %d, stdout %q, stderr %q; want 1", code, stdout.String(), stderr.String())
	}
	if got := strings.Count(stdout.String(), "[replace-directive] b: replace example.com/a => ../a"); got != 1 {
		t.Errorf("replace-directive reported %d times in %q, want once", got, stdout.String())
	}
}
