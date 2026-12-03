package publish

import (
	"bytes"
	"errors"
	"io/fs"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/toleomoja/toleomoja/internal/git/gittest"
	"github.com/toleomoja/toleomoja/internal/github"
	"github.com/toleomoja/toleomoja/internal/github/githubtest"
	"github.com/toleomoja/toleomoja/internal/output"
)

// noClient is a client builder that fails the test it is called in.
func noClient(t *testing.T) func() (github.Client, error) {
	return func() (github.Client, error) {
		t.Error("the GitHub client was built")
		return nil, errors.New("must not be called")
	}
}

// clientOf returns a builder of gh.
func clientOf(gh github.Client) func() (github.Client, error) {
	return func() (github.Client, error) { return gh, nil }
}

// stagesOf determines r's release and plans it against gh.
func (r repo) stagesOf(t *testing.T, gh github.Client) (Result, Stages) {
	t.Helper()
	res, err := r.determine(t, Options{})
	if err != nil {
		t.Fatal(err)
	}
	st, err := Plan(clientOf(gh), res)
	if err != nil {
		t.Fatal(err)
	}
	return res, st
}

// tagsOf returns the tags of rels.
func tagsOf(rels []Release) []string {
	out := []string{}
	for _, r := range rels {
		out = append(out, r.Tag)
	}
	return out
}

func TestPlanOfAnUntaggedPlanIsAllPendingAndNeverReachesGitHub(t *testing.T) {
	r := withChangelogs()
	res, err := r.determine(t, Options{})
	if err != nil {
		t.Fatal(err)
	}
	st, err := Plan(noClient(t), res)
	if err != nil {
		t.Fatal(err)
	}
	if got := tagsOf(st.Pending); !reflect.DeepEqual(got, []string{"libs/a/v0.2.0", "libs/b/v0.2.0"}) || st.Unfinished == nil || len(st.Unfinished) != 0 {
		t.Errorf("stages = %+v, want both pending and nothing unfinished", st)
	}
}

func TestPlanCountsADraftOrMissingReleaseAsUnfinished(t *testing.T) {
	tests := map[string]struct {
		draft, published []string
		want             []string
	}{
		"missing":   {want: []string{"libs/a/v0.2.0", "libs/b/v0.2.0"}},
		"draft":     {draft: []string{"libs/a/v0.2.0"}, want: []string{"libs/a/v0.2.0", "libs/b/v0.2.0"}},
		"published": {published: []string{"libs/a/v0.2.0"}, want: []string{"libs/b/v0.2.0"}},
		"all done":  {published: []string{"libs/a/v0.2.0", "libs/b/v0.2.0"}, want: []string{}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			r := withChangelogs()
			r.git.AddTag("libs/a/v0.2.0", r.merged)
			r.git.AddTag("libs/b/v0.2.0", r.merged)
			gh := githubtest.NewFake()
			for _, tag := range tt.draft {
				_, _ = gh.CreateRelease(tag, r.merged, tag, "", true)
			}
			for _, tag := range tt.published {
				_, _ = gh.CreateRelease(tag, r.merged, tag, "", false)
			}
			_, st := r.stagesOf(t, gh)
			if got := tagsOf(st.Unfinished); !reflect.DeepEqual(got, tt.want) || len(st.Pending) != 0 {
				t.Errorf("unfinished = %v, pending %+v; want %v and none pending", got, st.Pending, tt.want)
			}
			for _, tag := range tt.draft {
				if st.found[tag] == nil || !st.found[tag].Draft {
					t.Errorf("found[%s] = %+v, want its draft", tag, st.found[tag])
				}
			}
			for _, c := range gh.Calls()[len(tt.draft)+len(tt.published):] {
				if c.Method != "FindRelease" {
					t.Errorf("call %+v, want lookups only", c)
				}
			}
		})
	}
}

func TestPlanFailsWhenGitHubCannotBeReached(t *testing.T) {
	r := withChangelogs()
	r.git.AddTag("libs/a/v0.2.0", r.merged)
	res, err := r.determine(t, Options{})
	if err != nil {
		t.Fatal(err)
	}
	_, err = Plan(func() (github.Client, error) { return nil, errors.New("no token") }, res)
	wantCode(t, err, CodeGitHub, "no token")

	gh := githubtest.NewFake()
	gh.Fail("FindRelease", errors.New("rate limited"))
	_, err = Plan(clientOf(gh), res)
	wantCode(t, err, CodeGitHub, "libs/a/v0.2.0", "rate limited")
}

