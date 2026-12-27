package publish

import (
	"bytes"
	"errors"
	"github.com/pedromvgomes/toleo/internal/forge"
	"reflect"
	"strings"
	"testing"

	"github.com/pedromvgomes/toleo/internal/forge/forgetest"
	"github.com/pedromvgomes/toleo/internal/git/gittest"
	"github.com/pedromvgomes/toleo/internal/output"
	"github.com/pedromvgomes/toleo/internal/planfile"
)

const (
	changelogA = "# Changelog\n\n## v0.2.0 - 2026-12-01\n\n### Features\n\n- add a\n\n## v0.1.0 - 2026-11-01\n\n- start\n"
	changelogB = "# Changelog\n\n## v0.2.0 - 2026-12-01\n\n### Dependencies\n\n- example.com/a v0.2.0\n"
)

// withChangelogs is newRepo with both modules' changelogs at the release
// commit.
func withChangelogs() repo {
	r := newRepo()
	r.git.SetFile(r.merged, "libs/a/CHANGELOG.md", []byte(changelogA))
	r.git.SetFile(r.merged, "libs/b/CHANGELOG.md", []byte(changelogB))
	return r
}

// publishOf determines r's release and publishes it against gh through fx.
func (r repo) publishOf(t *testing.T, gh forge.Forge, fx output.Effects, o PublishOptions) (Outcome, error) {
	t.Helper()
	res, err := r.determine(t, Options{})
	if err != nil {
		t.Fatal(err)
	}
	return Publish(PublishDeps{Git: r.git, Forge: func() (forge.Forge, error) { return gh, nil }, Effects: fx}, res, o)
}

func TestPublishTagsInLevelOrderOnTheReleaseCommitAndPushesOnce(t *testing.T) {
	r := withChangelogs()
	gh := forgetest.NewFake()
	out, err := r.publishOf(t, gh, output.Real{}, PublishOptions{RunURL: "https://github.com/o/r/actions/runs/7"})
	if err != nil {
		t.Fatal(err)
	}
	wantTags := []gittest.CreatedTag{
		{Name: "libs/a/v0.2.0", Commit: r.merged, Message: "libs/a v0.2.0\n\nhttps://github.com/o/r/actions/runs/7"},
		{Name: "libs/b/v0.2.0", Commit: r.merged, Message: "libs/b v0.2.0\n\nhttps://github.com/o/r/actions/runs/7"},
	}
	if !reflect.DeepEqual(r.git.CreatedTags, wantTags) {
		t.Errorf("created tags = %+v, want %+v", r.git.CreatedTags, wantTags)
	}
	wantPush := []gittest.PushedTags{{Remote: "origin", Tags: []string{"libs/a/v0.2.0", "libs/b/v0.2.0"}}}
	if !reflect.DeepEqual(r.git.PushedTags, wantPush) {
		t.Errorf("pushes = %+v, want one atomic push %+v", r.git.PushedTags, wantPush)
	}
	wantCalls := []forgetest.Call{
		{Method: "PublishRelease", Args: []any{"libs/a/v0.2.0", r.merged, "libs/a v0.2.0", "### Features\n\n- add a", forge.Marks{Latest: true}}},
		{Method: "PublishRelease", Args: []any{"libs/b/v0.2.0", r.merged, "libs/b v0.2.0", "### Dependencies\n\n- example.com/a v0.2.0", forge.Marks{Latest: true}}},
	}
	if got := gh.Calls(); !reflect.DeepEqual(got, wantCalls) {
		t.Errorf("GitHub calls = %+v, want %+v", got, wantCalls)
	}
	if len(out.Released) != 2 || len(out.Swept) != 0 ||
		out.Released[0].Tag != "libs/a/v0.2.0" || out.Released[0].ReleaseURL != "https://github.com/fake/repo/releases/tag/libs/a/v0.2.0" ||
		out.Released[1].Tag != "libs/b/v0.2.0" {
		t.Errorf("outcome = %+v, want both tags released with their release URLs", out)
	}
}

