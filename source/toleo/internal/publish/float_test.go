package publish

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"

	"golang.org/x/mod/semver"

	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/git/gittest"
	"github.com/pedromvgomes/toleo/internal/github"
	"github.com/pedromvgomes/toleo/internal/github/githubtest"
	"github.com/pedromvgomes/toleo/internal/output"
	"github.com/pedromvgomes/toleo/internal/planfile"
	"github.com/pedromvgomes/toleo/internal/workspace"
)

// floatModule is one module of a float fixture: its directory and tag
// prefix, whether it floats its major tag, the version it releases, the
// version tags it has before the release, and the floating tags that point at
// the starting commit.
type floatModule struct {
	dir, prefix string
	float       bool
	version     string
	existing    []string
	floating    []string
}

// modulePath is the module path the module declares: its directory under
// example.com, with the /vN major suffix the released version requires from
// v2 on.
func (m floatModule) modulePath() string {
	path := "example.com/" + m.dir
	if semver.Compare(semver.Major(m.version), "v2") >= 0 {
		path += "/" + semver.Major(m.version)
	}
	return path
}

// newFloatFixture returns a repository of independent modules, each tagged as
// mods say at a starting commit, whose plan releases every module and is
// merged by a commit that a README commit follows. The tags are pushed to
// origin with main. start is the starting commit.
func newFloatFixture(t *testing.T, mods ...floatModule) (f fixture, start string) {
	t.Helper()
	r := gittest.NewRepo(t)
	cfg := "version: 1\nmodules:\n"
	for _, m := range mods {
		cfg += "  - path: " + m.dir + "\n    language: go\n    tag_prefix: \"" + m.prefix + "\"\n"
		if m.float {
			cfg += "    float_major: true\n"
		}
		r.Write(m.dir+"/go.mod", "module "+m.modulePath()+"\n\ngo 1.22\n")
	}
	r.Write(".toleo.yaml", cfg)
	start = r.Commit("chore: start", ".")
	for _, m := range mods {
		for _, v := range m.existing {
			r.Tag(m.prefix + v)
		}
		for _, v := range m.floating {
			r.AnnotatedTag(m.prefix+v, "floating "+v)
		}
	}

	plan := planfile.File{Version: planfile.SchemaVersion}
	for _, m := range mods {
		r.Write(m.dir+"/a.go", "package a\n")
		r.Write(m.dir+"/CHANGELOG.md", "# Changelog\n\n## "+m.version+" - 2026-12-01\n\n### Features\n\n- add a\n")
	}
	r.Commit("feat: add a", ".")
	for _, m := range mods {
		prev := ""
		if len(m.existing) > 0 {
			prev = m.existing[len(m.existing)-1]
		}
		plan.Releases = append(plan.Releases, planfile.Release{Path: m.dir, Module: m.modulePath(), Previous: prev,
			Version: m.version, Level: 0, Tree: r.Run("rev-parse", "HEAD:"+m.dir), Reason: planfile.ReasonChanged})
	}
	writePlan(t, r, plan)
	merged := r.Commit("chore(release): plan", planfile.FileName)
	r.Write("README.md", "# repo\n")
	r.Commit("docs: readme", "README.md")

	remote := r.AddBareRemote("origin")
	r.Run("push", "-q", "origin", "main")
	r.Run("push", "-q", "origin", "--tags")
	return fixture{repo: r, remote: remote, gh: githubtest.NewFake(), merged: merged}, start
}

func TestPublishMovesTheFloatingMajorTagOfAReleasedModule(t *testing.T) {
	f, start := newFloatFixture(t,
		floatModule{dir: "libs/c", prefix: "", float: true, version: "v1.3.0", existing: []string{"v1.2.0"}, floating: []string{"v1"}},
		floatModule{dir: "libs/a", prefix: "libs/a/", float: true, version: "v2.0.1",
			existing: []string{"v1.5.0", "v2.0.0"}, floating: []string{"v1", "v2"}},
	)
	got := f.run(t, "--json")
	if got.code != 0 {
		t.Fatalf("exit code = %d, stdout %q, stderr %q", got.code, got.stdout, got.stderr)
	}
	for tag, want := range map[string]string{
		"v1":            f.merged,
		"v1.3.0":        f.merged,
		"libs/a/v2":     f.merged,
		"libs/a/v2.0.1": f.merged,
		"libs/a/v1":     start,
	} {
		if at := f.remoteTag(tag); at != want {
			t.Errorf("%s on origin is at %q, want %q", tag, at, want)
		}
	}
	for _, tag := range []string{"v1", "libs/a/v2"} {
		if typ := f.repo.Run("cat-file", "-t", tag); typ != "tag" {
			t.Errorf("%s is a %s, want an annotated tag", tag, typ)
		}
	}
	for _, want := range []string{
		`"floated": [`, `"tag": "libs/a/v2"`, `"tag": "v1"`, `"commit": "` + f.merged + `"`,
	} {
		if !strings.Contains(got.stdout, want) {
			t.Errorf("stdout lacks %s:\n%s", want, got.stdout)
		}
	}
}