func TestOnlyNarrowsTheUnfinishedReleasesToTags(t *testing.T) {
	r := withChangelogs()
	r.git.AddTag("libs/a/v0.2.0", r.merged)
	gh := githubtest.NewFake()
	res, st := r.stagesOf(t, gh)

	same, err := st.only(res, nil)
	if err != nil || !reflect.DeepEqual(same, st) {
		t.Errorf("only(nil) = %+v, %v; want the stages unchanged", same, err)
	}
	got, err := st.only(res, []string{"libs/a/v0.2.0"})
	if err != nil || !reflect.DeepEqual(tagsOf(got.Unfinished), []string{"libs/a/v0.2.0"}) {
		t.Errorf("only(a) = %+v, %v", got, err)
	}
	_, err = st.only(res, []string{"libs/b/v0.2.0"})
	wantCode(t, err, CodeUsage, "libs/b/v0.2.0", "no tag yet")
	_, err = st.only(res, []string{"libs/c/v1.0.0"})
	wantCode(t, err, CodeUsage, "libs/c/v1.0.0", "does not release")

	if _, err := gh.CreateRelease("libs/a/v0.2.0", r.merged, "a", "", false); err != nil {
		t.Fatal(err)
	}
	res, st = r.stagesOf(t, gh)
	got, err = st.only(res, []string{"libs/a/v0.2.0"})
	if err != nil || got.Unfinished == nil || len(got.Unfinished) != 0 {
		t.Errorf("only(published a) = %+v, %v; want nothing left and no error", got, err)
	}
}

// assetsFS holds a.json and a file without an extension for libs/a, and
// nothing for libs/b.
func assetsFS() fstest.MapFS {
	return fstest.MapFS{
		"libs/a/v0.2.0/a.json": {Data: []byte(`{"a":1}`)},
		"libs/a/v0.2.0/bin":    {Data: []byte("binary")},
	}
}

