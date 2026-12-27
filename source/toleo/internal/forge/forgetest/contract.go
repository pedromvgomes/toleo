package forgetest

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/pedromvgomes/toleo/internal/forge"
)

// Run holds a forge.Forge to the behaviour release and publish rely on. newForge returns
// a forge for an empty repository, one for each check, so a check never sees what
// another left behind. The forge may be the Fake in either mode or any other
// implementation, which has to give the same answers to the same flow, and has to
// report in Capabilities the draft behaviour it shows.
//
// A forge that also has a SetHead(branch, sha string) method is given the head of a pull
// request before MergePR, which is the one thing the suite cannot do through forge.Forge;
// without it only the unknown pull request is checked, and not the stale head or empty head refusals, and the implementation's own
// tests hold the merge itself.
//
// A forge that also has a LatestTag() string method, returning the tag of the release it
// presents as the latest, is held to which releases become it; without it the suite
// cannot see the latest release, and that is not checked.
//
// Run takes a testing.TB, so a test of the suite itself can hand it a recorder and
// watch it fail.
func Run(t testing.TB, newForge func(testing.TB) forge.Forge) {
	t.Helper()
	for _, c := range []func(testing.TB, forge.Forge){
		pullRequests,
		mergePullRequest,
		unknownRelease,
		stageAttachFinalize,
		attachReplaces,
		publishInOneStep,
		existingRelease,
		unknownReleaseSteps,
		latestRelease,
	} {
		c(t, newForge(t))
	}
}

// stable is the marks of the newest stable release.
var stable = forge.Marks{Latest: true}

// expect reports a failure when ok is false.
func expect(t testing.TB, ok bool, format string, args ...any) {
	t.Helper()
	if !ok {
		t.Errorf(format, args...)
	}
}

// need stops the check when err is not nil, since what follows has nothing to examine.
func need(t testing.TB, err error, what string) {
	t.Helper()
	if err != nil {
		t.Fatalf("%s: %v", what, err)
	}
}

// names returns the sorted asset names of rel.
func names(rel *forge.Release) []string {
	var out []string
	for _, a := range rel.Assets {
		out = append(out, a.Name)
	}
	slices.Sort(out)
	return out
}

// pullRequests holds the pull request operations.
func pullRequests(t testing.TB, f forge.Forge) {
	t.Helper()
	pr, err := f.FindOpenPR("release", "main")
	expect(t, pr == nil && err == nil, "FindOpenPR on a repository with none = %+v, %v, want nil, nil", pr, err)

	made, err := f.CreatePR("release", "main", "title", "body")
	need(t, err, "CreatePR")
	expect(t, made.Number > 0 && made.URL != "", "CreatePR = %+v, want a number and a URL", made)
	expect(t, made.Head == "release" && made.Base == "main" && made.Title == "title" && made.Body == "body",
		"CreatePR = %+v, want the head, base, title and body it was given", made)

	found, err := f.FindOpenPR("release", "main")
	need(t, err, "FindOpenPR")
	expect(t, found != nil && found.Number == made.Number, "FindOpenPR = %+v, want pull request %d", found, made.Number)
	other, err := f.FindOpenPR("release", "develop")
	expect(t, other == nil && err == nil, "FindOpenPR into another base = %+v, %v, want nil, nil", other, err)

	up, err := f.UpdatePR(made.Number, "new title", "new body")
	need(t, err, "UpdatePR")
	expect(t, up.Number == made.Number && up.Title == "new title" && up.Body == "new body" && up.Head == "release",
		"UpdatePR = %+v, want the new title and body on the same pull request", up)
	found, err = f.FindOpenPR("release", "main")
	need(t, err, "FindOpenPR after UpdatePR")
	expect(t, found != nil && found.Title == "new title", "FindOpenPR after UpdatePR = %+v, want the new title", found)

	_, err = f.UpdatePR(made.Number+1000, "t", "b")
	expect(t, errors.Is(err, forge.ErrNotFound), "UpdatePR of an unknown pull request = %v, want ErrNotFound", err)
}