func TestPublishWithoutARunURLTagsWithTheNameAlone(t *testing.T) {
	r := withChangelogs()
	if _, err := r.publishOf(t, forgetest.NewFake(), output.Real{}, PublishOptions{}); err != nil {
		t.Fatal(err)
	}
	if m := r.git.CreatedTags[0].Message; m != "libs/a v0.2.0" {
		t.Errorf("message = %q, want the release name alone", m)
	}
}

func TestPublishSweepsAnExistingTagWithoutARelease(t *testing.T) {
	r := withChangelogs()
	r.git.AddTag("libs/a/v0.2.0", r.merged)
	gh := forgetest.NewFake()
	out, err := r.publishOf(t, gh, output.Real{}, PublishOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if want := []gittest.CreatedTag{{Name: "libs/b/v0.2.0", Commit: r.merged, Message: "libs/b v0.2.0"}}; !reflect.DeepEqual(r.git.CreatedTags, want) {
		t.Errorf("created tags = %+v, want libs/b alone", r.git.CreatedTags)
	}
	if len(out.Swept) != 1 || out.Swept[0].Tag != "libs/a/v0.2.0" || out.Swept[0].ReleaseURL == "" ||
		len(out.Released) != 1 || out.Released[0].Tag != "libs/b/v0.2.0" {
		t.Errorf("outcome = %+v, want libs/a swept and libs/b released", out)
	}
	created := gh.CallsTo("PublishRelease")
	if len(created) != 2 || created[0].Args[0] != "libs/a/v0.2.0" || created[0].Args[1] != r.merged || created[0].Args[3] != "### Features\n\n- add a" {
		t.Errorf("PublishRelease calls = %+v, want libs/a's first with its changelog section", created)
	}
}

func TestPublishLeavesTagsWithReleasesAlone(t *testing.T) {
	r := withChangelogs()
	r.git.AddTag("libs/a/v0.2.0", r.merged)
	r.git.AddTag("libs/b/v0.2.0", r.merged)
	gh := forgetest.NewFake()
	for _, tag := range []string{"libs/a/v0.2.0", "libs/b/v0.2.0"} {
		if _, err := gh.PublishRelease(tag, r.merged, tag, "", forge.Marks{Latest: true}); err != nil {
			t.Fatal(err)
		}
	}
	out, err := r.publishOf(t, gh, output.Real{}, PublishOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Released) != 0 || len(out.Swept) != 0 || out.Released == nil || out.Swept == nil {
		t.Errorf("outcome = %+v, want empty lists", out)
	}
	if len(r.git.CreatedTags) != 0 || len(r.git.PushedTags) != 0 || len(gh.CallsTo("PublishRelease")) != 2 {
		t.Errorf("tags %+v, pushes %+v, releases %+v: want nothing more created", r.git.CreatedTags, r.git.PushedTags, gh.CallsTo("PublishRelease"))
	}
}

func TestPublishWithNothingPlannedNeverReachesGitHub(t *testing.T) {
	out, err := Publish(PublishDeps{
		Git:     gittest.NewFake(),
		Forge:   func() (forge.Forge, error) { return nil, errors.New("must not be called") },
		Effects: output.Real{},
	}, Result{Releases: []Release{}}, PublishOptions{})
	if err != nil || out.Released == nil || out.Swept == nil || len(out.Released)+len(out.Swept) != 0 {
		t.Errorf("Publish = %+v, %v; want nothing done", out, err)
	}
}

func TestPublishDryRunChangesNothing(t *testing.T) {
	r := withChangelogs()
	r.git.AddTag("libs/a/v0.2.0", r.merged)
	gh := forgetest.NewFake()
	var printed bytes.Buffer
	out, err := r.publishOf(t, gh, output.NewDryRun(&printed), PublishOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.git.CreatedTags) != 0 || len(r.git.PushedTags) != 0 {
		t.Errorf("tags %+v, pushes %+v: want none in a dry run", r.git.CreatedTags, r.git.PushedTags)
	}
	for _, c := range gh.Calls() {
		if c.Method != "FindRelease" {
			t.Errorf("GitHub call %+v in a dry run, want reads only", c)
		}
	}
	want := "would tag libs/b/v0.2.0 at " + r.merged + "\n" +
		"would push libs/b/v0.2.0 to origin\n" +
		"would create release \"libs/a v0.2.0\" for libs/a/v0.2.0\n" +
		"would create release \"libs/b v0.2.0\" for libs/b/v0.2.0\n"
	if printed.String() != want {
		t.Errorf("printed %q, want %q", printed.String(), want)
	}
	if len(out.Swept) != 1 || out.Swept[0].ReleaseURL != "" || len(out.Released) != 1 || out.Released[0].ReleaseURL != "" {
		t.Errorf("outcome = %+v, want libs/a swept and libs/b released without URLs", out)
	}
}

// TestPublishChangesNothingWhenALookupFails runs with libs/a tagged and
// libs/b pending, so every lookup precedes a change that must not happen.
func TestPublishChangesNothingWhenALookupFails(t *testing.T) {
	tests := map[string]struct {
		setup func(r repo, gh *forgetest.Fake)
		code  string
		parts []string
	}{
		"release lookup": {
			setup: func(_ repo, gh *forgetest.Fake) { gh.Fail("FindRelease", errors.New("rate limited")) },
			code:  CodeGitHub,
			parts: []string{"libs/a/v0.2.0", "rate limited"},
		},
		"missing changelog": {
			setup: func(r repo, _ *forgetest.Fake) { r.git.FailNext("ShowFile", errors.New("no such path")) },
			code:  CodeNotes,
			parts: []string{"libs/a/CHANGELOG.md", "no such path"},
		},
		"missing section": {
			setup: func(r repo, _ *forgetest.Fake) {
				r.git.SetFile(r.merged, "libs/b/CHANGELOG.md", []byte("# Changelog\n\n## v0.1.0\n"))
			},
			code:  CodeNotes,
			parts: []string{"libs/b/CHANGELOG.md", "v0.2.0"},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			r := withChangelogs()
			r.git.AddTag("libs/a/v0.2.0", r.merged)
			gh := forgetest.NewFake()
			res, err := r.determine(t, Options{})
			if err != nil {
				t.Fatal(err)
			}
			tt.setup(r, gh)
			_, err = Publish(PublishDeps{Git: r.git, Forge: func() (forge.Forge, error) { return gh, nil }, Effects: output.Real{}}, res, PublishOptions{})
			wantCode(t, err, tt.code, tt.parts...)
			if len(r.git.CreatedTags) != 0 || len(gh.CallsTo("PublishRelease")) != 0 {
				t.Errorf("tags %+v, releases %+v: want nothing changed", r.git.CreatedTags, gh.CallsTo("PublishRelease"))
			}
		})
	}
}