func TestAssetsTagsDraftsAndAttachesWithoutPublishing(t *testing.T) {
	r := withChangelogs()
	gh := githubtest.NewFake()
	res, st := r.stagesOf(t, gh)
	out, err := Assets(PublishDeps{Git: r.git, GitHub: clientOf(gh), Effects: output.Real{}}, res, st,
		AssetDir{FS: assetsFS(), Name: "dist"}, PublishOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if want := []gittest.PushedTags{{Remote: "origin", Tags: []string{"libs/a/v0.2.0", "libs/b/v0.2.0"}}}; !reflect.DeepEqual(r.git.PushedTags, want) {
		t.Errorf("pushes = %+v, want %+v", r.git.PushedTags, want)
	}
	wantCalls := []githubtest.Call{
		{Method: "CreateRelease", Args: []any{"libs/a/v0.2.0", r.merged, "libs/a v0.2.0", "### Features\n\n- add a", true}},
		{Method: "UploadAsset", Args: []any{int64(1), "a.json", "application/json"}},
		{Method: "UploadAsset", Args: []any{int64(1), "bin", "application/octet-stream"}},
		{Method: "CreateRelease", Args: []any{"libs/b/v0.2.0", r.merged, "libs/b v0.2.0", "### Dependencies\n\n- example.com/a v0.2.0", true}},
	}
	if got := gh.Calls(); !reflect.DeepEqual(got, wantCalls) {
		t.Errorf("GitHub calls = %+v, want %+v", got, wantCalls)
	}
	for _, rel := range gh.Releases() {
		if !rel.Draft {
			t.Errorf("release %s is published, want a draft", rel.TagName)
		}
	}
	if data, ok := gh.Asset("libs/a/v0.2.0", "bin"); !ok || string(data) != "binary" {
		t.Errorf("asset bin = %q, %v", data, ok)
	}
	wantDrafts := []Draft{
		{Tag: "libs/a/v0.2.0", ReleaseURL: "https://github.com/fake/repo/releases/tag/libs/a/v0.2.0", Assets: []string{"a.json", "bin"}},
		{Tag: "libs/b/v0.2.0", ReleaseURL: "https://github.com/fake/repo/releases/tag/libs/b/v0.2.0", Assets: []string{}},
	}
	if !reflect.DeepEqual(out.Drafts, wantDrafts) || len(out.Released) != 2 || len(out.Swept)+len(out.Published)+len(out.Floated) != 0 {
		t.Errorf("outcome = %+v, want both released as drafts", out)
	}
}

func TestAssetsReusesADraftAndReplacesItsAssets(t *testing.T) {
	r := withChangelogs()
	r.git.AddTag("libs/a/v0.2.0", r.merged)
	gh := githubtest.NewFake()
	draft, _ := gh.CreateRelease("libs/a/v0.2.0", r.merged, "libs/a v0.2.0", "", true)
	if err := gh.UploadAsset(*draft, "bin", strings.NewReader("old"), "application/octet-stream"); err != nil {
		t.Fatal(err)
	}
	res, st := r.stagesOf(t, gh)
	before := len(gh.Calls())
	out, err := Assets(PublishDeps{Git: r.git, GitHub: clientOf(gh), Effects: output.Real{}}, res, st,
		AssetDir{FS: assetsFS(), Name: "dist"}, PublishOptions{})
	if err != nil {
		t.Fatal(err)
	}
	wantCalls := []githubtest.Call{
		{Method: "UploadAsset", Args: []any{int64(1), "a.json", "application/json"}},
		{Method: "DeleteAsset", Args: []any{int64(1)}},
		{Method: "UploadAsset", Args: []any{int64(1), "bin", "application/octet-stream"}},
		{Method: "CreateRelease", Args: []any{"libs/b/v0.2.0", r.merged, "libs/b v0.2.0", "### Dependencies\n\n- example.com/a v0.2.0", true}},
	}
	if got := gh.Calls()[before:]; !reflect.DeepEqual(got, wantCalls) {
		t.Errorf("GitHub calls = %+v, want %+v", got, wantCalls)
	}
	if data, _ := gh.Asset("libs/a/v0.2.0", "bin"); string(data) != "binary" {
		t.Errorf("asset bin = %q, want the new file", data)
	}
	if len(out.Released) != 1 || out.Released[0].Tag != "libs/b/v0.2.0" || len(out.Swept) != 0 || len(out.Drafts) != 2 {
		t.Errorf("outcome = %+v, want libs/b released and libs/a's draft reused", out)
	}
}

func TestAssetsGivesATagWithoutAReleaseADraft(t *testing.T) {
	r := withChangelogs()
	r.git.AddTag("libs/a/v0.2.0", r.merged)
	r.git.AddTag("libs/b/v0.2.0", r.merged)
	gh := githubtest.NewFake()
	res, st := r.stagesOf(t, gh)
	out, err := Assets(PublishDeps{Git: r.git, GitHub: clientOf(gh), Effects: output.Real{}}, res, st,
		AssetDir{FS: fstest.MapFS{}, Name: "dist"}, PublishOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(r.git.CreatedTags) != 0 || len(out.Swept) != 2 || len(out.Released) != 0 || out.Swept[0].ReleaseURL == "" {
		t.Errorf("tags %+v, outcome %+v; want both swept as drafts and no tag", r.git.CreatedTags, out)
	}
}

func TestAssetsUploadsAfterADeleteThatFindsNoAsset(t *testing.T) {
	r := withChangelogs()
	r.git.AddTag("libs/a/v0.2.0", r.merged)
	r.git.AddTag("libs/b/v0.2.0", r.merged)
	gh := githubtest.NewFake()
	draft, _ := gh.CreateRelease("libs/a/v0.2.0", r.merged, "libs/a v0.2.0", "", true)
	_ = gh.UploadAsset(*draft, "bin", strings.NewReader("old"), "application/octet-stream")
	_, _ = gh.CreateRelease("libs/b/v0.2.0", r.merged, "libs/b v0.2.0", "", false)
	res, st := r.stagesOf(t, gh)
	gh.Fail("DeleteAsset", github.ErrNotFound)
	_, err := Assets(PublishDeps{Git: r.git, GitHub: clientOf(gh), Effects: output.Real{}}, res, st,
		AssetDir{FS: fstest.MapFS{"libs/a/v0.2.0/bin": {Data: []byte("new")}}, Name: "dist"}, PublishOptions{})
	// The fake still holds "bin", so the upload after the ignored delete is
	// refused as a duplicate: the error is the upload's, not the delete's.
	wantCode(t, err, CodeGitHub, "attach bin", "already_exists", "tags are pushed")
}

func TestAssetsDryRunReadsOnlyAndPrintsEveryChange(t *testing.T) {
	r := withChangelogs()
	r.git.AddTag("libs/a/v0.2.0", r.merged)
	gh := githubtest.NewFake()
	draft, _ := gh.CreateRelease("libs/a/v0.2.0", r.merged, "libs/a v0.2.0", "", true)
	_ = gh.UploadAsset(*draft, "bin", strings.NewReader("old"), "application/octet-stream")
	res, st := r.stagesOf(t, gh)
	before := len(gh.Calls())
	var printed bytes.Buffer
	files := assetsFS()
	files["libs/b/v0.2.0/b.txt"] = &fstest.MapFile{Data: []byte("b")}
	out, err := Assets(PublishDeps{Git: r.git, GitHub: clientOf(gh), Effects: output.NewDryRun(&printed)}, res, st,
		AssetDir{FS: files, Name: "dist"}, PublishOptions{})
	if err != nil {
		t.Fatal(err)
	}
	want := "would tag libs/b/v0.2.0 at " + r.merged + "\n" +
		"would push libs/b/v0.2.0 to origin\n" +
		"would upload a.json to the release of libs/a/v0.2.0\n" +
		"would replace bin on the release of libs/a/v0.2.0\n" +
		"would create draft release \"libs/b v0.2.0\" for libs/b/v0.2.0\n" +
		"would upload b.txt to the release of libs/b/v0.2.0\n"
	if printed.String() != want {
		t.Errorf("printed %q, want %q", printed.String(), want)
	}
	if calls := gh.Calls()[before:]; len(calls) != 0 || len(r.git.CreatedTags) != 0 {
		t.Errorf("GitHub calls %+v, tags %+v after the plan's lookups; want none", calls, r.git.CreatedTags)
	}
	if len(out.Drafts) != 2 || out.Drafts[1].ReleaseURL != "" || out.Drafts[0].ReleaseURL == "" ||
		len(out.Released) != 1 || out.Released[0].ReleaseURL != "" {
		t.Errorf("outcome = %+v, want libs/a's draft URL and none for the draft a dry run does not create", out)
	}
}

func TestAssetsWithNothingToDoNeverReachesGitHub(t *testing.T) {
	out, err := Assets(PublishDeps{Git: gittest.NewFake(), GitHub: noClient(t), Effects: output.Real{}},
		Result{Releases: []Release{}}, Stages{}, AssetDir{FS: fstest.MapFS{}, Name: "dist"}, PublishOptions{})
	if err != nil || out.Drafts == nil || len(out.Drafts)+len(out.Released) != 0 {
		t.Errorf("Assets = %+v, %v; want nothing done", out, err)
	}
}

// brokenFS is a file system whose ReadDir fails for the directory bad.
type brokenFS struct {
	fstest.MapFS
	bad string
}

func (f brokenFS) ReadDir(name string) ([]fs.DirEntry, error) {
	if name == f.bad {
		return nil, errors.New("permission denied")
	}
	return f.MapFS.ReadDir(name)
}

// brokenRead is a file system whose ReadFile fails for the name bad while
// listing it.
type brokenRead struct {
	fstest.MapFS
	bad string
}

func (f brokenRead) ReadFile(name string) ([]byte, error) {
	if name == f.bad {
		return nil, errors.New("input/output error")
	}
	return f.MapFS.ReadFile(name)
}

func TestAssetsRefusesADirectoryItCannotAttach(t *testing.T) {
	tests := map[string]struct {
		fs    fs.FS
		parts []string
	}{
		"stray tag": {
			fs:    fstest.MapFS{"libs/c/v1.0.0/x": {}},
			parts: []string{"dist/libs/c", "not the directory of a pending or unfinished tag"},
		},
		"stray version": {
			fs:    fstest.MapFS{"libs/a/v0.1.0/x": {}},
			parts: []string{"dist/libs/a/v0.1.0", "not the directory"},
		},
		"stray file": {
			fs:    fstest.MapFS{"notes.txt": {}},
			parts: []string{"dist/notes.txt", "not the directory"},
		},
		"file at a tag": {
			fs:    fstest.MapFS{"libs/a/v0.2.0": {}},
			parts: []string{"dist/libs/a/v0.2.0", "not the directory"},
		},
		"subdirectory": {
			fs:    fstest.MapFS{"libs/a/v0.2.0/sub/x": {}},
			parts: []string{"dist/libs/a/v0.2.0/sub", "not a regular file", "holds only the files"},
		},
		"symlink": {
			fs:    fstest.MapFS{"libs/a/v0.2.0/link": {Mode: fs.ModeSymlink}},
			parts: []string{"dist/libs/a/v0.2.0/link", "not a regular file"},
		},
		"unreadable": {
			fs:    brokenFS{MapFS: fstest.MapFS{"libs/a/v0.2.0/x": {}}, bad: "libs/a"},
			parts: []string{"read dist/libs/a", "permission denied"},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			r := withChangelogs()
			gh := githubtest.NewFake()
			res, st := r.stagesOf(t, gh)
			_, err := Assets(PublishDeps{Git: r.git, GitHub: clientOf(gh), Effects: output.Real{}}, res, st,
				AssetDir{FS: tt.fs, Name: "dist"}, PublishOptions{})
			wantCode(t, err, CodeAssets, tt.parts...)
			if len(r.git.CreatedTags) != 0 || len(gh.Calls()) != 0 {
				t.Errorf("tags %+v, GitHub calls %+v: want nothing done", r.git.CreatedTags, gh.Calls())
			}
		})
	}
}

func TestAssetsReportsAFailingStep(t *testing.T) {
	tests := map[string]struct {
		setup func(r repo, gh *githubtest.Fake) PublishDeps
		fs    fs.FS
		code  string
		parts []string
	}{
		"client": {
			setup: func(r repo, gh *githubtest.Fake) PublishDeps {
				return PublishDeps{Git: r.git, GitHub: func() (github.Client, error) { return nil, errors.New("no token") }, Effects: output.Real{}}
			},
			code: CodeGitHub, parts: []string{"no token"},
		},
		"notes": {
			setup: func(r repo, gh *githubtest.Fake) PublishDeps {
				r.git.SetFile(r.merged, "libs/b/CHANGELOG.md", []byte("# Changelog\n"))
				return PublishDeps{Git: r.git, GitHub: clientOf(gh), Effects: output.Real{}}
			},
			code: CodeNotes, parts: []string{"libs/b/CHANGELOG.md"},
		},
		"tag": {
			setup: func(r repo, gh *githubtest.Fake) PublishDeps {
				r.git.FailNext("PushTags", errors.New("push rejected"))
				return PublishDeps{Git: r.git, GitHub: clientOf(gh), Effects: output.Real{}}
			},
			code: CodeGit, parts: []string{"push rejected"},
		},
		"draft": {
			setup: func(r repo, gh *githubtest.Fake) PublishDeps {
				gh.Fail("CreateRelease", errors.New("forbidden"))
				return PublishDeps{Git: r.git, GitHub: clientOf(gh), Effects: output.Real{}}
			},
			code: CodeGitHub, parts: []string{"create the draft release of libs/a/v0.2.0", "forbidden", "tags are pushed", "next run"},
		},
		"upload": {
			setup: func(r repo, gh *githubtest.Fake) PublishDeps {
				gh.Fail("UploadAsset", errors.New("bad gateway"))
				return PublishDeps{Git: r.git, GitHub: clientOf(gh), Effects: output.Real{}}
			},
			code: CodeGitHub, parts: []string{"attach a.json to the release of libs/a/v0.2.0", "bad gateway", "tags are pushed"},
		},
		"read": {
			setup: func(r repo, gh *githubtest.Fake) PublishDeps {
				return PublishDeps{Git: r.git, GitHub: clientOf(gh), Effects: output.Real{}}
			},
			fs:   brokenRead{MapFS: assetsFS(), bad: "libs/a/v0.2.0/bin"},
			code: CodeAssets, parts: []string{"read dist/libs/a/v0.2.0/bin", "input/output error", "tags are pushed"},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			r := withChangelogs()
			gh := githubtest.NewFake()
			res, st := r.stagesOf(t, gh)
			fsys := tt.fs
			if fsys == nil {
				fsys = assetsFS()
			}
			_, err := Assets(tt.setup(r, gh), res, st, AssetDir{FS: fsys, Name: "dist"}, PublishOptions{})
			wantCode(t, err, tt.code, tt.parts...)
		})
	}
}