// mergePullRequest holds merging: a pull request whose head is the named commit merges
// and is no longer open, one whose head is another commit is refused with ErrHeadMoved
// and stays open, a merge that names no head commit is refused and leaves it open, and
// an unknown one is not found.
func mergePullRequest(t testing.TB, f forge.Forge) {
	t.Helper()
	_, err := f.MergePR(1000, "abc123", "squash")
	expect(t, errors.Is(err, forge.ErrNotFound), "MergePR of an unknown pull request = %v, want ErrNotFound", err)

	h, ok := f.(interface{ SetHead(branch, sha string) })
	if !ok {
		return
	}
	made, err := f.CreatePR("merge-me", "main", "title", "body")
	need(t, err, "CreatePR")
	h.SetHead("merge-me", "abc123")
	_, err = f.MergePR(made.Number, "stale", "squash")
	expect(t, errors.Is(err, forge.ErrHeadMoved), "MergePR with a stale head = %v, want ErrHeadMoved", err)
	_, err = f.MergePR(made.Number, "", "squash")
	expect(t, err != nil && !errors.Is(err, forge.ErrHeadMoved), "MergePR with no head = %v, want an error other than ErrHeadMoved", err)
	open, err := f.FindOpenPR("merge-me", "main")
	need(t, err, "FindOpenPR after a refused MergePR")
	expect(t, open != nil, "FindOpenPR after a refused MergePR = nil, want the pull request")
	merged, err := f.MergePR(made.Number, "abc123", "squash")
	need(t, err, "MergePR")
	expect(t, merged.Number == made.Number, "MergePR = %+v, want pull request %d", merged, made.Number)
	open, err = f.FindOpenPR("merge-me", "main")
	expect(t, open == nil && err == nil, "FindOpenPR after MergePR = %+v, %v, want nil, nil", open, err)
}

// unknownRelease holds that a tag with no release is not found.
func unknownRelease(t testing.TB, f forge.Forge) {
	t.Helper()
	rel, err := f.FindRelease("v9.9.9")
	expect(t, rel == nil && errors.Is(err, forge.ErrNotFound), "FindRelease of an unknown tag = %+v, %v, want ErrNotFound", rel, err)
}

// stageAttachFinalize holds the staged flow: a staged release is not final, files attach
// to it, and finalizing makes it final with its files.
func stageAttachFinalize(t testing.TB, f forge.Forge) {
	t.Helper()
	staged, err := f.StageRelease("v1.0.0", "abc123", "Release 1.0.0", "notes", stable)
	need(t, err, "StageRelease")
	expect(t, staged.ID != 0 && staged.Tag == "v1.0.0" && !staged.Final && staged.URL != "",
		"StageRelease = %+v, want an ID, the tag, a URL and Final false", staged)
	expect(t, staged.Name == "Release 1.0.0" && staged.Body == "notes", "StageRelease = %+v, want the name and body it was given", staged)

	seen, err := f.FindRelease("v1.0.0")
	switch {
	case f.Capabilities().DraftReleases:
		need(t, err, "FindRelease of a staged release on a forge with drafts")
		expect(t, !seen.Final && seen.ID == staged.ID, "FindRelease of a staged release = %+v, want it, not final", seen)
	case err == nil:
		expect(t, !seen.Final, "FindRelease of a staged release = %+v, want it not final", seen)
	default:
		expect(t, errors.Is(err, forge.ErrNotFound), "FindRelease of a staged release = %v, want ErrNotFound or a release not final", err)
	}

	need(t, f.AttachAsset(*staged, "tool_linux.tar.gz", strings.NewReader("linux"), "application/gzip"), "AttachAsset")
	need(t, f.AttachAsset(*staged, "my file.zip", strings.NewReader("zip"), "application/zip"), "AttachAsset of a name with a space")

	final, err := f.FinalizeRelease(*staged, stable)
	need(t, err, "FinalizeRelease")
	expect(t, final.Final && final.ID == staged.ID && final.Tag == "v1.0.0", "FinalizeRelease = %+v, want the same release, final", final)

	found, err := f.FindRelease("v1.0.0")
	need(t, err, "FindRelease after FinalizeRelease")
	expect(t, found.Final && found.Name == "Release 1.0.0" && found.Body == "notes",
		"FindRelease after FinalizeRelease = %+v, want it final with its name and body", found)
	want := []string{"tool_linux.tar.gz", forge.AssetName("my file.zip")}
	slices.Sort(want)
	expect(t, slices.Equal(names(found), want), "assets = %v, want %v, each under its stored name", names(found), want)
}