func TestPublishPrintsAFloatedTagInHumanOutput(t *testing.T) {
	f, _ := newFloatFixture(t,
		floatModule{dir: "libs/a", prefix: "libs/a/", float: true, version: "v1.0.0"})
	got := f.run(t)
	if got.code != 0 || !strings.Contains(got.stdout, "moved the floating tag libs/a/v1 to "+f.merged+"\n") {
		t.Errorf("run = %+v, want the floated tag printed", got)
	}
	if at := f.remoteTag("libs/a/v1"); at != f.merged {
		t.Errorf("libs/a/v1 on origin is at %q, want %s", at, f.merged)
	}
}

func TestPublishMovesNoFloatingTagForAZeroVersionAPreReleaseOrAModuleThatDoesNotFloat(t *testing.T) {
	f, start := newFloatFixture(t,
		floatModule{dir: "libs/a", prefix: "libs/a/", float: true, version: "v0.2.0", existing: []string{"v0.1.0"}},
		floatModule{dir: "libs/b", prefix: "libs/b/", float: true, version: "v1.1.0-rc.1",
			existing: []string{"v1.0.0"}, floating: []string{"v1"}},
		floatModule{dir: "libs/c", prefix: "libs/c/", float: false, version: "v1.1.0",
			existing: []string{"v1.0.0"}, floating: []string{"v1"}},
	)
	got := f.run(t, "--json")
	if got.code != 0 {
		t.Fatalf("exit code = %d, stdout %q, stderr %q", got.code, got.stdout, got.stderr)
	}
	for tag, want := range map[string]string{
		"libs/a/v0":          "",
		"libs/a/v0.2.0":      f.merged,
		"libs/b/v1":          start,
		"libs/b/v1.1.0-rc.1": f.merged,
		"libs/c/v1":          start,
		"libs/c/v1.1.0":      f.merged,
	} {
		if at := f.remoteTag(tag); at != want {
			t.Errorf("%s on origin is at %q, want %q", tag, at, want)
		}
	}
	if !strings.Contains(got.stdout, `"floated": []`) {
		t.Errorf("stdout = %s, want an empty floated list", got.stdout)
	}
}

func TestPublishDryRunMovesNothingAndReportsTheFloatingTag(t *testing.T) {
	f, start := newFloatFixture(t,
		floatModule{dir: "libs/a", prefix: "libs/a/", float: true, version: "v1.3.0",
			existing: []string{"v1.2.0"}, floating: []string{"v1"}})
	got := f.run(t, "--dry-run", "--json")
	if got.code != 0 {
		t.Fatalf("exit code = %d, stdout %q, stderr %q", got.code, got.stdout, got.stderr)
	}
	if at := f.remoteTag("libs/a/v1"); at != start {
		t.Errorf("libs/a/v1 on origin is at %q, want it left at %s", at, start)
	}
	if at := f.repo.Run("rev-parse", "libs/a/v1^{commit}"); at != start {
		t.Errorf("local libs/a/v1 is at %q, want it left at %s", at, start)
	}
	if want := `"tag": "libs/a/v1"`; !strings.Contains(got.stdout, want) {
		t.Errorf("stdout lacks %s:\n%s", want, got.stdout)
	}
	if want := "would move libs/a/v1 to " + f.merged; !strings.Contains(got.stderr+got.stdout, want) {
		t.Errorf("output lacks %q: stdout %q, stderr %q", want, got.stdout, got.stderr)
	}
}