func TestPublishReportsAGitHubClientThatCannotBeBuilt(t *testing.T) {
	r := withChangelogs()
	res, err := r.determine(t, Options{})
	if err != nil {
		t.Fatal(err)
	}
	_, err = Publish(PublishDeps{Git: r.git, Forge: func() (forge.Forge, error) { return nil, errors.New("no token") }, Effects: output.Real{}}, res, PublishOptions{})
	wantCode(t, err, CodeGitHub, "no token")
	if len(r.git.CreatedTags) != 0 {
		t.Errorf("created tags = %+v, want none", r.git.CreatedTags)
	}
}

func TestPublishReportsAFailingChange(t *testing.T) {
	tests := map[string]struct {
		fail  func(r repo, gh *forgetest.Fake)
		code  string
		parts []string
	}{
		"tag":     {func(r repo, _ *forgetest.Fake) { r.git.FailNext("CreateAnnotatedTag", errors.New("tag refused")) }, CodeGit, []string{"tag refused"}},
		"push":    {func(r repo, _ *forgetest.Fake) { r.git.FailNext("PushTags", errors.New("push rejected")) }, CodeGit, []string{"push rejected"}},
		"release": {func(_ repo, gh *forgetest.Fake) { gh.Fail("PublishRelease", errors.New("forbidden")) }, CodeGitHub, []string{"libs/a/v0.2.0", "forbidden", "next run"}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			r := withChangelogs()
			gh := forgetest.NewFake()
			tt.fail(r, gh)
			_, err := r.publishOf(t, gh, output.Real{}, PublishOptions{})
			wantCode(t, err, tt.code, tt.parts...)
		})
	}
}

