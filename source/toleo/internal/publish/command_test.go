package publish

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"github.com/pedromvgomes/toleo/internal/forge"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	cli "go.vipengele.org/cli/core"
	"go.vipengele.org/cli/spec"

	"github.com/pedromvgomes/toleo/internal/forge/forgetest"
	"github.com/pedromvgomes/toleo/internal/git"
	"github.com/pedromvgomes/toleo/internal/git/gittest"
	"github.com/pedromvgomes/toleo/internal/planfile"
)

var update = flag.Bool("update", false, "rewrite the golden files")

// The command repository: services/b requires libs/a, so a releases at level 0
// and b at level 1.
const commandConfig = `version: 1
modules:
  - path: libs/a
    language: go
    tag_prefix: libs/a/
  - path: services/b
    language: go
    tag_prefix: services/b/
`

type cmdResult struct {
	code           int
	stdout, stderr string
}

// execute runs the command in dir with deps d, the environment env and args.
func execute(t *testing.T, d CommandDeps, dir string, env map[string]string, args ...string) cmdResult {
	t.Helper()
	var stdout bytes.Buffer
	res := executeTo(t, &stdout, d, dir, env, args...)
	res.stdout = stdout.String()
	return res
}

// executeTo is execute with the standard output going to stdout.
func executeTo(t *testing.T, stdout io.Writer, d CommandDeps, dir string, env map[string]string, args ...string) cmdResult {
	t.Helper()
	var stderr bytes.Buffer
	e := &spec.Env{
		WorkDir: dir,
		Stdout:  stdout,
		Stderr:  &stderr,
		LookupEnv: func(key string) (string, bool) {
			v, ok := env[key]
			return v, ok
		},
		Terminal: func(spec.Stream) bool { return false },
	}
	app := cli.New(spec.Identity{Name: "toleo", Owner: "toleo", Repo: "toleo", EnvPrefix: "TOLEO", DirName: "toleo"})
	app.Add(Command(d))
	code := app.ExecuteArgs(e, append([]string{Name}, args...))
	return cmdResult{code: code, stderr: stderr.String()}
}

// fixture is a repository with a merged release plan, its bare origin and the
// GitHub fake the command reaches.
type fixture struct {
	repo   *gittest.Repo
	remote string
	gh     *forgetest.Fake
	// merged is the commit that merged the plan.
	merged string
	// a and b are the hashes of libs/a v0.2.0 and services/b v0.1.1 at merged.
	a, b [2]string
}

func (f fixture) deps() CommandDeps {
	return CommandDeps{
		Run:   f.repo.Runner(),
		Forge: func(string, git.Runner, func(string) string) (forge.Forge, error) { return f.gh, nil },
	}
}

func (f fixture) run(t *testing.T, args ...string) cmdResult {
	t.Helper()
	return execute(t, f.deps(), f.repo.Path(), nil, args...)
}

