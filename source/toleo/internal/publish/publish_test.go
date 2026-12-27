package publish

import (
	"bytes"
	"errors"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/pedromvgomes/toleo/internal/git/gittest"
	"github.com/pedromvgomes/toleo/internal/output"
	"github.com/pedromvgomes/toleo/internal/planfile"
)

// The workspace: b requires a, so a releases at level 0 and b at level 1.
const toleoYAML = `version: 1
modules:
  - path: libs/a
    language: go
    tag_prefix: libs/a/
  - path: libs/b
    language: go
    tag_prefix: libs/b/
`

const (
	goModA = "module example.com/a\n\ngo 1.22\n"
	goModB = "module example.com/b\n\ngo 1.22\n\nrequire example.com/a v0.2.0\n"
)

// plan releases a and b at v0.2.0, listing b first.
var plan = planfile.File{Version: planfile.SchemaVersion, Releases: []planfile.Release{
	{Path: "libs/b", Module: "example.com/b", Previous: "v0.1.0", Version: "v0.2.0", Level: 1, Tree: "tree-b", Reason: planfile.ReasonCascade},
	{Path: "libs/a", Module: "example.com/a", Previous: "v0.1.0", Version: "v0.2.0", Level: 0, Tree: "tree-a", Reason: planfile.ReasonChanged},
}}

// repo is a Fake whose modules are tagged v0.1.0 at the first commit, whose
// second commit merges the plan and whose third touches only a README, so
// the release commit is not HEAD.
type repo struct {
	git           *gittest.Fake
	start, merged string
}

func newRepo() repo {
	g := gittest.NewFake()
	start := g.AddCommit("chore: start", "", ".toleo.yaml", "libs/a/go.mod", "libs/b/go.mod")
	g.SetFile(start, ".toleo.yaml", []byte(toleoYAML))
	g.SetFile(start, "libs/a/go.mod", []byte(goModA))
	g.SetFile(start, "libs/b/go.mod", []byte("module example.com/b\n\ngo 1.22\n\nrequire example.com/a v0.1.0\n"))
	g.AddTag("libs/a/v0.1.0", start)
	g.AddTag("libs/b/v0.1.0", start)
	merged := g.AddCommit("chore: release", "", planfile.FileName, "libs/a/a.go", "libs/b/go.mod")
	g.SetFile(merged, "libs/b/go.mod", []byte(goModB))
	g.SetTreeHash(merged, "libs/a", "tree-a")
	g.SetTreeHash(merged, "libs/b", "tree-b")
	g.AddCommit("docs: readme", "", "README.md")
	return repo{git: g, start: start, merged: merged}
}

func planFS(t *testing.T, f planfile.File) fstest.MapFS {
	t.Helper()
	var b bytes.Buffer
	if err := planfile.Write(&b, f); err != nil {
		t.Fatal(err)
	}
	return fstest.MapFS{planfile.FileName: {Data: b.Bytes()}}
}

func (r repo) determine(t *testing.T, o Options) (Result, error) {
	t.Helper()
	return Determine(Deps{FS: planFS(t, plan), Git: r.git}, o)
}

// wantCode fails unless err is an *output.Error with code whose message holds
// every one of parts.
func wantCode(t *testing.T, err error, code string, parts ...string) {
	t.Helper()
	var oe *output.Error
	if !errors.As(err, &oe) || oe.Code != code {
		t.Fatalf("error = %#v, want code %q", err, code)
	}
	for _, p := range parts {
		if !strings.Contains(oe.Message, p) {
			t.Errorf("message %q lacks %q", oe.Message, p)
		}
	}
}

