package publish

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	cli "go.vipengele.org/cli/core"
	"go.vipengele.org/cli/spec"

	"github.com/vipengele/modyard/internal/git"
	"github.com/vipengele/modyard/internal/git/gittest"
	"github.com/vipengele/modyard/internal/github"
	"github.com/vipengele/modyard/internal/github/githubtest"
	"github.com/vipengele/modyard/internal/planfile"
)

var update = flag.Bool("update", false, "rewrite the golden files")

// The command repository: services/b requires libs/a, so a releases at level 0
// and b at level 1.
const commandConfig = `version: 1
modules:
  - path: libs/a
    tag_prefix: libs/a/
  - path: services/b
    tag_prefix: services/b/
`

type cmdResult struct {
	code           int
	stdout, stderr string
}

// execute runs the command in dir with deps d, the environment env and args.
func execute(t *testing.T, d CommandDeps, dir string, env map[string]string, args ...string) cmdResult {
	t.Helper()
	var stdout, stderr bytes.Buffer
	e := &spec.Env{
		WorkDir: dir,
		Stdout:  &stdout,
		Stderr:  &stderr,
		LookupEnv: func(key string) (string, bool) {
			v, ok := env[key]
			return v, ok
		},
		Terminal: func(spec.Stream) bool { return false },
	}
	app := cli.New(spec.Identity{Name: "modyard", Owner: "vipengele", Repo: "modyard", EnvPrefix: "MODYARD", DirName: "modyard"})
	app.Add(Command(d))
	code := app.ExecuteArgs(e, append([]string{Name}, args...))
	return cmdResult{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

// fixture is a repository with a merged release plan, its bare origin and the
// GitHub fake the command reaches.
type fixture struct {
	repo   *gittest.Repo
	remote string
	gh     *githubtest.Fake
	// merged is the commit that merged the plan.
	merged string
}

func (f fixture) deps() CommandDeps {
	return CommandDeps{
		Run:    f.repo.Runner(),
		GitHub: func(string, git.Runner, func(string) string) (github.Client, error) { return f.gh, nil },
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
	r := gittest.NewRepo(t)
	r.Write(".modyard.yaml", commandConfig)
	r.Write("libs/a/go.mod", "module example.com/a\n\ngo 1.22\n")
	r.Write("services/b/go.mod", "module example.com/b\n\ngo 1.22\n\nrequire example.com/a v0.1.0\n")
	r.Commit("chore: start", ".")
	r.Tag("libs/a/v0.1.0")
	r.Tag("services/b/v0.1.0")

	r.Write("libs/a/a.go", "package a\n")
	r.Write("libs/a/CHANGELOG.md", "# Changelog\n\n## v0.2.0 - 2026-12-01\n\n### Features\n\n- add a\n")
	r.Write("services/b/go.mod", "module example.com/b\n\ngo 1.22\n\nrequire example.com/a v0.2.0\n")
	r.Write("services/b/CHANGELOG.md", "# Changelog\n\n## v0.1.1 - 2026-12-01\n\n### Dependencies\n\n- example.com/a v0.2.0\n")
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
	return fixture{repo: r, remote: remote, gh: githubtest.NewFake(), merged: merged}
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
	created := f.gh.CallsTo("CreateRelease")
	if len(created) != 2 || created[0].Args[0] != "libs/a/v0.2.0" || created[0].Args[1] != f.merged ||
		created[0].Args[3] != "### Features\n\n- add a" || created[1].Args[2] != "services/b v0.1.1" {
		t.Errorf("CreateRelease calls = %+v", created)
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
	if n := len(f.gh.CallsTo("CreateRelease")); n != 2 {
		t.Errorf("CreateRelease calls = %d, want the first run's 2 alone", n)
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
	f.gh.Fail("CreateRelease", errors.New("service unavailable"))
	got := f.run(t)
	if got.code == 0 || !strings.Contains(got.stderr, "service unavailable") || !strings.Contains(got.stderr, "next run") {
		t.Fatalf("failing run = %+v, want a non-zero exit naming the GitHub failure", got)
	}
	if f.remoteTag("libs/a/v0.2.0") != f.merged || f.remoteTag("services/b/v0.1.1") != f.merged {
		t.Fatal("the tags are not on origin after the push")
	}

	f.gh.Fail("CreateRelease", nil)
	got = f.run(t)
	want := "created the missing release of libs/a/v0.2.0: https://github.com/fake/repo/releases/tag/libs/a/v0.2.0\n" +
		"created the missing release of services/b/v0.1.1: https://github.com/fake/repo/releases/tag/services/b/v0.1.1\n"
	if got.code != 0 || got.stdout != want {
		t.Errorf("sweeping run = %+v, want %q", got, want)
	}
	created := f.gh.CallsTo("CreateRelease")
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
	if n := len(f.gh.CallsTo("CreateRelease")); n != 0 {
		t.Errorf("CreateRelease calls = %d, want none after a failed push", n)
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
	created := f.gh.CallsTo("CreateRelease")
	if len(created) != 2 || created[0].Args[1] != f.merged || created[1].Args[1] != f.merged {
		t.Errorf("CreateRelease calls = %+v, want both targeting the plan commit", created)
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
	r.Write(".modyard.yaml", "version: 1\nmodules:\n  - path: a\n    tag_prefix: \"\"\n")
	r.Write("a/go.mod", "module example.com/a\n\ngo 1.22\n")
	r.Write("a/CHANGELOG.md", "# Changelog\n\n## v0.1.0 - 2026-12-01\n\n- start\n")
	r.Commit("feat: start", ".")
	writePlan(t, r, planfile.File{Version: planfile.SchemaVersion, Releases: []planfile.Release{
		{Path: "a", Module: "example.com/a", Version: "v0.1.0", Tree: r.Run("rev-parse", "HEAD:a"), Reason: planfile.ReasonChanged},
	}})
	merged := r.Commit("chore(release): a@v0.1.0", planfile.FileName)
	remote := r.AddBareRemote("origin")
	f := fixture{repo: r, remote: remote, gh: githubtest.NewFake(), merged: merged}

	if got := f.run(t); got.code != 0 {
		t.Fatalf("run = %+v", got)
	}
	if at := f.remoteTag("v0.1.0"); at != merged {
		t.Errorf("v0.1.0 on origin is at %q, want %s", at, merged)
	}
	created := f.gh.CallsTo("CreateRelease")
	if len(created) != 1 || created[0].Args[0] != "v0.1.0" || created[0].Args[1] != merged || created[0].Args[2] != "v0.1.0" || created[0].Args[3] != "- start" {
		t.Errorf("CreateRelease calls = %+v, want release v0.1.0 named v0.1.0", created)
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

func TestRunURLNeedsEveryVariable(t *testing.T) {
	env := map[string]string{"GITHUB_SERVER_URL": "https://ghe.example", "GITHUB_REPOSITORY": "o/r"}
	if got := runURL(func(k string) string { return env[k] }); got != "" {
		t.Errorf("runURL = %q, want none without GITHUB_RUN_ID", got)
	}
}

func TestHumanReportsAFailingWriter(t *testing.T) {
	if err := (Report{}).human(failWriter{}); err == nil {
		t.Error("want the writer's failure")
	}
}
