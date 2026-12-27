package publish

import (
	"encoding/json"
	"errors"
	"github.com/pedromvgomes/toleo/internal/forge"
	"github.com/pedromvgomes/toleo/internal/forge/forgetest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pedromvgomes/toleo/internal/git"
	"github.com/pedromvgomes/toleo/internal/planfile"
)

// writeAssets writes files, by path relative to dir, into a new directory
// and returns it.
func writeAssets(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, data := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// fixtureAssets are the build outputs of the fixture's libs/a release.
var fixtureAssets = map[string]string{
	"libs/a/v0.2.0/checksums.txt": "abc  a.tar.gz\n",
	"libs/a/v0.2.0/a.tar.gz":      "archive",
}

// planOfRun runs --plan --json and decodes its data.
func planOfRun(t *testing.T, f fixture) PlanReport {
	t.Helper()
	got := f.run(t, "--plan", "--json")
	if got.code != 0 {
		t.Fatalf("--plan = %+v", got)
	}
	var env struct {
		Data PlanReport `json:"data"`
	}
	if err := json.Unmarshal([]byte(got.stdout), &env); err != nil {
		t.Fatal(err)
	}
	return env.Data
}

func entryTags(es []PlanEntry) []string {
	out := []string{}
	for _, e := range es {
		out = append(out, e.Tag)
	}
	return out
}

func TestPublishPlanOfAFreshMergeListsEveryVersionPendingAndChangesNothing(t *testing.T) {
	f := newFixture(t, nil)
	got := f.run(t, "--plan", "--json")
	if got.code != 0 {
		t.Fatalf("run = %+v", got)
	}
	golden(t, "plan.json", strings.ReplaceAll(got.stdout, f.merged, "<release commit>"))
	if tags := f.repo.Run("tag", "-l"); tags != "libs/a/v0.1.0\nservices/b/v0.1.0" {
		t.Errorf("tags = %q, want no new tag", tags)
	}
	if calls := f.gh.Calls(); len(calls) != 0 {
		t.Errorf("GitHub calls = %+v, want none while nothing is tagged", calls)
	}

	human := f.run(t, "--plan")
	want := "pending libs/a/v0.2.0: libs/a v0.2.0 at " + f.merged + "\n" +
		"pending services/b/v0.1.1: services/b v0.1.1 at " + f.merged + "\n"
	if human.code != 0 || human.stdout != want {
		t.Errorf("human = %+v, want %q", human, want)
	}
}

func TestPublishPlanAfterAPartialRunListsTheUnfinishedTags(t *testing.T) {
	f := newFixture(t, nil)
	f.gh.Fail("StageRelease", errors.New("service unavailable"))
	if got := f.run(t, "--assets", writeAssets(t, fixtureAssets)); got.code == 0 {
		t.Fatalf("--assets = %+v, want the release creation to fail", got)
	}
	f.gh.Fail("StageRelease", nil)
	head := f.repo.Run("rev-parse", "HEAD")

	data := planOfRun(t, f)
	if len(data.Pending) != 0 || strings.Join(entryTags(data.Unfinished), ",") != "libs/a/v0.2.0,services/b/v0.1.1" {
		t.Fatalf("plan = %+v, want both unfinished", data)
	}
	if e := data.Unfinished[1]; e.Commit != f.merged || e.Commit == head || e.Path != "services/b" ||
		e.Module != "example.com/b" || e.Version != "v0.1.1" || e.Level != 1 {
		t.Errorf("entry = %+v, want services/b at the release commit %s, not HEAD", e, f.merged)
	}

	if got := f.run(t, "--assets", writeAssets(t, fixtureAssets)); got.code != 0 {
		t.Fatalf("second --assets = %+v", got)
	}
	before := len(f.gh.Calls())
	data = planOfRun(t, f)
	if len(data.Pending) != 0 || len(data.Unfinished) != 2 {
		t.Errorf("plan = %+v, want both drafts unfinished", data)
	}
	for _, c := range f.gh.Calls()[before:] {
		if c.Method != "FindRelease" {
			t.Errorf("GitHub call %+v under --plan, want lookups only", c)
		}
	}
}

func TestPublishPlanOfAPublishedReleaseIsEmpty(t *testing.T) {
	f := newFixture(t, nil)
	if got := f.run(t); got.code != 0 {
		t.Fatalf("publish = %+v", got)
	}
	data := planOfRun(t, f)
	if data.Pending == nil || data.Unfinished == nil || len(data.Pending)+len(data.Unfinished) != 0 {
		t.Errorf("plan = %+v, want two empty lists", data)
	}
	if got := f.run(t, "--plan"); got.code != 0 || got.stdout != "nothing to release\n" {
		t.Errorf("human = %+v, want nothing to release", got)
	}
}

func TestPublishPlanKeepsTheRefusalsOfDetermine(t *testing.T) {
	f := newFixture(t, func(p *planfile.File) { p.Releases[1].Tree = strings.Repeat("0", 40) })
	got := f.run(t, "--plan", "--json")
	if got.code == 0 || !strings.Contains(got.stdout, `"code": "drift"`) {
		t.Errorf("run = %+v, want the drift refusal", got)
	}

	f = newFixture(t, nil)
	f.repo.Run("tag", "libs/a/v0.2.0", f.merged)
	f.gh.Fail("FindRelease", errors.New("rate limited"))
	got = f.run(t, "--plan", "--json")
	if got.code == 0 || !strings.Contains(got.stdout, `"code": "github"`) || !strings.Contains(got.stdout, "rate limited") {
		t.Errorf("run = %+v, want the GitHub failure", got)
	}
}

func TestPublishAssetsTagsAndAttachesToDrafts(t *testing.T) {
	f := newFixture(t, nil)
	got := f.run(t, "--assets", writeAssets(t, fixtureAssets), "--json")
	if got.code != 0 {
		t.Fatalf("run = %+v", got)
	}
	golden(t, "assets.json", got.stdout)
	for _, tag := range []string{"libs/a/v0.2.0", "services/b/v0.1.1"} {
		if at := f.remoteTag(tag); at != f.merged {
			t.Errorf("%s on origin is at %q, want %s", tag, at, f.merged)
		}
	}
	for _, rel := range f.gh.Releases() {
		if rel.Final {
			t.Errorf("release %s is published, want a draft", rel.Tag)
		}
	}
	if data, ok := f.gh.Asset("libs/a/v0.2.0", "checksums.txt"); !ok || string(data) != "abc  a.tar.gz\n" {
		t.Errorf("checksums.txt = %q, %v", data, ok)
	}
	if n := len(f.gh.CallsTo("FinalizeRelease")) + len(f.gh.CallsTo("PublishRelease")); n != 0 {
		t.Errorf("FinalizeRelease and PublishRelease calls = %d, want none", n)
	}
}

func TestPublishAssetsPrintsTheTagsAndDrafts(t *testing.T) {
	f := newFixture(t, nil)
	got := f.run(t, "--assets", writeAssets(t, fixtureAssets))
	want := "tagged libs/a v0.2.0 as libs/a/v0.2.0\n" +
		"tagged services/b v0.1.1 as services/b/v0.1.1\n" +
		"draft release of libs/a/v0.2.0: https://github.com/fake/repo/releases/tag/libs/a/v0.2.0 with a.tar.gz, checksums.txt\n" +
		"draft release of services/b/v0.1.1: https://github.com/fake/repo/releases/tag/services/b/v0.1.1\n"
	if got.code != 0 || got.stdout != want {
		t.Errorf("run = %+v, want %q", got, want)
	}
}

func TestPublishAssetsRerunReattachesTheFiles(t *testing.T) {
	f := newFixture(t, nil)
	if got := f.run(t, "--assets", writeAssets(t, fixtureAssets)); got.code != 0 {
		t.Fatalf("first run = %+v", got)
	}
	rebuilt := map[string]string{"libs/a/v0.2.0/checksums.txt": "def  a.tar.gz\n", "libs/a/v0.2.0/a.tar.gz": "archive"}
	got := f.run(t, "--assets", writeAssets(t, rebuilt), "--json")
	if got.code != 0 {
		t.Fatalf("second run = %+v", got)
	}
	if n := len(f.gh.CallsTo("AttachAsset")); n != 4 {
		t.Errorf("AttachAsset calls = %d, want both files of libs/a again", n)
	}
	if data, _ := f.gh.Asset("libs/a/v0.2.0", "checksums.txt"); string(data) != "def  a.tar.gz\n" {
		t.Errorf("checksums.txt = %q, want the rebuilt file", data)
	}
	if n := len(f.gh.CallsTo("StageRelease")); n != 2 {
		t.Errorf("StageRelease calls = %d, want the first run's drafts reused", n)
	}
	if data, _ := f.gh.Asset("libs/a/v0.2.0", "checksums.txt"); string(data) != "def  a.tar.gz\n" {
		t.Errorf("checksums.txt = %q, want the rebuilt file", data)
	}
	if !strings.Contains(got.stdout, `"released": []`) || !strings.Contains(got.stdout, `"swept": []`) {
		t.Errorf("stdout = %s, want nothing released or swept by the re-run", got.stdout)
	}
}

func TestPublishAssetsLeavesAPublishedReleaseAlone(t *testing.T) {
	f := newFixture(t, nil)
	if got := f.run(t); got.code != 0 {
		t.Fatalf("publish = %+v", got)
	}
	before := len(f.gh.Calls())
	got := f.run(t, "--assets", writeAssets(t, fixtureAssets), "--json")
	if got.code == 0 || !strings.Contains(got.stdout, `"code": "assets"`) || !strings.Contains(got.stdout, "libs is not the directory") {
		t.Errorf("run = %+v, want the directory of a published tag refused", got)
	}
	got = f.run(t, "--assets", t.TempDir())
	if got.code != 0 || got.stdout != "nothing to release\n" {
		t.Errorf("run with an empty directory = %+v, want nothing to release", got)
	}
	for _, c := range f.gh.Calls()[before:] {
		if c.Method != "FindRelease" {
			t.Errorf("GitHub call %+v, want the published releases left alone", c)
		}
	}
}

func TestPublishAssetsDirectory(t *testing.T) {
	f := newFixture(t, nil)
	missing := filepath.Join(t.TempDir(), "dist")
	got := f.run(t, "--assets", missing, "--json")
	if got.code == 0 || !strings.Contains(got.stdout, `"code": "usage"`) || !strings.Contains(got.stdout, "is not a directory") {
		t.Errorf("missing directory = %+v, want a usage error", got)
	}
	stray := writeAssets(t, map[string]string{"libs/c/v1.0.0/x": "x"})
	got = f.run(t, "--assets", stray, "--json")
	if got.code == 0 || !strings.Contains(got.stdout, `"code": "assets"`) || !strings.Contains(got.stdout, filepath.Join(stray, "libs/c")) {
		t.Errorf("stray directory = %+v, want the assets error naming it", got)
	}
	nested := writeAssets(t, map[string]string{"libs/a/v0.2.0/sub/x": "x"})
	got = f.run(t, "--assets", nested, "--json")
	if got.code == 0 || !strings.Contains(got.stdout, `"code": "assets"`) || !strings.Contains(got.stdout, "not a regular file") {
		t.Errorf("subdirectory = %+v, want the assets error", got)
	}
	if tags := f.repo.Run("tag", "-l"); tags != "libs/a/v0.1.0\nservices/b/v0.1.0" {
		t.Errorf("tags = %q, want no new tag", tags)
	}

	if got := f.run(t); got.code != 0 {
		t.Fatalf("publish = %+v", got)
	}
	got = f.run(t, "--assets", missing)
	if got.code != 0 || got.stdout != "nothing to release\n" {
		t.Errorf("missing directory with nothing to do = %+v, want nothing to release", got)
	}
}

func TestPublishAssetsRelativeToTheWorkingDirectory(t *testing.T) {
	f := newFixture(t, nil)
	f.repo.Write("dist/libs/a/v0.2.0/a.txt", "a")
	if got := f.run(t, "--assets", "dist"); got.code != 0 {
		t.Fatalf("run = %+v", got)
	}
	if _, ok := f.gh.Asset("libs/a/v0.2.0", "a.txt"); !ok {
		t.Error("a.txt is not attached")
	}
}

func TestPublishAssetsDryRun(t *testing.T) {
	f := newFixture(t, nil)
	got := f.run(t, "--assets", writeAssets(t, fixtureAssets), "--dry-run")
	want := "would tag libs/a/v0.2.0 at " + f.merged + "\n" +
		"would tag services/b/v0.1.1 at " + f.merged + "\n" +
		"would push libs/a/v0.2.0, services/b/v0.1.1 to origin\n" +
		"would create draft release \"libs/a v0.2.0\" for libs/a/v0.2.0\n" +
		"would upload a.tar.gz to the release of libs/a/v0.2.0\n" +
		"would upload checksums.txt to the release of libs/a/v0.2.0\n" +
		"would create draft release \"services/b v0.1.1\" for services/b/v0.1.1\n"
	if got.code != 0 || got.stdout != want {
		t.Errorf("run = %+v, want %q", got, want)
	}
	if calls := f.gh.Calls(); len(calls) != 0 {
		t.Errorf("GitHub calls = %+v, want none while nothing is tagged", calls)
	}
	if tags := f.repo.Run("tag", "-l"); tags != "libs/a/v0.1.0\nservices/b/v0.1.0" {
		t.Errorf("tags = %q, want no new tag", tags)
	}
}

func TestPublishFinalizePublishesTheDraftsOnce(t *testing.T) {
	f := newFixture(t, nil)
	if got := f.run(t, "--assets", writeAssets(t, fixtureAssets)); got.code != 0 {
		t.Fatalf("--assets = %+v", got)
	}
	got := f.run(t, "--finalize", "--json")
	if got.code != 0 {
		t.Fatalf("--finalize = %+v", got)
	}
	golden(t, "finalize.json", got.stdout)
	for _, rel := range f.gh.Releases() {
		if !rel.Final {
			t.Errorf("release %s is a draft, want it published", rel.Tag)
		}
	}
	before := len(f.gh.Calls())
	got = f.run(t, "--finalize")
	if got.code != 0 || got.stdout != "nothing to release\n" {
		t.Errorf("second --finalize = %+v, want nothing to release", got)
	}
	for _, c := range f.gh.Calls()[before:] {
		if c.Method != "FindRelease" {
			t.Errorf("GitHub call %+v on the second run, want lookups only", c)
		}
	}
}

func TestPublishFinalizePrintsWhatItPublished(t *testing.T) {
	f := newFixture(t, nil)
	f.gh.Fail("StageRelease", errors.New("service unavailable"))
	_ = f.run(t, "--assets", writeAssets(t, fixtureAssets))
	f.gh.Fail("StageRelease", nil)
	// libs/a gets a draft; services/b keeps no release at all.
	if _, err := f.gh.StageRelease("libs/a/v0.2.0", f.merged, "libs/a v0.2.0", "notes", forge.Marks{Latest: true}); err != nil {
		t.Fatal(err)
	}
	got := f.run(t, "--finalize")
	want := "created the missing release of services/b/v0.1.1: https://github.com/fake/repo/releases/tag/services/b/v0.1.1\n" +
		"published the draft release of libs/a/v0.2.0: https://github.com/fake/repo/releases/tag/libs/a/v0.2.0\n"
	if got.code != 0 || got.stdout != want {
		t.Errorf("run = %+v, want %q", got, want)
	}
	created := f.gh.CallsTo("PublishRelease")
	if len(created) != 1 || created[0].Args[0] != "services/b/v0.1.1" {
		t.Errorf("PublishRelease calls = %+v, want services/b created published", created)
	}
}

func TestPublishFinalizeTagsNarrowsTheReleases(t *testing.T) {
	f := newFixture(t, nil)
	if got := f.run(t, "--assets", writeAssets(t, fixtureAssets)); got.code != 0 {
		t.Fatalf("--assets = %+v", got)
	}
	if got := f.run(t, "--finalize", "--tags", "services/b/v0.1.1"); got.code != 0 {
		t.Fatalf("--finalize --tags = %+v", got)
	}
	data := planOfRun(t, f)
	if strings.Join(entryTags(data.Unfinished), ",") != "libs/a/v0.2.0" {
		t.Errorf("unfinished = %+v, want libs/a alone", data.Unfinished)
	}
	got := f.run(t, "--finalize", "--tags", "libs/c/v1.0.0", "--json")
	if got.code == 0 || !strings.Contains(got.stdout, `"code": "usage"`) {
		t.Errorf("unknown tag = %+v, want a usage error", got)
	}
}

func TestPublishFinalizeFloatsOnlyWhatItPublishes(t *testing.T) {
	f, start := newFloatFixture(t,
		floatModule{dir: "libs/a", prefix: "libs/a/", float: true, version: "v1.3.0", existing: []string{"v1.2.0"}, floating: []string{"v1"}},
		floatModule{dir: "libs/b", prefix: "libs/b/", float: true, version: "v2.0.1", existing: []string{"v2.0.0"}, floating: []string{"v2"}},
	)
	if got := f.run(t, "--assets", t.TempDir(), "--json"); got.code != 0 || !strings.Contains(got.stdout, `"floated": []`) {
		t.Fatalf("--assets = %+v, want no floating tag moved", got)
	}
	if at := f.remoteTag("libs/a/v1"); at != start {
		t.Errorf("libs/a/v1 on origin is at %q after --assets, want %s", at, start)
	}
	got := f.run(t, "--finalize", "--tags", "libs/a/v1.3.0")
	if got.code != 0 || !strings.Contains(got.stdout, "moved the floating tag libs/a/v1 to "+f.merged) {
		t.Fatalf("--finalize = %+v", got)
	}
	if at := f.remoteTag("libs/a/v1"); at != f.merged {
		t.Errorf("libs/a/v1 on origin is at %q, want %s", at, f.merged)
	}
	if at := f.remoteTag("libs/b/v2"); at != start {
		t.Errorf("libs/b/v2 on origin is at %q, want it left until libs/b is published", at)
	}
	if got := f.run(t, "--finalize", "--json"); got.code != 0 || !strings.Contains(got.stdout, `"tag": "libs/b/v2"`) ||
		strings.Contains(got.stdout, `"tag": "libs/a/v1"`) {
		t.Errorf("second --finalize = %+v, want libs/b/v2 alone moved", got)
	}
}

func TestPublishFinalizeDryRun(t *testing.T) {
	f := newFixture(t, nil)
	if got := f.run(t, "--assets", t.TempDir()); got.code != 0 {
		t.Fatalf("--assets = %+v", got)
	}
	before := len(f.gh.Calls())
	got := f.run(t, "--finalize", "--dry-run")
	want := "would publish the draft release of libs/a/v0.2.0\n" +
		"would publish the draft release of services/b/v0.1.1\n"
	if got.code != 0 || got.stdout != want {
		t.Errorf("run = %+v, want %q", got, want)
	}
	for _, c := range f.gh.Calls()[before:] {
		if c.Method != "FindRelease" {
			t.Errorf("GitHub call %+v in a dry run, want lookups only", c)
		}
	}
}

func TestPublishFinalizeVerifiesWhatItPublished(t *testing.T) {
	f := newFixture(t, nil)
	f.repo.Run("reset", "-q", "--hard", f.merged)
	if got := f.run(t, "--assets", t.TempDir()); got.code != 0 {
		t.Fatalf("--assets = %+v", got)
	}
	run := &fakeGo{respond: f.served()}
	got := execute(t, f.verifyDeps(t, run, newClock()), f.repo.Path(), nil, "--finalize", "--verify", "--build", "--json")
	if got.code != 0 {
		t.Fatalf("run = %+v", got)
	}
	golden(t, "finalize-verify.json", f.placeholders(got.stdout))
	if downloads := run.downloads(); len(downloads) != 2 || downloads[0].Args[3] != "example.com/a@v0.2.0" {
		t.Errorf("downloads = %+v, want the two published versions", downloads)
	}
}

func TestPublishFinalizeBuildRefusesBeforePublishingWhenHeadIsNotTheReleaseCommit(t *testing.T) {
	f := newFixture(t, nil)
	if got := f.run(t, "--assets", t.TempDir()); got.code != 0 {
		t.Fatalf("--assets = %+v", got)
	}
	run := &fakeGo{respond: f.served()}
	got := execute(t, f.verifyDeps(t, run, newClock()), f.repo.Path(), nil, "--finalize", "--verify", "--build", "--json")
	if got.code == 0 || !strings.Contains(got.stdout, `"code": "usage"`) || !strings.Contains(got.stdout, f.merged) {
		t.Errorf("run = %+v, want the usage error naming the release commit", got)
	}
	if n := len(f.gh.CallsTo("FinalizeRelease")) + len(f.gh.CallsTo("PublishRelease")); n != 0 || len(run.calls) != 0 {
		t.Errorf("FinalizeRelease and PublishRelease calls = %d, go runs %+v; want none", n, run.calls)
	}
}

func TestPublishFinalizeVerifyFailureStillPrintsWhatItPublished(t *testing.T) {
	f := newFixture(t, nil)
	if got := f.run(t, "--assets", t.TempDir()); got.code != 0 {
		t.Fatalf("--assets = %+v", got)
	}
	never := &fakeGo{respond: func(GoCmd) ([]byte, error) { return nil, errors.New("unknown revision") }}
	got := execute(t, f.verifyDeps(t, never, newClock()), f.repo.Path(), nil, "--finalize", "--verify", "--timeout", "10s", "--json")
	if got.code == 0 || !strings.Contains(got.stdout, `"code": "unresolved"`) || !strings.Contains(got.stdout, `"tag": "services/b/v0.1.1"`) {
		t.Errorf("run = %+v, want the published releases and the verification error", got)
	}
}

func TestPublishPhaseUsageErrors(t *testing.T) {
	tests := map[string][]string{
		"--plan and --assets exclude each other":          {"--plan", "--assets", "dist"},
		"--plan and --finalize exclude each other":        {"--plan", "--finalize"},
		"--assets and --finalize exclude each other":      {"--assets", "dist", "--finalize"},
		"--finalize and --verify-only exclude each other": {"--finalize", "--verify-only", "--tags", "v1.0.0"},
		"--plan and --verify-only exclude each other":     {"--plan", "--verify-only", "--tags", "v1.0.0"},
		"--verify and --plan exclude each other":          {"--plan", "--verify"},
		"--verify and --assets exclude each other":        {"--assets", "dist", "--verify"},
		"--tags needs --verify-only or --finalize":        {"--plan", "--tags", "v1.0.0"},
	}
	for want, args := range tests {
		t.Run(want, func(t *testing.T) {
			f := newFixture(t, nil)
			got := f.run(t, append(args, "--json")...)
			if got.code == 0 || !strings.Contains(got.stdout, `"code": "usage"`) || !strings.Contains(got.stdout, want) {
				t.Errorf("run = %+v, want the usage error %q", got, want)
			}
			if tags := f.repo.Run("tag", "-l"); tags != "libs/a/v0.1.0\nservices/b/v0.1.0" || len(f.gh.Calls()) != 0 {
				t.Errorf("tags = %q, GitHub calls %+v; want nothing done", tags, f.gh.Calls())
			}
		})
	}
}

func TestPublishPhasesBuildTheGitHubClientOnce(t *testing.T) {
	f := newFixture(t, nil)
	built := 0
	d := f.deps()
	d.Forge = func(string, git.Runner, func(string) string) (forge.Forge, error) {
		built++
		return f.gh, nil
	}
	if got := execute(t, d, f.repo.Path(), nil, "--assets", writeAssets(t, fixtureAssets)); got.code != 0 {
		t.Fatalf("--assets = %+v", got)
	}
	if got := execute(t, d, f.repo.Path(), nil, "--finalize"); got.code != 0 {
		t.Fatalf("--finalize = %+v", got)
	}
	if built != 2 {
		t.Errorf("clients built = %d, want one per run", built)
	}
}

func TestPublishPhasesReportAFailingStdout(t *testing.T) {
	f := newFixture(t, nil)
	got := executeTo(t, failWriter{}, f.deps(), f.repo.Path(), nil, "--plan", "--json")
	if got.code == 0 || !strings.Contains(got.stderr, "disk full") {
		t.Errorf("--plan = %+v, want the writer's failure", got)
	}
	if err := (PlanReport{}).human(failWriter{}); err == nil {
		t.Error("want the writer's failure")
	}
}

func TestPublishPlanPrintsTheUnfinishedTags(t *testing.T) {
	f := newFixture(t, nil)
	if got := f.run(t, "--assets", t.TempDir()); got.code != 0 {
		t.Fatalf("--assets = %+v", got)
	}
	got := f.run(t, "--plan")
	want := "unfinished libs/a/v0.2.0: libs/a v0.2.0 at " + f.merged + "\n" +
		"unfinished services/b/v0.1.1: services/b v0.1.1 at " + f.merged + "\n"
	if got.code != 0 || got.stdout != want {
		t.Errorf("run = %+v, want %q", got, want)
	}
}

func TestPublishPhasesReportAGitHubFailure(t *testing.T) {
	f := newFixture(t, nil)
	if got := f.run(t, "--assets", t.TempDir()); got.code != 0 {
		t.Fatalf("--assets = %+v", got)
	}
	f.gh.Fail("FinalizeRelease", errors.New("forbidden"))
	got := f.run(t, "--finalize", "--json")
	if got.code == 0 || !strings.Contains(got.stdout, `"code": "github"`) || !strings.Contains(got.stdout, "tags are pushed") {
		t.Errorf("--finalize = %+v, want the GitHub failure", got)
	}
	f.gh.Fail("FindRelease", errors.New("rate limited"))
	got = f.run(t, "--assets", t.TempDir(), "--json")
	if got.code == 0 || !strings.Contains(got.stdout, `"code": "github"`) || !strings.Contains(got.stdout, "rate limited") {
		t.Errorf("--assets = %+v, want the lookup failure", got)
	}
}

func TestPlanReportPrintsPendingAndUnfinishedTogether(t *testing.T) {
	r := PlanReport{
		Pending:    []PlanEntry{{Tag: "libs/a/v0.2.0", Path: "libs/a", Version: "v0.2.0", Commit: "c1"}},
		Unfinished: []PlanEntry{{Tag: "libs/b/v0.1.0", Path: "libs/b", Version: "v0.1.0", Commit: "c1"}},
	}
	var b strings.Builder
	if err := r.human(&b); err != nil {
		t.Fatal(err)
	}
	want := "pending libs/a/v0.2.0: libs/a v0.2.0 at c1\nunfinished libs/b/v0.1.0: libs/b v0.1.0 at c1\n"
	if b.String() != want {
		t.Errorf("human = %q, want %q", b.String(), want)
	}
}

func TestPublishPhasesCompleteOnAForgeWithoutDrafts(t *testing.T) {
	f, start := newFloatFixture(t,
		floatModule{dir: "libs/a", prefix: "libs/a/", float: true, version: "v1.3.0", existing: []string{"v1.2.0"}, floating: []string{"v1"}},
	)
	f.gh = forgetest.NewFake(forgetest.WithoutDrafts())

	if got := planOfRun(t, f); len(got.Pending) != 1 || len(got.Unfinished) != 0 {
		t.Fatalf("--plan = %+v, want the release pending", got)
	}
	assets := writeAssets(t, map[string]string{"libs/a/v1.3.0/a.tar.gz": "archive"})
	if got := f.run(t, "--assets", assets, "--json"); got.code != 0 || !strings.Contains(got.stdout, `"floated": []`) {
		t.Fatalf("--assets = %+v", got)
	}
	if at := f.remoteTag("libs/a/v1"); at != start {
		t.Errorf("libs/a/v1 on origin is at %q after --assets, want %s", at, start)
	}
	if got := planOfRun(t, f); len(got.Pending) != 0 || len(got.Unfinished) != 1 {
		t.Fatalf("--plan after --assets = %+v, want the release unfinished", got)
	}

	if got := f.run(t, "--finalize"); got.code != 0 || !strings.Contains(got.stdout, "moved the floating tag libs/a/v1 to "+f.merged) {
		t.Fatalf("--finalize = %+v", got)
	}
	if at := f.remoteTag("libs/a/v1"); at != f.merged {
		t.Errorf("libs/a/v1 on origin is at %q after --finalize, want %s", at, f.merged)
	}
	if got := planOfRun(t, f); len(got.Pending) != 0 || len(got.Unfinished) != 0 {
		t.Errorf("--plan after --finalize = %+v, want nothing left", got)
	}
	rels := f.gh.Releases()
	if len(rels) != 1 || !rels[0].Final {
		t.Fatalf("releases = %+v, want one final release", rels)
	}
	if data, ok := f.gh.Asset("libs/a/v1.3.0", "a.tar.gz"); !ok || string(data) != "archive" {
		t.Errorf("asset = %q, %v, want the file kept through finalizing", data, ok)
	}
}