// remoteTag returns the commit tag points to in the origin, or "" when the
// origin lacks it.
func (f fixture) remoteTag(tag string) string {
	out, err := f.repo.Runner()(f.remote, "rev-parse", "--verify", "--quiet", "refs/tags/"+tag+"^{commit}")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// newFixture returns a repository whose libs/a and services/b are tagged
// v0.1.0 and then gain the release of a v0.2.0 and b v0.1.1. The plan is
// merged by a commit of its own and followed by a commit that touches only a
// README, and main is pushed to origin. edit, when not nil, changes the plan
// before it is written.
func newFixture(t *testing.T, edit func(*planfile.File)) fixture {
	t.Helper()
	return newConfiguredFixture(t, commandConfig, edit)
}

// newConfiguredFixture is [newFixture] with config as .toleo.yaml.
func newConfiguredFixture(t *testing.T, config string, edit func(*planfile.File)) fixture {
	t.Helper()
	r := gittest.NewRepo(t)
	r.Write(".toleo.yaml", config)
	r.Write("libs/a/go.mod", "module example.com/a\n\ngo 1.22\n")
	r.Write("services/b/go.mod", "module example.com/b\n\ngo 1.22\n\nrequire example.com/a v0.1.0\n")
	r.Commit("chore: start", ".")
	r.Tag("libs/a/v0.1.0")
	r.Tag("services/b/v0.1.0")

	files := map[string]string{
		"libs/a/go.mod":           "module example.com/a\n\ngo 1.22\n",
		"libs/a/a.go":             "package a\n",
		"libs/a/CHANGELOG.md":     "# Changelog\n\n## v0.2.0 - 2026-12-01\n\n### Features\n\n- add a\n",
		"services/b/go.mod":       "module example.com/b\n\ngo 1.22\n\nrequire example.com/a v0.2.0\n",
		"services/b/CHANGELOG.md": "# Changelog\n\n## v0.1.1-beta.1 - 2026-12-01\n\n- try b\n\n## v0.1.1 - 2026-12-01\n\n### Dependencies\n\n- example.com/a v0.2.0\n",
	}
	a := moduleSums(t, files, "libs/a", "example.com/a", "v0.2.0")
	files["services/b/go.sum"] = "example.com/a v0.2.0 " + a[0] + "\nexample.com/a v0.2.0/go.mod " + a[1] + "\n"
	for p, data := range files {
		r.Write(p, data)
	}
	r.Commit("feat: add a", ".")
	f := planfile.File{Version: planfile.SchemaVersion, Releases: []planfile.Release{
		{Path: "libs/a", Module: "example.com/a", Previous: "v0.1.0", Version: "v0.2.0", Level: 0,
			Tree: r.Run("rev-parse", "HEAD:libs/a"), Reason: planfile.ReasonChanged},
		{Path: "services/b", Module: "example.com/b", Previous: "v0.1.0", Version: "v0.1.1", Level: 1,
			Tree: r.Run("rev-parse", "HEAD:services/b"), Reason: planfile.ReasonCascade},
	}}
	if edit != nil {
		edit(&f)
	}
	writePlan(t, r, f)
	merged := r.Commit("chore(release): libs/a@v0.2.0, services/b@v0.1.1", planfile.FileName)
	r.Write("README.md", "# repo\n")
	r.Commit("docs: readme", "README.md")

	remote := r.AddBareRemote("origin")
	r.Run("push", "-q", "origin", "main")
	return fixture{repo: r, remote: remote, gh: forgetest.NewFake(), merged: merged,
		a: a, b: moduleSums(t, files, "services/b", "example.com/b", "v0.1.1")}
}

func writePlan(t *testing.T, r *gittest.Repo, f planfile.File) {
	t.Helper()
	var b bytes.Buffer
	if err := planfile.Write(&b, f); err != nil {
		t.Fatal(err)
	}
	r.Write(planfile.FileName, b.String())
}

func golden(t *testing.T, name, got string) {
	t.Helper()
	p := filepath.Join("testdata", name)
	if *update {
		if err := os.WriteFile(p, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Errorf("output differs from %s:\n%s", p, got)
	}
}

func TestPublishTagsThePlanCommitAndPushesToOrigin(t *testing.T) {
	f := newFixture(t, nil)
	got := f.run(t, "--json")
	if got.code != 0 {
		t.Fatalf("exit code = %d, stdout %q, stderr %q", got.code, got.stdout, got.stderr)
	}
	golden(t, "publish.json", got.stdout)
	for _, tag := range []string{"libs/a/v0.2.0", "services/b/v0.1.1"} {
		if at := f.remoteTag(tag); at != f.merged {
			t.Errorf("%s on origin is at %q, want the plan commit %s, not HEAD", tag, at, f.merged)
		}
		if typ := f.repo.Run("cat-file", "-t", tag); typ != "tag" {
			t.Errorf("%s is a %s, want an annotated tag", tag, typ)
		}
	}
	if msg := f.repo.Run("tag", "-l", "--format=%(contents)", "services/b/v0.1.1"); msg != "services/b v0.1.1" {
		t.Errorf("tag message = %q", msg)
	}
	created := f.gh.CallsTo("PublishRelease")
	if len(created) != 2 || created[0].Args[0] != "libs/a/v0.2.0" || created[0].Args[1] != f.merged ||
		created[0].Args[3] != "### Features\n\n- add a" || created[1].Args[2] != "services/b v0.1.1" {
		t.Errorf("PublishRelease calls = %+v", created)
	}
}

func TestPublishSecondRunCreatesNothing(t *testing.T) {
	f := newFixture(t, nil)
	if got := f.run(t); got.code != 0 {
		t.Fatalf("first run exit code = %d, stderr %q", got.code, got.stderr)
	}
	got := f.run(t)
	if got.code != 0 || got.stdout != "nothing to release\n" {
		t.Errorf("second run = %+v, want exit 0 and nothing to release", got)
	}
	if n := len(f.gh.CallsTo("PublishRelease")); n != 2 {
		t.Errorf("PublishRelease calls = %d, want the first run's 2 alone", n)
	}
}

func TestPublishPrintsTheReleasesItCreates(t *testing.T) {
	f := newFixture(t, nil)
	got := f.run(t)
	want := "released libs/a v0.2.0 as libs/a/v0.2.0: https://github.com/fake/repo/releases/tag/libs/a/v0.2.0\n" +
		"released services/b v0.1.1 as services/b/v0.1.1: https://github.com/fake/repo/releases/tag/services/b/v0.1.1\n"
	if got.code != 0 || got.stdout != want {
		t.Errorf("run = %+v, want %q", got, want)
	}
}

func TestPublishSweepsTheReleasesAFailedRunLeftMissing(t *testing.T) {
	f := newFixture(t, nil)
	f.gh.Fail("PublishRelease", errors.New("service unavailable"))
	got := f.run(t)
	if got.code == 0 || !strings.Contains(got.stderr, "service unavailable") || !strings.Contains(got.stderr, "next run") {
		t.Fatalf("failing run = %+v, want a non-zero exit naming the GitHub failure", got)
	}
	if f.remoteTag("libs/a/v0.2.0") != f.merged || f.remoteTag("services/b/v0.1.1") != f.merged {
		t.Fatal("the tags are not on origin after the push")
	}

	f.gh.Fail("PublishRelease", nil)
	got = f.run(t)
	want := "created the missing release of libs/a/v0.2.0: https://github.com/fake/repo/releases/tag/libs/a/v0.2.0\n" +
		"created the missing release of services/b/v0.1.1: https://github.com/fake/repo/releases/tag/services/b/v0.1.1\n"
	if got.code != 0 || got.stdout != want {
		t.Errorf("sweeping run = %+v, want %q", got, want)
	}
	created := f.gh.CallsTo("PublishRelease")
	if last := created[len(created)-1]; last.Args[3] != "### Dependencies\n\n- example.com/a v0.2.0" {
		t.Errorf("swept release body = %q, want the changelog section", last.Args[3])
	}
}

func TestPublishPushIsAtomic(t *testing.T) {
	f := newFixture(t, nil)
	// origin holds services/b/v0.1.1 at another commit, which the local
	// repository lacks, so pushing that tag is rejected.
	f.repo.Run("tag", "services/b/v0.1.1", "HEAD~2")
	f.repo.Run("push", "-q", "origin", "refs/tags/services/b/v0.1.1")
	f.repo.Run("tag", "-d", "services/b/v0.1.1")

	got := f.run(t, "--json")
	if got.code == 0 || !strings.Contains(got.stdout, `"code": "git"`) {
		t.Fatalf("run = %+v, want a git error", got)
	}
	if at := f.remoteTag("libs/a/v0.2.0"); at != "" {
		t.Errorf("libs/a/v0.2.0 reached origin at %s although the push of services/b/v0.1.1 was rejected", at)
	}
	if n := len(f.gh.CallsTo("PublishRelease")); n != 0 {
		t.Errorf("PublishRelease calls = %d, want none after a failed push", n)
	}
}

func TestPublishRerunAfterAFailedPushTagsThePlanCommit(t *testing.T) {
	f := newFixture(t, nil)
	// origin holds services/b/v0.1.1 at another commit, so the first push is
	// rejected.
	f.repo.Run("tag", "services/b/v0.1.1", "HEAD~2")
	f.repo.Run("push", "-q", "origin", "refs/tags/services/b/v0.1.1")
	f.repo.Run("tag", "-d", "services/b/v0.1.1")
	if got := f.run(t); got.code == 0 {
		t.Fatalf("first run = %+v, want the push rejected", got)
	}
	if tags := f.repo.Run("tag", "-l"); tags != "libs/a/v0.1.0\nservices/b/v0.1.0" {
		t.Errorf("local tags after the failed push = %q, want the run's tags deleted", tags)
	}

	f.repo.Run("push", "-q", "origin", ":refs/tags/services/b/v0.1.1")
	if got := f.run(t); got.code != 0 {
		t.Fatalf("second run = %+v, want it to publish", got)
	}
	for _, tag := range []string{"libs/a/v0.2.0", "services/b/v0.1.1"} {
		if at := f.remoteTag(tag); at != f.merged {
			t.Errorf("%s on origin is at %q, want the plan commit %s", tag, at, f.merged)
		}
	}
	created := f.gh.CallsTo("PublishRelease")
	if len(created) != 2 || created[0].Args[1] != f.merged || created[1].Args[1] != f.merged {
		t.Errorf("PublishRelease calls = %+v, want both targeting the plan commit", created)
	}
}

func TestPublishRefusalTagsNothing(t *testing.T) {
	tests := map[string]struct {
		edit  func(*planfile.File)
		parts []string
	}{
		"tree drift": {
			edit:  func(f *planfile.File) { f.Releases[1].Tree = strings.Repeat("0", 40) },
			parts: []string{`"code": "drift"`, "services/b has tree"},
		},
		"guardrail": {
			edit:  func(f *planfile.File) { f.Releases[0].Version = "v0.3.0" },
			parts: []string{`"code": "guard"`, "unreleased-dependency"},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, tt.edit)
			got := f.run(t, "--json")
			if got.code == 0 {
				t.Fatalf("run = %+v, want a non-zero exit", got)
			}
			for _, p := range tt.parts {
				if !strings.Contains(got.stdout, p) {
					t.Errorf("stdout %q lacks %q", got.stdout, p)
				}
			}
			if tags := f.repo.Run("tag", "-l"); tags != "libs/a/v0.1.0\nservices/b/v0.1.0" {
				t.Errorf("tags = %q, want no new tag", tags)
			}
			if n := len(f.gh.Calls()); n != 0 {
				t.Errorf("GitHub calls = %d, want none", n)
			}
		})
	}
}

