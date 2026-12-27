package publish

import (
	"testing"

	"github.com/pedromvgomes/toleo/internal/forge"
	"github.com/pedromvgomes/toleo/internal/forge/forgetest"
	"github.com/pedromvgomes/toleo/internal/git"
	"github.com/pedromvgomes/toleo/internal/output"
	"github.com/pedromvgomes/toleo/internal/planfile"
)

func TestReleasesCarryTheirChannelAndLatest(t *testing.T) {
	r := newRepo()
	res, err := r.determine(t, Options{})
	if err != nil {
		t.Fatal(err)
	}
	tests := map[string]struct {
		version string
		tags    []string
		channel string
		latest  bool
	}{
		"newest stable":                 {"v1.3.0", []string{"v1.2.0"}, "stable", true},
		"tagged already":                {"v1.3.0", []string{"v1.3.0"}, "stable", true},
		"pre-release":                   {"v1.3.0-rc.1", []string{"v1.2.0"}, "beta", false},
		"older than an existing stable": {"v1.1.1", []string{"v1.1.0", "v1.2.0"}, "stable", false},
		"older major":                   {"v1.5.0", []string{"v1.4.0", "v2.0.0"}, "stable", false},
		"newer major":                   {"v2.0.0", []string{"v1.5.0"}, "stable", true},
		"higher pre-release":            {"v1.3.0", []string{"v2.0.0-rc.1"}, "stable", true},
		"floating and nested tags":      {"v1.3.0", []string{"v2", "v1.9", "v3/v9.0.0"}, "stable", true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			var tags []git.Tag
			for _, v := range tt.tags {
				tags = append(tags, git.Tag{Name: "libs/a/" + v})
			}
			f := planfile.File{Releases: []planfile.Release{{Path: "libs/a", Version: tt.version}}}
			got := releases(f, res.Workspace, map[string][]git.Tag{"libs/a": tags})[0]
			if got.Channel != tt.channel || got.Latest != tt.latest {
				t.Errorf("release = %+v, want %s, latest %v", got, tt.channel, tt.latest)
			}
		})
	}
}

func TestStagingAndFinalizingPassTheMarksOfTheRelease(t *testing.T) {
	r := withChangelogs()
	// A higher version of a alone, so only b is the newest of its module.
	r.git.AddTag("libs/a/v1.0.0", r.start)
	gh := forgetest.NewFake()
	d := PublishDeps{Git: r.git, Forge: clientOf(gh), Effects: output.Real{}}
	res, st := r.stagesOf(t, gh)
	if _, err := Assets(d, res, st, AssetDir{FS: assetsFS(), Name: "dist"}, PublishOptions{}); err != nil {
		t.Fatal(err)
	}
	// b gains a higher version between staging and finalizing.
	r.git.AddTag("libs/b/v1.0.0", r.start)
	res, st = r.stagesOf(t, gh)
	if _, err := Finalize(d, res, st, PublishOptions{}); err != nil {
		t.Fatal(err)
	}
	for method, want := range map[string]struct {
		arg   int
		marks []forge.Marks
	}{
		"StageRelease":    {4, []forge.Marks{{}, {Latest: true}}},
		"FinalizeRelease": {1, []forge.Marks{{}, {}}},
	} {
		calls := gh.CallsTo(method)
		if len(calls) != len(want.marks) {
			t.Fatalf("%s calls = %+v", method, calls)
		}
		for i, c := range calls {
			if c.Args[want.arg] != want.marks[i] {
				t.Errorf("%s call %d = %+v, want marks %+v", method, i, c.Args, want.marks[i])
			}
		}
	}
}

func TestABarePublishMarksAPreReleaseAsOne(t *testing.T) {
	r := withChangelogs()
	r.git.SetFile(r.merged, "libs/a/CHANGELOG.md", []byte("## v0.2.0-rc.1\n\n- a\n"))
	f := planfile.File{Version: planfile.SchemaVersion, Releases: []planfile.Release{
		{Path: "libs/a", Module: "example.com/a", Previous: "v0.1.0", Version: "v0.2.0-rc.1", Tree: "tree-a", Reason: planfile.ReasonChanged},
	}}
	res, err := Determine(Deps{FS: planFS(t, f), Git: r.git}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	gh := forgetest.NewFake()
	if _, err := Publish(PublishDeps{Git: r.git, Forge: clientOf(gh), Effects: output.Real{}}, res, PublishOptions{}); err != nil {
		t.Fatal(err)
	}
	want := forge.Marks{Prerelease: true}
	if got := gh.CallsTo("PublishRelease"); len(got) != 1 || got[0].Args[4] != want {
		t.Errorf("PublishRelease calls = %+v, want marks %+v", got, want)
	}
}