func TestAssetsReportsAFailingDelete(t *testing.T) {
	r := withChangelogs()
	r.git.AddTag("libs/a/v0.2.0", r.merged)
	gh := githubtest.NewFake()
	draft, _ := gh.CreateRelease("libs/a/v0.2.0", r.merged, "libs/a v0.2.0", "", true)
	_ = gh.UploadAsset(*draft, "bin", strings.NewReader("old"), "application/octet-stream")
	res, st := r.stagesOf(t, gh)
	gh.Fail("DeleteAsset", errors.New("forbidden"))
	_, err := Assets(PublishDeps{Git: r.git, GitHub: clientOf(gh), Effects: output.Real{}}, res, st,
		AssetDir{FS: assetsFS(), Name: "dist"}, PublishOptions{})
	wantCode(t, err, CodeGitHub, "attach bin", "forbidden", "tags are pushed")
	if n := len(gh.CallsTo("UploadAsset")); n != 2 {
		t.Errorf("uploads = %d, want the setup's and a.json's alone", n)
	}
}

func TestContentTypeFallsBackToOctetStream(t *testing.T) {
	for name, want := range map[string]string{
		"a.json":       "application/json",
		"checksums":    "application/octet-stream",
		"x.unknownext": "application/octet-stream",
	} {
		if got := contentType(name); got != want {
			t.Errorf("contentType(%q) = %q, want %q", name, got, want)
		}
	}
}