func TestPublishDryRunCreatesNoTagAndNoRelease(t *testing.T) {
	f := newFixture(t, nil)
	got := f.run(t, "--dry-run")
	want := "would tag libs/a/v0.2.0 at " + f.merged + "\n" +
		"would tag services/b/v0.1.1 at " + f.merged + "\n" +
		"would push libs/a/v0.2.0, services/b/v0.1.1 to origin\n" +
		"would create release \"libs/a v0.2.0\" for libs/a/v0.2.0\n" +
		"would create release \"services/b v0.1.1\" for services/b/v0.1.1\n"
	if got.code != 0 || got.stdout != want {
		t.Errorf("run = %+v, want %q", got, want)
	}
	if tags := f.repo.Run("tag", "-l"); tags != "libs/a/v0.1.0\nservices/b/v0.1.0" {
		t.Errorf("tags = %q, want no new tag", tags)
	}
	if calls := f.gh.Calls(); len(calls) != 0 {
		t.Errorf("GitHub calls = %+v, want none", calls)
	}

	got = f.run(t, "--dry-run", "--json")
	var env struct {
		Data Report `json:"data"`
	}
	if err := json.Unmarshal([]byte(got.stdout), &env); err != nil || got.code != 0 {
		t.Fatalf("run = %+v, %v", got, err)
	}
	if len(env.Data.Released) != 2 || env.Data.Released[0].ReleaseURL != "" || got.stderr != want {
		t.Errorf("envelope = %+v, stderr %q; want both releases without URLs and the plan on stderr", env.Data, got.stderr)
	}
}

