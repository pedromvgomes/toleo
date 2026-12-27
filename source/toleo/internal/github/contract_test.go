package github_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/pedromvgomes/toleo/internal/forge"
	"github.com/pedromvgomes/toleo/internal/forge/forgetest"
	"github.com/pedromvgomes/toleo/internal/github"
	"github.com/pedromvgomes/toleo/internal/github/githubtest"
)

func rest(srv *githubtest.Server) *github.REST {
	return github.NewREST(github.Repo{Owner: githubtest.Owner, Name: githubtest.Repo}, githubtest.Emulator, srv.Client(), srv.URL())
}

// observed is the REST client with what the contract suite needs from the emulator:
// SetHead to merge a pull request and LatestTag to see the latest release.
type observed struct {
	*github.REST
	srv *githubtest.Server
}

func (o observed) SetHead(branch, sha string) { o.srv.SetHead(branch, sha) }

func (o observed) LatestTag() string { return o.srv.LatestTag() }

func TestRESTPassesTheForgeContract(t *testing.T) {
	forgetest.Run(t, func(tb testing.TB) forge.Forge {
		srv := githubtest.New(tb)
		return observed{rest(srv), srv}
	})
}

func TestAReadTokenSeesADraftAsMissing(t *testing.T) {
	srv := githubtest.New(t)
	r := rest(srv)
	if _, err := r.StageRelease("v1.0.0", "abc", "n", "", forge.Marks{Latest: true}); err != nil {
		t.Fatal(err)
	}
	srv.HideDrafts(true)
	if _, err := r.FindRelease("v1.0.0"); err == nil || !strings.Contains(err.Error(), "not found") {
		t.Fatalf("FindRelease of a draft with a read token = %v, want not found", err)
	}
}

func TestAttachedFilesReachTheEmulatorWhole(t *testing.T) {
	srv := githubtest.New(t)
	r := rest(srv)
	rel, err := r.StageRelease("v1.0.0", "abc", "n", "", forge.Marks{Latest: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.AttachAsset(*rel, "my file.txt", strings.NewReader("contents"), "text/plain"); err != nil {
		t.Fatal(err)
	}
	if b, ok := srv.Asset("v1.0.0", "my.file.txt"); !ok || string(b) != "contents" {
		t.Fatalf("Asset = %q, %v", b, ok)
	}
	if err := r.AttachAsset(*rel, "empty", strings.NewReader(""), "text/plain"); err != nil {
		t.Fatal(err)
	}
}

func TestAnInjectedFaultReachesTheCaller(t *testing.T) {
	srv := githubtest.New(t)
	r := rest(srv)
	rel, err := r.StageRelease("v1.0.0", "abc", "n", "", forge.Marks{Latest: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := r.AttachAsset(*rel, "a.zip", strings.NewReader("one"), "application/zip"); err != nil {
		t.Fatal(err)
	}
	found, _ := r.FindRelease("v1.0.0")
	srv.Fail(githubtest.DeleteAsset, 500, "disk on fire")
	err = r.AttachAsset(*found, "a.zip", strings.NewReader("two"), "application/zip")
	if err == nil || !strings.Contains(err.Error(), "disk on fire") {
		t.Fatalf("AttachAsset with a failing delete = %v", err)
	}
	if b, _ := srv.Asset("v1.0.0", "a.zip"); string(b) != "one" {
		t.Errorf("asset = %q, want the first file kept", b)
	}
}

func TestMergePRSendsTheHeadAndMethodAndReturnsThePullRequest(t *testing.T) {
	srv := githubtest.New(t)
	r := rest(srv)
	pr, err := r.CreatePR("h", "b", "T", "B")
	if err != nil {
		t.Fatal(err)
	}
	srv.SetHead("h", "c1")
	got, err := r.MergePR(pr.Number, "c1", "squash")
	if err != nil || got.Number != pr.Number || got.Title != "T" {
		t.Fatalf("MergePR = %+v, %v", got, err)
	}
	var merge githubtest.Request
	for _, q := range srv.Requests() {
		if q.Method == "PUT" {
			merge = q
		}
	}
	if merge.Path != "/repos/own/rep/pulls/1/merge" || merge.Body != `{"merge_method":"squash","sha":"c1"}` {
		t.Errorf("merge request = %s %s", merge.Path, merge.Body)
	}
	if open, _ := r.FindOpenPR("h", "b"); open != nil {
		t.Errorf("FindOpenPR after the merge = %+v, want nil", open)
	}
}

func TestMergePRMapsRefusals(t *testing.T) {
	srv := githubtest.New(t)
	r := rest(srv)
	pr, _ := r.CreatePR("h", "b", "T", "B")
	srv.SetHead("h", "c1")
	if _, err := r.MergePR(99, "c1", "merge"); !errors.Is(err, forge.ErrNotFound) {
		t.Errorf("unknown pull request = %v, want ErrNotFound", err)
	}
	before := len(srv.Requests())
	if _, err := r.MergePR(pr.Number, "", "merge"); err == nil {
		t.Error("empty head merged")
	}
	if got := len(srv.Requests()); got != before {
		t.Errorf("empty head sent %d requests, want none", got-before)
	}
	if _, err := r.MergePR(pr.Number, "old", "merge"); !errors.Is(err, forge.ErrHeadMoved) {
		t.Errorf("stale head = %v, want ErrHeadMoved", err)
	}
	for _, status := range []int{401, 403} {
		srv.Fail(githubtest.MergePull, status, "no")
		if _, err := r.MergePR(pr.Number, "c1", "merge"); !errors.Is(err, forge.ErrUnauthorized) {
			t.Errorf("status %d = %v, want ErrUnauthorized", status, err)
		}
	}
	srv.Fail(githubtest.MergePull, 0, "")
	if _, err := r.MergePR(pr.Number, "c1", "merge"); err != nil {
		t.Fatal(err)
	}
	if _, err := r.MergePR(pr.Number, "c1", "merge"); !errors.Is(err, forge.ErrNotMergeable) {
		t.Errorf("merged twice = %v, want ErrNotMergeable", err)
	}
	pr2, _ := r.CreatePR("h2", "b", "T", "B")
	srv.SetHead("h2", "c2")
	srv.Fail(githubtest.GetPull, 500, "down")
	if got, err := r.MergePR(pr2.Number, "c2", "merge"); err != nil || got == nil || got.Number != pr2.Number {
		t.Errorf("failing read after the merge = %+v, %v, want the number and no error", got, err)
	}
}

func TestStatusConflictIsNotAMergeRefusalElsewhere(t *testing.T) {
	srv := githubtest.New(t)
	r := rest(srv)
	for _, status := range []int{409, 405} {
		srv.Fail(githubtest.CreateRelease, status, "nope")
		_, err := r.StageRelease("v1.0.0", "main", "n", "b", forge.Marks{Latest: true})
		if err == nil || errors.Is(err, forge.ErrHeadMoved) || errors.Is(err, forge.ErrNotMergeable) {
			t.Errorf("status %d on StageRelease = %v, want a plain status error", status, err)
		}
	}
}