func TestFinalizePublishesDraftsAndCreatesMissingReleases(t *testing.T) {
	r := withChangelogs()
	r.git.AddTag("libs/a/v0.2.0", r.merged)
	r.git.AddTag("libs/b/v0.2.0", r.merged)
	gh := githubtest.NewFake()
	_, _ = gh.CreateRelease("libs/a/v0.2.0", r.merged, "libs/a v0.2.0", "notes", true)
	res, st := r.stagesOf(t, gh)
	before := len(gh.Calls())
	out, err := Finalize(PublishDeps{Git: r.git, GitHub: clientOf(gh), Effects: output.Real{}}, res, st, PublishOptions{})
	if err != nil {
		t.Fatal(err)
	}
	wantCalls := []githubtest.Call{
		{Method: "PublishRelease", Args: []any{int64(1)}},
		{Method: "CreateRelease", Args: []any{"libs/b/v0.2.0", r.merged, "libs/b v0.2.0", "### Dependencies\n\n- example.com/a v0.2.0", false}},
	}
	if got := gh.Calls()[before:]; !reflect.DeepEqual(got, wantCalls) {
		t.Errorf("GitHub calls = %+v, want %+v", got, wantCalls)
	}
	if len(out.Published) != 1 || out.Published[0].Tag != "libs/a/v0.2.0" || out.Published[0].ReleaseURL == "" ||
		len(out.Swept) != 1 || out.Swept[0].Tag != "libs/b/v0.2.0" || len(out.Released) != 0 || len(r.git.CreatedTags) != 0 {
		t.Errorf("outcome = %+v, tags %+v; want a published, b swept and no tag", out, r.git.CreatedTags)
	}

	res, st = r.stagesOf(t, gh)
	before = len(gh.Calls())
	again, err := Finalize(PublishDeps{Git: r.git, GitHub: noClient(t), Effects: output.Real{}}, res, st, PublishOptions{})
	if err != nil || len(again.Published)+len(again.Swept) != 0 || len(gh.Calls()) != before {
		t.Errorf("second Finalize = %+v, %v, calls %+v; want nothing done", again, err, gh.Calls()[before:])
	}
}