// attachReplaces holds that attaching a name the release already holds replaces the file.
func attachReplaces(t testing.TB, f forge.Forge) {
	t.Helper()
	staged, err := f.StageRelease("v2.0.0", "abc123", "Release 2.0.0", "", stable)
	need(t, err, "StageRelease")
	need(t, f.AttachAsset(*staged, "a.zip", strings.NewReader("first"), "application/zip"), "AttachAsset")

	// The release as the forge now reports it, which knows the first file.
	current := *staged
	if seen, err := f.FindRelease("v2.0.0"); err == nil {
		current = *seen
	}
	need(t, f.AttachAsset(current, "a.zip", strings.NewReader("second"), "application/zip"), "AttachAsset of a name already attached")
	need(t, f.AttachAsset(current, "b.zip", strings.NewReader("other"), "application/zip"), "AttachAsset of another name")

	_, err = f.FinalizeRelease(*staged, stable)
	need(t, err, "FinalizeRelease")
	found, err := f.FindRelease("v2.0.0")
	need(t, err, "FindRelease")
	expect(t, slices.Equal(names(found), []string{"a.zip", "b.zip"}), "assets = %v, want a.zip once and b.zip", names(found))
}

// publishInOneStep holds that PublishRelease creates a final release.
func publishInOneStep(t testing.TB, f forge.Forge) {
	t.Helper()
	pub, err := f.PublishRelease("v3.0.0", "abc123", "Release 3.0.0", "notes", stable)
	need(t, err, "PublishRelease")
	expect(t, pub.Final && pub.ID != 0 && pub.Tag == "v3.0.0" && pub.URL != "", "PublishRelease = %+v, want a final release with an ID, the tag and a URL", pub)
	found, err := f.FindRelease("v3.0.0")
	need(t, err, "FindRelease after PublishRelease")
	expect(t, found.Final && found.ID == pub.ID && found.Name == "Release 3.0.0" && found.Body == "notes",
		"FindRelease after PublishRelease = %+v, want the final release", found)
}

// existingRelease holds that a tag with a final release takes no other release.
func existingRelease(t testing.TB, f forge.Forge) {
	t.Helper()
	_, err := f.PublishRelease("v4.0.0", "abc123", "Release 4.0.0", "", stable)
	need(t, err, "PublishRelease")
	_, err = f.PublishRelease("v4.0.0", "abc123", "again", "", stable)
	expect(t, err != nil, "PublishRelease of a tag with a final release succeeded")
	_, err = f.StageRelease("v4.0.0", "abc123", "again", "", stable)
	expect(t, err != nil, "StageRelease of a tag with a final release succeeded")
}

// unknownReleaseSteps holds that attaching to or finalizing a release that does not
// exist fails.
func unknownReleaseSteps(t testing.TB, f forge.Forge) {
	t.Helper()
	ghost := forge.Release{ID: 987654, Tag: "v5.0.0"}
	err := f.AttachAsset(ghost, "a.zip", strings.NewReader("x"), "application/zip")
	expect(t, err != nil, "AttachAsset to a release that does not exist succeeded")
	_, err = f.FinalizeRelease(ghost, stable)
	expect(t, errors.Is(err, forge.ErrNotFound), "FinalizeRelease of a release that does not exist = %v, want ErrNotFound", err)
}

// latestRelease holds which releases become the latest: a final release marked latest
// does, while a staged one, a pre-release and one not marked latest leave the latest one
// in place.
func latestRelease(t testing.TB, f forge.Forge) {
	t.Helper()
	h, ok := f.(interface{ LatestTag() string })
	if !ok {
		return
	}
	latest := func(want, after string) {
		t.Helper()
		got := h.LatestTag()
		expect(t, got == want, "latest release after %s = %q, want %q", after, got, want)
	}
	older := forge.Marks{}
	pre := forge.Marks{Prerelease: true, Latest: true}

	_, err := f.PublishRelease("v6.0.0", "abc123", "6.0.0", "", stable)
	need(t, err, "PublishRelease")
	latest("v6.0.0", "publishing with latest")
	_, err = f.PublishRelease("v6.1.0-beta.1", "abc123", "6.1.0-beta.1", "", pre)
	need(t, err, "PublishRelease of a pre-release")
	latest("v6.0.0", "publishing a pre-release")
	_, err = f.PublishRelease("v5.9.1", "abc123", "5.9.1", "", older)
	need(t, err, "PublishRelease not marked latest")
	latest("v6.0.0", "publishing without latest")

	for _, c := range []struct {
		tag   string
		marks forge.Marks
		want  string
	}{
		{"v5.9.2", older, "v6.0.0"},
		{"v7.0.0-beta.1", pre, "v6.0.0"},
		{"v7.0.0", stable, "v7.0.0"},
	} {
		staged, err := f.StageRelease(c.tag, "abc123", c.tag, "", c.marks)
		need(t, err, "StageRelease of "+c.tag)
		latest("v6.0.0", "staging "+c.tag)
		_, err = f.FinalizeRelease(*staged, c.marks)
		need(t, err, "FinalizeRelease of "+c.tag)
		latest(c.want, "finalizing "+c.tag)
	}
}
