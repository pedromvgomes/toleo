package github_test

import (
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

func TestRESTPassesTheForgeContract(t *testing.T) {
	forgetest.Run(t, func(tb testing.TB) forge.Forge { return rest(githubtest.New(tb)) })
}

func TestAReadTokenSeesADraftAsMissing(t *testing.T) {
	srv := githubtest.New(t)
	r := rest(srv)
	if _, err := r.StageRelease("v1.0.0", "abc", "n", ""); err != nil {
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
	rel, err := r.StageRelease("v1.0.0", "abc", "n", "")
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
	rel, err := r.StageRelease("v1.0.0", "abc", "n", "")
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