func TestFinalizeLeavesAPendingReleaseUntagged(t *testing.T) {
	r := withChangelogs()
	gh := githubtest.NewFake()
	res, st := r.stagesOf(t, gh)
	out, err := Finalize(PublishDeps{Git: r.git, GitHub: noClient(t), Effects: output.Real{}}, res, st, PublishOptions{})
	if err != nil || len(out.Swept)+len(out.Published) != 0 || len(r.git.CreatedTags) != 0 {
		t.Errorf("Finalize = %+v, %v, tags %+v; want nothing done", out, err, r.git.CreatedTags)
	}
}

func TestFinalizeDryRunPrintsAndChangesNothing(t *testing.T) {
	r := withChangelogs()
	r.git.AddTag("libs/a/v0.2.0", r.merged)
	r.git.AddTag("libs/b/v0.2.0", r.merged)
	gh := githubtest.NewFake()
	_, _ = gh.CreateRelease("libs/a/v0.2.0", r.merged, "libs/a v0.2.0", "notes", true)
	res, st := r.stagesOf(t, gh)
	before := len(gh.Calls())
	var printed bytes.Buffer
	out, err := Finalize(PublishDeps{Git: r.git, GitHub: clientOf(gh), Effects: output.NewDryRun(&printed)}, res, st, PublishOptions{})
	if err != nil {
		t.Fatal(err)
	}
	want := "would publish the draft release of libs/a/v0.2.0\n" +
		"would create release \"libs/b v0.2.0\" for libs/b/v0.2.0\n"
	if printed.String() != want || len(gh.Calls()) != before {
		t.Errorf("printed %q, calls %+v; want %q and no call", printed.String(), gh.Calls()[before:], want)
	}
	if len(out.Published) != 1 || out.Published[0].ReleaseURL != "" || len(out.Swept) != 1 {
		t.Errorf("outcome = %+v", out)
	}
}