func TestPublishTagMessageLinksTheWorkflowRun(t *testing.T) {
	f := newFixture(t, nil)
	env := map[string]string{"GITHUB_SERVER_URL": "https://github.com/", "GITHUB_REPOSITORY": "o/r", "GITHUB_RUN_ID": "42"}
	if got := execute(t, f.deps(), f.repo.Path(), env); got.code != 0 {
		t.Fatalf("run = %+v", got)
	}
	want := "libs/a v0.2.0\n\nhttps://github.com/o/r/actions/runs/42"
	if msg := f.repo.Run("tag", "-l", "--format=%(contents)", "libs/a/v0.2.0"); strings.TrimSpace(msg) != want {
		t.Errorf("tag message = %q, want %q", msg, want)
	}
}

func TestPublishEmptyTagPrefixTagsBareVersions(t *testing.T) {
	r := gittest.NewRepo(t)
	r.Write(".toleo.yaml", "version: 1\nmodules:\n  - path: a\n    language: go\n    tag_prefix: \"\"\n")
	r.Write("a/go.mod", "module example.com/a\n\ngo 1.22\n")
	r.Write("a/CHANGELOG.md", "# Changelog\n\n## v0.1.0 - 2026-12-01\n\n- start\n")
	r.Commit("feat: start", ".")
	writePlan(t, r, planfile.File{Version: planfile.SchemaVersion, Releases: []planfile.Release{
		{Path: "a", Module: "example.com/a", Version: "v0.1.0", Tree: r.Run("rev-parse", "HEAD:a"), Reason: planfile.ReasonChanged},
	}})
	merged := r.Commit("chore(release): a@v0.1.0", planfile.FileName)
	remote := r.AddBareRemote("origin")
	f := fixture{repo: r, remote: remote, gh: forgetest.NewFake(), merged: merged}

	if got := f.run(t); got.code != 0 {
		t.Fatalf("run = %+v", got)
	}
	if at := f.remoteTag("v0.1.0"); at != merged {
		t.Errorf("v0.1.0 on origin is at %q, want %s", at, merged)
	}
	created := f.gh.CallsTo("PublishRelease")
	if len(created) != 1 || created[0].Args[0] != "v0.1.0" || created[0].Args[1] != merged || created[0].Args[2] != "v0.1.0" || created[0].Args[3] != "- start" {
		t.Errorf("PublishRelease calls = %+v, want release v0.1.0 named v0.1.0", created)
	}
}

