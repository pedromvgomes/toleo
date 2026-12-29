package release

import (
	"strings"
	"testing"

	"github.com/pedromvgomes/toleo/internal/planfile"
)

const goldenBody = "| Module | Current | Next | Level | Reason |\n" +
	"| --- | --- | --- | --- | --- |\n" +
	"| libs/a | v0.1.0 | v0.2.0 | 0 | changed |\n" +
	"| libs/b\\|x | none | v0.1.0 | 1 | cascade |\n" +
	"\n" +
	"Skipped:\n" +
	"\n" +
	"- services/c: not ready\n" +
	"\n" +
	"## libs/a v0.2.0\n" +
	"\n" +
	"### v0.2.0 - 2026-12-01\n" +
	"\n" +
	"#### Features\n" +
	"\n" +
	"- add x\n" +
	"\n" +
	"```sh\n" +
	"# a comment, not a heading\n" +
	"```\n" +
	"\n" +
	"## libs/b|x v0.1.0\n" +
	"\n" +
	"hand written\n" +
	"\n" +
	"---\n" +
	"\n" +
	"Merging this pull request releases the versions above. The notes can be edited in the " +
	"CHANGELOG.md files on this branch before merging; running toleo release again rebuilds " +
	"the branch and discards those edits.\n"

func TestPRBodyTablesTheReleasesThenListsSkippedThenNotes(t *testing.T) {
	res := Result{
		Releases: []Release{
			{Dir: "libs/a", Previous: "v0.1.0", Version: "v0.2.0", Level: 0, Reason: planfile.ReasonChanged,
				Notes: "## v0.2.0 - 2026-12-01\n\n### Features\n\n- add x\n\n```sh\n# a comment, not a heading\n```\n"},
			{Dir: "libs/b|x", Version: "v0.1.0", Level: 1, Reason: planfile.ReasonCascade, Notes: "hand written"},
		},
		Skipped: []planfile.Skip{{Path: "services/c", Reason: "not ready"}},
	}
	if got := PRBody(res); got != goldenBody {
		t.Errorf("PRBody =\n%s\nwant\n%s", got, goldenBody)
	}
}

func TestPRBodyMarksAMigratedModuleWithItsNewImportPath(t *testing.T) {
	got := PRBody(Result{Releases: []Release{
		{Dir: "libs/a", Module: "example.com/a/v2", MigratedFrom: "example.com/a", Previous: "v1.4.0", Version: "v2.0.0",
			Reason: planfile.ReasonChanged, Notes: "## v2.0.0 - 2026-12-01\n"},
		{Dir: "libs/b", Module: "example.com/b", Previous: "v0.1.0", Version: "v0.1.1", Level: 1,
			Reason: planfile.ReasonCascade, Notes: "## v0.1.1 - 2026-12-01\n"},
	}})
	want := "## libs/a v2.0.0\n\n" +
		"> major migration: import path changed to `example.com/a/v2`. Consumers outside this repository " +
		"must change their imports from `example.com/a` to `example.com/a/v2`.\n\n" +
		"### v2.0.0 - 2026-12-01\n\n## libs/b v0.1.1\n\n### v0.1.1 - 2026-12-01\n"
	if !strings.Contains(got, want) {
		t.Errorf("PRBody =\n%s\nwant it to contain\n%s", got, want)
	}
	if strings.Count(got, "major migration") != 1 {
		t.Errorf("PRBody marks more than the migrated module:\n%s", got)
	}
}

func TestPRBodyWithoutSkippedModulesHasNoSkippedList(t *testing.T) {
	got := PRBody(Result{Releases: []Release{{Dir: "a", Version: "v0.1.0", Reason: planfile.ReasonChanged, Notes: "n\n"}}})
	if strings.Contains(got, "Skipped") || !strings.Contains(got, "| a | none | v0.1.0 | 0 | changed |\n") {
		t.Errorf("PRBody =\n%s", got)
	}
}