// floatFake is a Fake repository whose libs/a floats its major tag and whose
// plan releases it at v1.3.0 over v1.2.0, the tag "libs/a/v1" at the first
// commit.
func floatFake(t *testing.T) (r repo, res Result) {
	t.Helper()
	g := gittest.NewFake()
	start := g.AddCommit("chore: start", "", ".toleo.yaml", "libs/a/go.mod")
	g.SetFile(start, ".toleo.yaml", []byte("version: 1\nmodules:\n  - path: libs/a\n    language: go\n    tag_prefix: libs/a/\n    float_major: true\n"))
	g.SetFile(start, "libs/a/go.mod", []byte(goModA))
	g.AddTag("libs/a/v1.2.0", start)
	g.AddTag("libs/a/v1", start)
	merged := g.AddCommit("chore: release", "", planfile.FileName, "libs/a/a.go")
	g.SetFile(merged, "libs/a/CHANGELOG.md", []byte("# Changelog\n\n## v1.3.0 - 2026-12-01\n\n- add a\n"))
	g.SetTreeHash(merged, "libs/a", "tree-a")
	res, err := Determine(Deps{FS: planFS(t, floatPlan()), Git: g}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	return repo{git: g, start: start, merged: merged}, res
}

func (r repo) floatDeps(fx output.Effects) PublishDeps {
	return PublishDeps{Git: r.git, GitHub: func() (github.Client, error) { return githubtest.NewFake(), nil }, Effects: fx}
}

func TestPublishFloatsAfterThePushWithTheReleaseNameAndRunURL(t *testing.T) {
	r, res := floatFake(t)
	out, err := Publish(r.floatDeps(output.Real{}), res, PublishOptions{RunURL: "https://github.com/o/r/actions/runs/7"})
	if err != nil {
		t.Fatal(err)
	}
	wantMoved := []gittest.CreatedTag{{Name: "libs/a/v1", Commit: r.merged, Message: "libs/a v1.3.0\n\nhttps://github.com/o/r/actions/runs/7"}}
	if !reflect.DeepEqual(r.git.MovedTags, wantMoved) {
		t.Errorf("moved tags = %+v, want %+v", r.git.MovedTags, wantMoved)
	}
	wantPush := []gittest.PushedTags{{Remote: "origin", Tags: []string{"libs/a/v1"}}}
	if !reflect.DeepEqual(r.git.ForcePushedTags, wantPush) {
		t.Errorf("forced pushes = %+v, want %+v", r.git.ForcePushedTags, wantPush)
	}
	if want := []gittest.PushedTags{{Remote: "origin", Tags: []string{"libs/a/v1.3.0"}}}; !reflect.DeepEqual(r.git.PushedTags, want) {
		t.Errorf("pushes = %+v, want only the version tag in the unforced push", r.git.PushedTags)
	}
	if want := []Floated{{Tag: "libs/a/v1", Commit: r.merged}}; !reflect.DeepEqual(out.Floated, want) {
		t.Errorf("floated = %+v, want %+v", out.Floated, want)
	}
}

func TestPublishFloatFailureLeavesTheVersionTagsPushed(t *testing.T) {
	for _, step := range []string{"MoveAnnotatedTag", "ForcePushTag"} {
		t.Run(step, func(t *testing.T) {
			r, res := floatFake(t)
			r.git.FailNext(step, errors.New("boom"))
			_, err := Publish(r.floatDeps(output.Real{}), res, PublishOptions{})
			wantCode(t, err, CodeGit, "move the floating tags", "boom", "version tags are pushed",
				"does not retry", "libs/a/v1 to "+r.merged)
			if len(r.git.PushedTags) != 1 || len(r.git.DeletedTags) != 0 {
				t.Errorf("pushes = %+v, deleted = %v, want the version tag pushed and kept", r.git.PushedTags, r.git.DeletedTags)
			}
		})
	}
}

func TestPublishFloatFailureStillMovesTheOtherFloatingTags(t *testing.T) {
	g := gittest.NewFake()
	start := g.AddCommit("chore: start", "", ".toleo.yaml", "libs/a/go.mod", "libs/b/go.mod")
	g.SetFile(start, ".toleo.yaml", []byte("version: 1\nmodules:\n"+
		"  - path: libs/a\n    language: go\n    tag_prefix: libs/a/\n    float_major: true\n"+
		"  - path: libs/b\n    language: go\n    tag_prefix: libs/b/\n    float_major: true\n"))
	g.SetFile(start, "libs/a/go.mod", []byte(goModA))
	g.SetFile(start, "libs/b/go.mod", []byte("module example.com/b\n\ngo 1.22\n"))
	for _, tag := range []string{"libs/a/v1.2.0", "libs/a/v1", "libs/b/v1.2.0", "libs/b/v1"} {
		g.AddTag(tag, start)
	}
	merged := g.AddCommit("chore: release", "", planfile.FileName, "libs/a/a.go", "libs/b/b.go")
	g.SetFile(merged, "libs/a/CHANGELOG.md", []byte("# Changelog\n\n## v1.3.0 - 2026-12-01\n\n- add a\n"))
	g.SetFile(merged, "libs/b/CHANGELOG.md", []byte("# Changelog\n\n## v1.3.0 - 2026-12-01\n\n- add b\n"))
	g.SetTreeHash(merged, "libs/a", "tree-a")
	g.SetTreeHash(merged, "libs/b", "tree-b")
	plan := floatPlan()
	plan.Releases = append(plan.Releases, planfile.Release{Path: "libs/b", Module: "example.com/b", Previous: "v1.2.0",
		Version: "v1.3.0", Level: 0, Tree: "tree-b", Reason: planfile.ReasonChanged})
	res, err := Determine(Deps{FS: planFS(t, plan), Git: g}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	g.FailNext("MoveAnnotatedTag", errors.New("boom"))
	_, err = Publish(repo{git: g}.floatDeps(output.Real{}), res, PublishOptions{})
	wantCode(t, err, CodeGit, "boom", "libs/a/v1 to "+merged, "does not retry", "by hand")
	if strings.Contains(err.Error(), "libs/b/v1") {
		t.Errorf("error = %v, want only the failed tag named", err)
	}
	if len(g.MovedTags) != 1 || g.MovedTags[0].Name != "libs/b/v1" || g.MovedTags[0].Commit != merged {
		t.Errorf("moved tags = %+v, want libs/b/v1 moved after libs/a/v1 failed", g.MovedTags)
	}
}

func TestPublishRerunFloatsNothing(t *testing.T) {
	r, _ := floatFake(t)
	r.git.AddTag("libs/a/v1.3.0", r.merged)
	res, err := Determine(Deps{FS: planFS(t, floatPlan()), Git: r.git}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	out, err := Publish(r.floatDeps(output.Real{}), res, PublishOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if out.Floated == nil || len(out.Floated) != 0 || len(r.git.MovedTags) != 0 {
		t.Errorf("floated = %+v, moved = %+v, want nothing", out.Floated, r.git.MovedTags)
	}
}

func floatPlan() planfile.File {
	return planfile.File{Version: planfile.SchemaVersion, Releases: []planfile.Release{
		{Path: "libs/a", Module: "example.com/a", Previous: "v1.2.0", Version: "v1.3.0", Level: 0, Tree: "tree-a", Reason: planfile.ReasonChanged},
	}}
}

func TestFloatTagDecidesEachConditionIndependently(t *testing.T) {
	tests := []struct {
		name, prefix, version string
		float                 bool
		want                  string
		ok                    bool
	}{
		{name: "float_major off", prefix: "libs/a/", version: "v1.2.3"},
		{name: "float_major off with a major above one", prefix: "libs/a/", version: "v2.0.1"},
		{name: "v0 release", prefix: "libs/a/", version: "v0.2.0", float: true},
		{name: "v0 first release", prefix: "libs/a/", version: "v0.0.1", float: true},
		{name: "v1 pre-release", prefix: "libs/a/", version: "v1.0.0-rc.1", float: true},
		{name: "v2 pre-release", prefix: "libs/a/", version: "v2.0.1-beta.2", float: true},
		{name: "v1.0.0 with a prefix", prefix: "libs/a/", version: "v1.0.0", float: true, want: "libs/a/v1", ok: true},
		{name: "v1.0.0 without a prefix", version: "v1.0.0", float: true, want: "v1", ok: true},
		{name: "v2.0.1 with a prefix", prefix: "libs/a/", version: "v2.0.1", float: true, want: "libs/a/v2", ok: true},
		{name: "v2.0.1 without a prefix", version: "v2.0.1", float: true, want: "v2", ok: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg := config.Config{Modules: []config.Module{{Path: "m", TagPrefix: tt.prefix, FloatMajor: tt.float}}}
			ws, err := workspace.Load(fstest.MapFS{"m/go.mod": {Data: []byte("module example.com/m\n\ngo 1.22\n")}}, cfg)
			if err != nil {
				t.Fatal(err)
			}
			got, ok := floatTag(Result{Workspace: ws}, Release{Path: "m", Version: tt.version})
			if got != tt.want || ok != tt.ok {
				t.Errorf("floatTag = (%q, %v), want (%q, %v)", got, ok, tt.want, tt.ok)
			}
		})
	}
}