func TestPublishWithoutAPlanUsesTheDefaultSeams(t *testing.T) {
	got := execute(t, CommandDeps{}, t.TempDir(), nil)
	if got.code != 0 || got.stdout != "nothing to release\n" {
		t.Errorf("run = %+v, want nothing to release", got)
	}
}

func TestPublishRunsInTheProcessDirectoryWithoutAWorkDir(t *testing.T) {
	got := execute(t, CommandDeps{}, "", nil)
	if got.code != 0 || got.stdout != "nothing to release\n" {
		t.Errorf("run = %+v, want nothing to release in a directory without a plan", got)
	}
}

func TestHumanReportsAFailingWriter(t *testing.T) {
	if err := (Report{}).human(failWriter{}); err == nil {
		t.Error("want the writer's failure")
	}
}

// verifyDeps are the fixture's deps with run as the go command and clock
// pacing the retries.
func (f fixture) verifyDeps(t *testing.T, run *fakeGo, clock *fakeClock) CommandDeps {
	d := f.deps()
	d.Go = run.run
	d.Now = clock.Now
	d.Sleep = clock.Sleep
	d.TempDir = func() (string, error) { return os.MkdirTemp(t.TempDir(), "verify-") }
	return d
}

// served serves the fixture's releases with their hashes at the release
// commit.
func (f fixture) served() func(GoCmd) ([]byte, error) {
	return served(map[string][2]string{"example.com/a@v0.2.0": f.a, "example.com/b@v0.1.1": f.b})
}

// placeholders is out with each of the fixture's hashes replaced by the
// placeholder the golden files name it by, since a hash changes with every
// byte of the files it hashes.
func (f fixture) placeholders(out string) string {
	return strings.NewReplacer(f.a[0], "h1:zip-a=", f.a[1], "h1:mod-a=", f.b[0], "h1:zip-b=", f.b[1], "h1:mod-b=").Replace(out)
}

func TestPublishVerifyVerifiesWhatTheRunReleased(t *testing.T) {
	f := newFixture(t, nil)
	f.repo.Run("reset", "-q", "--hard", f.merged)
	run := &fakeGo{respond: f.served()}
	got := execute(t, f.verifyDeps(t, run, newClock()), f.repo.Path(), nil, "--verify", "--build", "--json")
	if got.code != 0 {
		t.Fatalf("run = %+v", got)
	}
	golden(t, "publish-verify.json", f.placeholders(got.stdout))
	downloads := run.downloads()
	if len(downloads) != 2 || downloads[0].Args[3] != "example.com/a@v0.2.0" || downloads[1].Args[3] != "example.com/b@v0.1.1" {
		t.Errorf("downloads = %+v, want the two released versions", downloads)
	}
	if b := run.calls[len(run.calls)-1]; b.Args[0] != "build" || b.Dir != filepath.Join(f.repo.Path(), "services", "b") {
		t.Errorf("last go run = %+v, want the build of services/b", b)
	}
}

func TestPublishVerifyBuildChecksHeadOnlyForWhatItTags(t *testing.T) {
	f := newFixture(t, nil)
	f.repo.Run("reset", "-q", "--hard", f.merged)
	run := &fakeGo{respond: f.served()}
	if got := execute(t, f.verifyDeps(t, run, newClock()), f.repo.Path(), nil, "--verify", "--build", "--json"); got.code != 0 {
		t.Fatalf("first run = %+v", got)
	}
	f.repo.Run("commit", "-q", "--allow-empty", "-m", "chore: move on")
	run = &fakeGo{respond: f.served()}
	got := execute(t, f.verifyDeps(t, run, newClock()), f.repo.Path(), nil, "--verify", "--build")
	if got.code != 0 || got.stdout != "nothing to release\n" {
		t.Errorf("second run = %+v, want exit 0 and nothing to release", got)
	}
	if len(run.calls) != 0 {
		t.Errorf("go runs = %+v, want none", run.calls)
	}
}