// finalizeFloat is floatFake with libs/a/v1.3.0 tagged and its Release a
// draft, and libs/a's stages planned against the fake holding it.
func finalizeFloat(t *testing.T) (repo, Result, Stages, *githubtest.Fake) {
	t.Helper()
	r, _ := floatFake(t)
	r.git.AddTag("libs/a/v1.3.0", r.merged)
	res, err := Determine(Deps{FS: planFS(t, floatPlan()), Git: r.git}, Options{})
	if err != nil {
		t.Fatal(err)
	}
	gh := githubtest.NewFake()
	_, _ = gh.CreateRelease("libs/a/v1.3.0", r.merged, "libs/a v1.3.0", "", true)
	st, err := Plan(clientOf(gh), res)
	if err != nil {
		t.Fatal(err)
	}
	return r, res, st, gh
}

func TestFinalizeFloatsWhatItPublishes(t *testing.T) {
	r, res, st, gh := finalizeFloat(t)
	out, err := Finalize(PublishDeps{Git: r.git, GitHub: clientOf(gh), Effects: output.Real{}}, res, st, PublishOptions{RunURL: "https://x/runs/1"})
	if err != nil {
		t.Fatal(err)
	}
	wantMoved := []gittest.CreatedTag{{Name: "libs/a/v1", Commit: r.merged, Message: "libs/a v1.3.0\n\nhttps://x/runs/1"}}
	if !reflect.DeepEqual(r.git.MovedTags, wantMoved) || !reflect.DeepEqual(out.Floated, []Floated{{Tag: "libs/a/v1", Commit: r.merged}}) {
		t.Errorf("moved %+v, floated %+v; want libs/a/v1 at the release commit", r.git.MovedTags, out.Floated)
	}
	if len(r.git.PushedTags) != 0 {
		t.Errorf("pushes = %+v, want only the floating tag's forced push", r.git.PushedTags)
	}
}

func TestFinalizeReportsAFailingStep(t *testing.T) {
	tests := map[string]struct {
		setup func(r repo, gh *githubtest.Fake) PublishDeps
		code  string
		parts []string
		// moved is how many floating tags move despite the failure.
		moved int
	}{
		"client": {
			setup: func(r repo, gh *githubtest.Fake) PublishDeps {
				return PublishDeps{Git: r.git, GitHub: func() (github.Client, error) { return nil, errors.New("no token") }, Effects: output.Real{}}
			},
			code: CodeGitHub, parts: []string{"no token"},
		},
		"notes": {
			setup: func(r repo, gh *githubtest.Fake) PublishDeps {
				r.git.SetFile(r.merged, "libs/b/CHANGELOG.md", []byte("# Changelog\n"))
				return PublishDeps{Git: r.git, GitHub: clientOf(gh), Effects: output.Real{}}
			},
			code: CodeNotes, parts: []string{"libs/b/CHANGELOG.md"},
		},
		"publish": {
			setup: func(r repo, gh *githubtest.Fake) PublishDeps {
				gh.Fail("CreateRelease", errors.New("forbidden"))
				return PublishDeps{Git: r.git, GitHub: clientOf(gh), Effects: output.Real{}}
			},
			code: CodeGitHub, parts: []string{"create the release of libs/b/v0.2.0", "forbidden", "tags are pushed", "next run"},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			r := withChangelogs()
			r.git.AddTag("libs/a/v0.2.0", r.merged)
			r.git.AddTag("libs/b/v0.2.0", r.merged)
			gh := githubtest.NewFake()
			_, _ = gh.CreateRelease("libs/a/v0.2.0", r.merged, "libs/a v0.2.0", "notes", true)
			res, st := r.stagesOf(t, gh)
			_, err := Finalize(tt.setup(r, gh), res, st, PublishOptions{})
			wantCode(t, err, tt.code, tt.parts...)
		})
	}
}