// failingTag is a git whose CreateAnnotatedTag fails for the tag called name.
type failingTag struct {
	*gittest.Fake
	name string
}

func (g failingTag) CreateAnnotatedTag(name, rev, message string) error {
	if name == g.name {
		return errors.New("tag refused")
	}
	return g.Fake.CreateAnnotatedTag(name, rev, message)
}

func TestPublishDeletesTheTagsItCreatedWhenTaggingOrPushingFails(t *testing.T) {
	tests := map[string]struct {
		failTag  string
		failPush bool
		// deleted are the tags the run created before the failure.
		deleted []string
		part    string
	}{
		"first tag":  {failTag: "libs/a/v0.2.0", part: "tag refused"},
		"second tag": {failTag: "libs/b/v0.2.0", deleted: []string{"libs/a/v0.2.0"}, part: "tag refused"},
		"push":       {failPush: true, deleted: []string{"libs/a/v0.2.0", "libs/b/v0.2.0"}, part: "push rejected"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			r := withChangelogs()
			gh := forgetest.NewFake()
			res, err := r.determine(t, Options{})
			if err != nil {
				t.Fatal(err)
			}
			if tt.failPush {
				r.git.FailNext("PushTags", errors.New("push rejected"))
			}
			g := failingTag{Fake: r.git, name: tt.failTag}
			_, err = Publish(PublishDeps{Git: g, Forge: func() (forge.Forge, error) { return gh, nil }, Effects: output.Real{}}, res, PublishOptions{})
			wantCode(t, err, CodeGit, tt.part)
			if !reflect.DeepEqual(r.git.DeletedTags, tt.deleted) {
				t.Errorf("deleted tags = %v, want %v", r.git.DeletedTags, tt.deleted)
			}
			again, err := r.determine(t, Options{})
			if err != nil || len(again.Pending()) != 2 {
				t.Errorf("next run finds %+v, %v; want both releases pending", again.Releases, err)
			}
			if n := len(gh.CallsTo("PublishRelease")); n != 0 {
				t.Errorf("PublishRelease calls = %d, want none", n)
			}
		})
	}
}

func TestPublishNamesTheTagsItCannotDeleteAfterAFailedPush(t *testing.T) {
	r := withChangelogs()
	r.git.FailNext("PushTags", errors.New("push rejected"))
	r.git.FailNext("DeleteTag", errors.New("locked"))
	_, err := r.publishOf(t, forgetest.NewFake(), output.Real{}, PublishOptions{})
	wantCode(t, err, CodeGit, "push rejected", "libs/a/v0.2.0 (locked)", "delete them before the next run")
	var oe *output.Error
	if errors.As(err, &oe) && strings.Contains(oe.Message, "libs/b/v0.2.0") {
		t.Errorf("message %q names libs/b/v0.2.0, which was deleted", oe.Message)
	}
	if want := []string{"libs/b/v0.2.0"}; !reflect.DeepEqual(r.git.DeletedTags, want) {
		t.Errorf("deleted tags = %v, want %v", r.git.DeletedTags, want)
	}
}