func TestPublishVerifyBuildRefusesBeforeTaggingWhenHeadIsNotTheReleaseCommit(t *testing.T) {
	f := newFixture(t, nil)
	run := &fakeGo{respond: f.served()}
	got := execute(t, f.verifyDeps(t, run, newClock()), f.repo.Path(), nil, "--verify", "--build", "--json")
	if got.code == 0 || !strings.Contains(got.stdout, `"code": "usage"`) || !strings.Contains(got.stdout, f.merged) {
		t.Errorf("run = %+v, want the usage error naming the release commit", got)
	}
	if tags := f.repo.Run("tag", "-l"); tags != "libs/a/v0.1.0\nservices/b/v0.1.0" {
		t.Errorf("tags = %q, want no new tag", tags)
	}
	if tag := f.remoteTag("libs/a/v0.2.0"); tag != "" {
		t.Errorf("origin tag = %q, want none", tag)
	}
	if n := len(f.gh.Calls()); n != 0 {
		t.Errorf("GitHub calls = %d, want none", n)
	}
	if len(run.calls) != 0 {
		t.Errorf("go runs = %+v, want none", run.calls)
	}
}

func TestPublishVerifyPrintsOneLinePerTag(t *testing.T) {
	f := newFixture(t, nil)
	got := execute(t, f.verifyDeps(t, &fakeGo{respond: f.served()}, newClock()), f.repo.Path(), nil, "--verify")
	want := "released libs/a v0.2.0 as libs/a/v0.2.0: https://github.com/fake/repo/releases/tag/libs/a/v0.2.0\n" +
		"released services/b v0.1.1 as services/b/v0.1.1: https://github.com/fake/repo/releases/tag/services/b/v0.1.1\n" +
		"verified libs/a/v0.2.0: " + f.a[0] + " " + f.a[1] + "\n" +
		"verified services/b/v0.1.1: " + f.b[0] + " " + f.b[1] + "\n"
	if got.code != 0 || got.stdout != want {
		t.Errorf("run = %+v, want %q", got, want)
	}
}

func TestPublishVerifyMismatchFails(t *testing.T) {
	f := newFixture(t, nil)
	run := &fakeGo{respond: served(map[string][2]string{
		"example.com/a@v0.2.0": {"h1:other-zip=", f.a[1]},
		"example.com/b@v0.1.1": f.b,
	})}
	got := execute(t, f.verifyDeps(t, run, newClock()), f.repo.Path(), nil, "--verify", "--json")
	if got.code == 0 {
		t.Fatalf("run = %+v, want a non-zero exit", got)
	}
	for _, part := range []string{`"matches": false`, `"ok": false`, `"released": [`} {
		if !strings.Contains(got.stdout, part) {
			t.Errorf("stdout %q lacks %q", got.stdout, part)
		}
	}
	for _, part := range []string{"example.com/a v0.2.0", f.a[0], "h1:other-zip="} {
		if !strings.Contains(got.stderr, part) {
			t.Errorf("stderr %q lacks %q", got.stderr, part)
		}
	}
}

func TestPublishVerifyInADryRunVerifiesNothing(t *testing.T) {
	f := newFixture(t, nil)
	run := &fakeGo{respond: f.served()}
	got := execute(t, f.verifyDeps(t, run, newClock()), f.repo.Path(), nil, "--verify", "--dry-run", "--json")
	if got.code != 0 || strings.Contains(got.stdout, "verification") {
		t.Errorf("run = %+v, want a report without a verification", got)
	}
	if len(run.calls) != 0 {
		t.Errorf("go runs = %+v, want none", run.calls)
	}
}