func TestPendingReleasesAreOrderedByLevelOnTheReleaseCommit(t *testing.T) {
	r := newRepo()
	res, err := r.determine(t, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Commit != r.merged {
		t.Errorf("commit = %s, want the commit that merged the plan %s", res.Commit, r.merged)
	}
	want := []Release{
		{Path: "libs/a", Module: "example.com/a", Previous: "v0.1.0", Version: "v0.2.0", Level: 0, Tag: "libs/a/v0.2.0", Channel: "stable", Latest: true},
		{Path: "libs/b", Module: "example.com/b", Previous: "v0.1.0", Version: "v0.2.0", Level: 1, Tag: "libs/b/v0.2.0", Channel: "stable", Latest: true},
	}
	if !reflect.DeepEqual(res.Releases, want) || !reflect.DeepEqual(res.Pending(), want) {
		t.Errorf("releases = %+v, pending = %+v, want %+v", res.Releases, res.Pending(), want)
	}
	if res.Workspace == nil || len(res.Config.Modules) != 2 {
		t.Errorf("config = %+v, workspace = %v, want those of the release commit", res.Config, res.Workspace)
	}
}

func TestNothingToReleaseWithoutAPlanOrReleases(t *testing.T) {
	for name, fsys := range map[string]fstest.MapFS{
		"no plan file": {},
		"empty plan":   planFS(t, planfile.File{Version: planfile.SchemaVersion}),
	} {
		t.Run(name, func(t *testing.T) {
			res, err := Determine(Deps{FS: fsys, Git: gittest.NewFake()}, Options{})
			if err != nil {
				t.Fatal(err)
			}
			if res.Commit != "" || res.Releases == nil || len(res.Releases) != 0 || res.Pending() != nil {
				t.Errorf("result = %+v, want nothing to release", res)
			}
		})
	}
}

func TestTagsAtTheReleaseCommitAreDone(t *testing.T) {
	r := newRepo()
	r.git.AddTag("libs/a/v0.2.0", r.merged)
	res, err := r.determine(t, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if !res.Releases[0].Tagged || res.Releases[1].Tagged {
		t.Errorf("releases = %+v, want libs/a tagged and libs/b pending", res.Releases)
	}
	if p := res.Pending(); len(p) != 1 || p[0].Path != "libs/b" {
		t.Errorf("pending = %+v, want libs/b alone", p)
	}
}

func TestEveryTagDoneSkipsDriftAndGuardrails(t *testing.T) {
	r := newRepo()
	r.git.AddTag("libs/a/v0.2.0", r.merged)
	r.git.AddTag("libs/b/v0.2.0", r.merged)
	r.git.SetTreeHash(r.merged, "libs/a", "moved")
	r.git.FailNext("TreeHash", errors.New("not consulted"))
	res, err := r.determine(t, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Commit != r.merged || len(res.Releases) != 2 || res.Pending() != nil {
		t.Errorf("result = %+v, want both releases done at the release commit", res)
	}
}

func TestATagAtAnotherCommitIsAConflict(t *testing.T) {
	r := newRepo()
	r.git.AddTag("libs/a/v0.2.0", r.start)
	_, err := r.determine(t, Options{})
	wantCode(t, err, CodeTagConflict, "libs/a/v0.2.0 exists at "+r.start, r.merged)
}

func TestDriftRefusesTheWholeReleaseNamingEveryModule(t *testing.T) {
	r := newRepo()
	r.git.SetTreeHash(r.merged, "libs/a", "moved-a")
	r.git.SetTreeHash(r.merged, "libs/b", "moved-b")
	_, err := r.determine(t, Options{})
	wantCode(t, err, CodeDrift, "libs/a has tree moved-a, the plan recorded tree-a", "libs/b has tree moved-b, the plan recorded tree-b")
}

func TestGuardrailViolationRefuses(t *testing.T) {
	r := newRepo()
	r.git.SetFile(r.merged, "libs/b/go.mod", []byte("module example.com/b\n\ngo 1.22\n\nrequire example.com/a v0.1.5\n"))
	_, err := r.determine(t, Options{})
	wantCode(t, err, CodeGuard, "[unreleased-dependency] libs/b: require example.com/a v0.1.5")
}

func TestReleaseCommitOffTheBranchRefuses(t *testing.T) {
	r := newRepo()
	r.git.SetBranch("stable", r.start)
	_, err := r.determine(t, Options{Branch: "stable"})
	wantCode(t, err, CodeBranch, r.merged, "stable")
}

func TestInvalidPlansRefuse(t *testing.T) {
	r := newRepo()
	_, err := Determine(Deps{FS: fstest.MapFS{planfile.FileName: {Data: []byte("releases: [")}}, Git: r.git}, Options{})
	wantCode(t, err, CodePlan, planfile.FileName)

	wrong := planfile.File{Version: planfile.SchemaVersion, Releases: []planfile.Release{
		{Path: "libs/a", Module: "example.com/other", Version: "v0.2.0", Tree: "tree-a", Reason: planfile.ReasonChanged},
	}}
	_, err = Determine(Deps{FS: planFS(t, wrong), Git: r.git}, Options{})
	wantCode(t, err, CodePlan, "example.com/other", r.merged)
}

func TestGitFailuresRefuse(t *testing.T) {
	for _, method := range []string{"LastCommitTouching", "IsAncestor", "Tags", "TreeHash"} {
		t.Run(method, func(t *testing.T) {
			r := newRepo()
			r.git.FailNext(method, errors.New("git broke"))
			_, err := r.determine(t, Options{})
			wantCode(t, err, CodeGit, "git broke")
		})
	}
}

func TestConfigAtTheReleaseCommitMustLoad(t *testing.T) {
	r := newRepo()
	r.git.FailNext("ShowFile", errors.New("no such blob"))
	_, err := r.determine(t, Options{})
	wantCode(t, err, CodeConfig, ".toleo.yaml", r.merged, "no such blob")

	r = newRepo()
	r.git.SetFile(r.merged, ".toleo.yaml", []byte("version: 2\n"))
	_, err = r.determine(t, Options{})
	wantCode(t, err, CodeConfig)
}

func TestWorkspaceAtTheReleaseCommitMustLoad(t *testing.T) {
	tests := map[string]struct {
		file, content string
		want          []string
	}{
		"missing go.mod":   {".toleo.yaml", toleoYAML + "  - path: libs/c\n    language: go\n    tag_prefix: libs/c/\n", []string{"libs/c/go.mod"}},
		"invalid go.mod":   {"libs/a/go.mod", "not a go.mod\n", []string{"libs/a"}},
		"invalid bump_on":  {".toleo.yaml", strings.Replace(toleoYAML, "tag_prefix: libs/a/\n", "tag_prefix: libs/a/\n    bump_on: [libs/b]\n", 1), []string{"bump_on libs/b"}},
		"dependency cycle": {"libs/a/go.mod", goModA + "\nrequire example.com/b v0.1.0\n", []string{"cycle"}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			r := newRepo()
			r.git.SetFile(r.merged, tt.file, []byte(tt.content))
			_, err := r.determine(t, Options{})
			wantCode(t, err, CodeWorkspace, tt.want...)
		})
	}
}

// A plan file is valid in any order, so Determine orders its releases itself.
func TestReleasesAreOrderedByLevelThenPathWhateverOrderThePlanListsThem(t *testing.T) {
	g := gittest.NewFake()
	cfg := "version: 1\nmodules:\n  - path: libs/a\n    language: go\n    tag_prefix: libs/a/\n  - path: libs/b\n    language: go\n    tag_prefix: libs/b/\n  - path: libs/c\n    language: go\n    tag_prefix: libs/c/\n"
	merged := g.AddCommit("chore: release", "", ".toleo.yaml", planfile.FileName, "libs/a/go.mod", "libs/b/go.mod", "libs/c/go.mod")
	g.SetFile(merged, ".toleo.yaml", []byte(cfg))
	g.SetFile(merged, "libs/a/go.mod", []byte(goModA))
	g.SetFile(merged, "libs/b/go.mod", []byte(goModB))
	g.SetFile(merged, "libs/c/go.mod", []byte("module example.com/c\n\ngo 1.22\n"))
	for _, tag := range []string{"libs/a/v0.2.0", "libs/b/v0.2.0", "libs/c/v0.2.0"} {
		g.AddTag(tag, merged)
	}
	// b is level 1 and listed first; c and a share level 0 and are listed
	// out of path order.
	yaml := `version: 1
releases:
  - {path: libs/b, module: example.com/b, version: v0.2.0, level: 1, tree: tree-b, reason: cascade}
  - {path: libs/c, module: example.com/c, version: v0.2.0, level: 0, tree: tree-c, reason: changed}
  - {path: libs/a, module: example.com/a, version: v0.2.0, level: 0, tree: tree-a, reason: changed}
`
	res, err := Determine(Deps{FS: fstest.MapFS{planfile.FileName: {Data: []byte(yaml)}}, Git: g}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range res.Releases {
		got = append(got, r.Path)
	}
	if want := []string{"libs/a", "libs/c", "libs/b"}; !reflect.DeepEqual(got, want) {
		t.Errorf("release order = %v, want %v", got, want)
	}
}