func TestFinalizeFloatsWhatItPublishedBeforeAFailure(t *testing.T) {
	r, res, st, gh := finalizeFloat(t)
	// libs/b is tagged without a Release, after libs/a in level order, and
	// its creation fails once libs/a's draft is published.
	b := Release{Path: "libs/a", Module: "example.com/a", Version: "v1.3.1", Tag: "libs/a/v1.3.1", Tagged: true}
	res.Releases = append(res.Releases, b)
	st.Unfinished = append(st.Unfinished, b)
	r.git.SetFile(r.merged, "libs/a/CHANGELOG.md", []byte("# Changelog\n\n## v1.3.1\n\n- fix\n\n## v1.3.0 - 2026-12-01\n\n- add a\n"))
	gh.Fail("CreateRelease", errors.New("forbidden"))
	_, err := Finalize(PublishDeps{Git: r.git, GitHub: clientOf(gh), Effects: output.Real{}}, res, st, PublishOptions{})
	wantCode(t, err, CodeGitHub, "libs/a/v1.3.1", "forbidden")
	if len(r.git.MovedTags) != 1 || r.git.MovedTags[0].Name != "libs/a/v1" {
		t.Errorf("moved = %+v, want libs/a/v1 floated for the release published before the failure", r.git.MovedTags)
	}

	r, res, st, gh = finalizeFloat(t)
	res.Releases = append(res.Releases, b)
	st.Unfinished = append(st.Unfinished, b)
	r.git.SetFile(r.merged, "libs/a/CHANGELOG.md", []byte("# Changelog\n\n## v1.3.1\n\n- fix\n\n## v1.3.0 - 2026-12-01\n\n- add a\n"))
	gh.Fail("CreateRelease", errors.New("forbidden"))
	r.git.FailNext("ForcePushTag", errors.New("boom"))
	_, err = Finalize(PublishDeps{Git: r.git, GitHub: clientOf(gh), Effects: output.Real{}}, res, st, PublishOptions{})
	wantCode(t, err, CodeGitHub, "forbidden", "move the floating tags", "boom", "by hand")
}

func TestFinalizeReportsAFailingFloat(t *testing.T) {
	r, res, st, gh := finalizeFloat(t)
	r.git.FailNext("MoveAnnotatedTag", errors.New("boom"))
	_, err := Finalize(PublishDeps{Git: r.git, GitHub: clientOf(gh), Effects: output.Real{}}, res, st, PublishOptions{})
	wantCode(t, err, CodeGit, "move the floating tags", "boom", "does not retry")
	if rels := gh.Releases(); rels[0].Draft {
		t.Error("the release is still a draft after the float failed")
	}
}

func TestPublishPublishesAnExistingDraftWithoutDuplicatingIt(t *testing.T) {
	r := withChangelogs()
	r.git.AddTag("libs/a/v0.2.0", r.merged)
	gh := githubtest.NewFake()
	_, _ = gh.CreateRelease("libs/a/v0.2.0", r.merged, "libs/a v0.2.0", "notes", true)
	out, err := r.publishOf(t, gh, output.Real{}, PublishOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if created := gh.CallsTo("CreateRelease"); len(created) != 2 || created[1].Args[0] != "libs/b/v0.2.0" {
		t.Errorf("CreateRelease calls = %+v, want the setup's draft and libs/b alone", created)
	}
	if len(gh.Releases()) != 2 || gh.Releases()[0].Draft {
		t.Errorf("releases = %+v, want libs/a's draft published and no duplicate", gh.Releases())
	}
	if len(out.Published) != 1 || out.Published[0].Tag != "libs/a/v0.2.0" || len(out.Released) != 1 || len(out.Swept) != 0 {
		t.Errorf("outcome = %+v, want libs/a published and libs/b released", out)
	}
}

func TestPublishReportsAFailingDraftPublication(t *testing.T) {
	r := withChangelogs()
	r.git.AddTag("libs/a/v0.2.0", r.merged)
	gh := githubtest.NewFake()
	_, _ = gh.CreateRelease("libs/a/v0.2.0", r.merged, "libs/a v0.2.0", "notes", true)
	gh.Fail("PublishRelease", errors.New("forbidden"))
	_, err := r.publishOf(t, gh, output.Real{}, PublishOptions{})
	wantCode(t, err, CodeGitHub, "publish the release of libs/a/v0.2.0", "forbidden", "tags are pushed")
}