func TestPublishVerifyFailurePrintsWhatTheRunReleased(t *testing.T) {
	never := func(fixture) func(GoCmd) ([]byte, error) {
		return func(GoCmd) ([]byte, error) { return nil, errors.New("unknown revision") }
	}
	unbuildable := func(f fixture) func(GoCmd) ([]byte, error) {
		return func(c GoCmd) ([]byte, error) {
			if c.Args[0] == "build" {
				return nil, errors.New("missing go.sum entry")
			}
			return f.served()(c)
		}
	}
	tests := map[string]struct {
		respond func(fixture) func(GoCmd) ([]byte, error)
		// noTempDir makes every temporary directory fail.
		noTempDir bool
		args      []string
		code      string
		message   string
	}{
		"unresolved":        {respond: never, args: []string{"--timeout", "10s"}, code: CodeUnresolved, message: "within 10s"},
		"build failure":     {respond: unbuildable, args: []string{"--build"}, code: CodeBuild, message: "missing go.sum entry"},
		"no temporary root": {respond: fixture.served, noTempDir: true, code: CodeVerify, message: "no space left"},
	}
	released := []string{
		"released libs/a v0.2.0 as libs/a/v0.2.0: https://github.com/fake/repo/releases/tag/libs/a/v0.2.0\n",
		"released services/b v0.1.1 as services/b/v0.1.1: https://github.com/fake/repo/releases/tag/services/b/v0.1.1\n",
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			for _, mode := range []string{"json", "human"} {
				t.Run(mode, func(t *testing.T) {
					f := newFixture(t, nil)
					f.repo.Run("reset", "-q", "--hard", f.merged)
					d := f.verifyDeps(t, &fakeGo{respond: tt.respond(f)}, newClock())
					if tt.noTempDir {
						d.TempDir = func() (string, error) { return "", errors.New("no space left") }
					}
					args := append([]string{"--verify"}, tt.args...)
					if mode == "json" {
						args = append(args, "--json")
					}
					got := execute(t, d, f.repo.Path(), nil, args...)
					if got.code == 0 || !strings.Contains(got.stderr, tt.message) {
						t.Fatalf("run = %+v, want a non-zero exit with %q on stderr", got, tt.message)
					}
					if f.remoteTag("libs/a/v0.2.0") != f.merged || f.remoteTag("services/b/v0.1.1") != f.merged {
						t.Fatal("the tags are not on origin")
					}
					if mode == "human" {
						if want := strings.Join(released, ""); got.stdout != want {
							t.Errorf("stdout = %q, want the releases %q", got.stdout, want)
						}
						return
					}
					var env struct {
						Data Report `json:"data"`
					}
					if err := json.Unmarshal([]byte(got.stdout), &env); err != nil {
						t.Fatalf("stdout %q: %v", got.stdout, err)
					}
					v := env.Data.Verification
					if len(env.Data.Released) != 2 || env.Data.Released[1].Tag != "services/b/v0.1.1" || v == nil || v.OK ||
						v.Verified == nil || v.Error == nil || v.Error.Code != tt.code || !strings.Contains(v.Error.Message, tt.message) {
						t.Errorf("data = %+v, verification %+v; want both releases and the %s error", env.Data, v, tt.code)
					}
				})
			}
		})
	}
}

func TestPublishVerifyOnlyVerifiesTheTagsAndPublishesNothing(t *testing.T) {
	f := newFixture(t, nil)
	if got := f.run(t); got.code != 0 {
		t.Fatalf("publish = %+v", got)
	}
	for _, args := range [][]string{
		{"--verify-only", "--tags", "libs/a/v0.2.0, services/b/v0.1.1", "--json"},
		{"--verify-only", "--tags", "libs/a/v0.2.0,services/b/v0.1.1", "--dry-run", "--json"},
	} {
		run := &fakeGo{respond: f.served()}
		got := execute(t, f.verifyDeps(t, run, newClock()), f.repo.Path(), nil, args...)
		if got.code != 0 {
			t.Fatalf("%q = %+v", args, got)
		}
		golden(t, "verify-only.json", f.placeholders(got.stdout))
		if len(run.calls) != 2 {
			t.Errorf("%q ran go %d times, want a download per tag", args, len(run.calls))
		}
	}
	if n := len(f.gh.CallsTo("PublishRelease")); n != 2 {
		t.Errorf("PublishRelease calls = %d, want the publish's 2 alone", n)
	}

	got := execute(t, f.verifyDeps(t, &fakeGo{respond: f.served()}, newClock()), f.repo.Path(), nil, "--verify-only", "--tags", "libs/a/v0.2.0")
	if want := "verified libs/a/v0.2.0: " + f.a[0] + " " + f.a[1] + "\n"; got.code != 0 || got.stdout != want {
		t.Errorf("run = %+v, want %q", got, want)
	}
}