func TestPublishReportsAFailingDryRunWriter(t *testing.T) {
	r := withChangelogs()
	_, err := r.publishOf(t, forgetest.NewFake(), output.NewDryRun(failWriter{}), PublishOptions{})
	wantCode(t, err, CodeGit, "disk full")

	r = withChangelogs()
	r.git.AddTag("libs/a/v0.2.0", r.merged)
	r.git.AddTag("libs/b/v0.2.0", r.merged)
	_, err = r.publishOf(t, forgetest.NewFake(), output.NewDryRun(failWriter{}), PublishOptions{})
	if err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Errorf("err = %v, want the writer's failure", err)
	}
}

// failWriter is a writer that always fails.
type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, errors.New("disk full") }

func TestReleaseNotesReturnNoBodyWithAnError(t *testing.T) {
	rel := Release{Path: "libs/a", Version: "v0.2.0"}
	tests := map[string]func(r repo){
		"unreadable changelog": func(r repo) { r.git.FailNext("ShowFile", errors.New("no such path")) },
		"missing section": func(r repo) {
			r.git.SetFile(r.merged, "libs/a/CHANGELOG.md", []byte("# Changelog\n\n## v0.1.0\n"))
		},
	}
	for name, setup := range tests {
		t.Run(name, func(t *testing.T) {
			r := withChangelogs()
			setup(r)
			body, err := releaseNotes(r.git, r.merged, rel)
			wantCode(t, err, CodeNotes, "libs/a/CHANGELOG.md")
			if body != "" {
				t.Errorf("body = %q, want empty", body)
			}
		})
	}
}

func TestPublishTagsAGenericModuleAndCreatesItsRelease(t *testing.T) {
	g := gittest.NewFake()
	cfg := "version: 1\nmodules:\n  - path: libs/a\n    language: go\n    tag_prefix: libs/a/\n  - path: docs\n    language: generic\n    tag_prefix: docs/\n"
	start := g.AddCommit("chore: start", "", ".toleo.yaml", "libs/a/go.mod", "docs/index.md")
	g.SetFile(start, ".toleo.yaml", []byte(cfg))
	g.SetFile(start, "libs/a/go.mod", []byte(goModA))
	g.AddTag("libs/a/v0.1.0", start)
	g.AddTag("docs/v2.0.0", start)
	merged := g.AddCommit("chore: release", "", planfile.FileName, "docs/more.md", "docs/CHANGELOG.md")
	g.SetFile(merged, "docs/CHANGELOG.md", []byte("# Changelog\n\n## v2.1.0 - 2026-12-01\n\n### Features\n\n- more docs\n"))
	g.SetTreeHash(merged, "docs", "tree-docs")
	f := planfile.File{Version: planfile.SchemaVersion, Releases: []planfile.Release{
		{Path: "docs", Module: "docs", Previous: "v2.0.0", Version: "v2.1.0", Level: 0, Tree: "tree-docs", Reason: planfile.ReasonChanged},
	}}

	res, err := Determine(Deps{FS: planFS(t, f), Git: g}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	gh := forgetest.NewFake()
	out, err := Publish(PublishDeps{Git: g, Forge: func() (forge.Forge, error) { return gh, nil }, Effects: output.Real{}}, res, PublishOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if want := []gittest.CreatedTag{{Name: "docs/v2.1.0", Commit: merged, Message: "docs v2.1.0"}}; !reflect.DeepEqual(g.CreatedTags, want) {
		t.Errorf("created tags = %+v, want %+v", g.CreatedTags, want)
	}
	wantCalls := []forgetest.Call{{Method: "PublishRelease", Args: []any{"docs/v2.1.0", merged, "docs v2.1.0", "### Features\n\n- more docs", forge.Marks{Latest: true}}}}
	if got := gh.Calls(); !reflect.DeepEqual(got, wantCalls) {
		t.Errorf("GitHub calls = %+v, want %+v", got, wantCalls)
	}
	if len(out.Released) != 1 || out.Released[0].Tag != "docs/v2.1.0" {
		t.Errorf("outcome = %+v, want the docs release", out)
	}
}