func TestCommitMessageListsReleasesInTheSubjectWhenTheyFit(t *testing.T) {
	subject, message := CommitMessage([]Release{{Dir: "libs/a", Version: "v0.2.0"}, {Dir: "libs/b", Version: "v0.1.1"}})
	if want := "chore(release): libs/a@v0.2.0, libs/b@v0.1.1"; subject != want || message != want {
		t.Errorf("CommitMessage = %q, %q", subject, message)
	}
}

func TestCommitMessageCountsReleasesWhenTheSubjectWouldPassTheLimit(t *testing.T) {
	long := strings.Repeat("d", 60)
	subject, message := CommitMessage([]Release{{Dir: long, Version: "v1.0.0"}})
	if subject != "chore(release): release 1 module" || message != subject+"\n\n- "+long+"@v1.0.0\n" {
		t.Errorf("CommitMessage = %q, %q", subject, message)
	}
	rels := []Release{{Dir: "libs/alpha", Version: "v0.2.0"}, {Dir: "libs/beta", Version: "v0.1.1"},
		{Dir: "services/gamma", Version: "v1.4.0"}, {Dir: "services/delta", Version: "v2.0.1"}}
	subject, message = CommitMessage(rels)
	want := "chore(release): release 4 modules\n\n- libs/alpha@v0.2.0\n- libs/beta@v0.1.1\n" +
		"- services/gamma@v1.4.0\n- services/delta@v2.0.1\n"
	if subject != "chore(release): release 4 modules" || message != want {
		t.Errorf("CommitMessage = %q, %q", subject, message)
	}
	if limit := "chore(release): " + strings.Repeat("x", commitSubjectLimit-len("chore(release): @v1")) + "@v1"; len(limit) != commitSubjectLimit {
		t.Fatalf("limit subject is %d long", len(limit))
	} else if s, _ := CommitMessage([]Release{{Dir: strings.Repeat("x", commitSubjectLimit-len("chore(release): @v1")), Version: "v1"}}); s != limit {
		t.Errorf("a subject of exactly %d characters = %q", commitSubjectLimit, s)
	}
}

func TestPRBodyListsTheDependentsThatDoNotReleaseWithAForcedModule(t *testing.T) {
	res := Result{
		Releases:   []Release{{Dir: "libs/a", Previous: "v0.1.0", Version: "v0.1.1", Reason: "override", Notes: "## v0.1.1\n"}},
		Unreleased: []Dependent{{Dir: "libs/d", Requires: "libs/a", Version: "v0.1.0"}},
	}
	body := PRBody(res)
	for _, want := range []string{"| libs/a | v0.1.0 | v0.1.1 | 0 | override |\n", "\nNot released, and still requiring a forced module's earlier version:\n\n- libs/d requires libs/a v0.1.0\n"} {
		if !strings.Contains(body, want) {
			t.Errorf("body lacks %q:\n%s", want, body)
		}
	}
	if strings.Contains(PRBody(Result{Releases: res.Releases}), "Not released") {
		t.Error("a release without unreleased dependents mentions them")
	}
}

func TestPRBodySaysWhichReleasesArePreReleases(t *testing.T) {
	beta := Release{Dir: "a", Previous: "v0.1.0", Version: "v0.2.0-beta.1", Reason: planfile.ReasonChanged}
	other := Release{Dir: "b", Version: "v0.1.0-beta.1", Reason: planfile.ReasonChanged}
	stable := Release{Dir: "c", Previous: "v1.2.0-beta.2", Version: "v1.2.0", Reason: planfile.ReasonPromotion}

	for _, c := range []struct {
		releases []Release
		want     string
	}{
		{[]Release{beta, other}, "\nThis is a beta release: once it is merged, a plain `toleo release` makes its versions final.\n\n## a "},
		{[]Release{beta, other, stable}, "\nPre-releases, which a plain `toleo release` makes final once this pull request is merged: a, b.\n\n## a "},
		{[]Release{stable}, "| c | v1.2.0-beta.2 | v1.2.0 | 0 | promotion |\n\n## c v1.2.0\n"},
	} {
		if got := PRBody(Result{Releases: c.releases}); !strings.Contains(got, c.want) {
			t.Errorf("PRBody =\n%s\nwant it to contain\n%s", got, c.want)
		}
	}
}