func TestPublishVerifyOnlyBuildNeedsHeadAtTheTagsCommit(t *testing.T) {
	f := newFixture(t, nil)
	if got := f.run(t); got.code != 0 {
		t.Fatalf("publish = %+v", got)
	}
	run := &fakeGo{respond: f.served()}
	got := execute(t, f.verifyDeps(t, run, newClock()), f.repo.Path(), nil,
		"--verify-only", "--tags", "libs/a/v0.2.0,services/b/v0.1.1", "--build", "--json")
	if got.code == 0 || !strings.Contains(got.stdout, `"code": "usage"`) || !strings.Contains(got.stdout, f.merged) {
		t.Errorf("run = %+v, want the usage error naming the tag's commit", got)
	}
	if len(run.calls) != 0 {
		t.Errorf("go runs = %+v, want none", run.calls)
	}

	f.repo.Run("reset", "-q", "--hard", f.merged)
	run = &fakeGo{respond: f.served()}
	got = execute(t, f.verifyDeps(t, run, newClock()), f.repo.Path(), nil,
		"--verify-only", "--tags", "libs/a/v0.2.0,services/b/v0.1.1", "--build", "--json")
	if got.code != 0 {
		t.Fatalf("run = %+v, want the build of the tag at HEAD", got)
	}
	if b := run.calls[len(run.calls)-1]; b.Args[0] != "build" {
		t.Errorf("last go run = %+v, want a build", b)
	}
}

func TestPublishVerifyOnlyFails(t *testing.T) {
	f := newFixture(t, nil)
	if got := f.run(t); got.code != 0 {
		t.Fatalf("publish = %+v", got)
	}
	never := &fakeGo{respond: func(GoCmd) ([]byte, error) { return nil, errors.New("unknown revision") }}
	tampered := &fakeGo{respond: served(map[string][2]string{"example.com/a@v0.2.0": {f.a[0], "h1:other-mod="}})}
	tests := map[string]struct {
		run   *fakeGo
		tags  string
		parts []string
	}{
		"unknown tag": {run: &fakeGo{}, tags: "libs/a/v9.9.9", parts: []string{`"code": "git"`}},
		"unresolved":  {run: never, tags: "libs/a/v0.2.0", parts: []string{`"code": "unresolved"`}},
		"mismatch":    {run: tampered, tags: "libs/a/v0.2.0", parts: []string{`"matches": false`, `"ok": false`}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			got := execute(t, f.verifyDeps(t, tt.run, newClock()), f.repo.Path(), nil, "--verify-only", "--tags", tt.tags, "--json")
			if got.code == 0 {
				t.Fatalf("run = %+v, want a non-zero exit", got)
			}
			for _, p := range tt.parts {
				if !strings.Contains(got.stdout, p) {
					t.Errorf("stdout %q lacks %q", got.stdout, p)
				}
			}
		})
	}
}

func TestPublishVerificationUsageErrors(t *testing.T) {
	tests := map[string][]string{
		"--verify and --verify-only exclude each other":            {"--verify", "--verify-only", "--tags", "v1.0.0"},
		"--tags needs --verify-only or --finalize":                 {"--tags", "v1.0.0"},
		"--verify-only needs --tags":                               {"--verify-only", "--tags", " , "},
		"--build needs --verify or --verify-only":                  {"--build"},
		`--timeout \"soon\" is not a positive duration such as 5m`: {"--verify", "--timeout", "soon"},
		`--timeout \"0s\" is not a positive duration such as 5m`:   {"--verify", "--timeout", "0s"},
	}
	for want, args := range tests {
		t.Run(want, func(t *testing.T) {
			f := newFixture(t, nil)
			got := f.run(t, append(args, "--json")...)
			if got.code == 0 || !strings.Contains(got.stdout, `"code": "usage"`) || !strings.Contains(got.stdout, want) {
				t.Errorf("run = %+v, want the usage error %q", got, want)
			}
			if tags := f.repo.Run("tag", "-l"); tags != "libs/a/v0.1.0\nservices/b/v0.1.0" {
				t.Errorf("tags = %q, want no new tag", tags)
			}
		})
	}
}

func TestPublishReportsAFailingStdout(t *testing.T) {
	f := newFixture(t, nil)
	got := executeTo(t, failWriter{}, f.verifyDeps(t, &fakeGo{respond: f.served()}, newClock()), f.repo.Path(), nil, "--json")
	if got.code == 0 || !strings.Contains(got.stderr, "disk full") {
		t.Errorf("publish = %+v, want the writer's failure", got)
	}
	got = executeTo(t, failWriter{}, f.verifyDeps(t, &fakeGo{respond: f.served()}, newClock()), f.repo.Path(), nil,
		"--verify-only", "--tags", "libs/a/v0.2.0", "--json")
	if got.code == 0 || !strings.Contains(got.stderr, "disk full") {
		t.Errorf("verify-only = %+v, want the writer's failure", got)
	}
}
