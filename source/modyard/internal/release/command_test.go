package release

import (
	"bytes"
	"encoding/json"
	"errors"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	cli "go.vipengele.org/cli/core"
	"go.vipengele.org/cli/spec"

	"github.com/vipengele/modyard/internal/git/gittest"
	"github.com/vipengele/modyard/internal/output"
)

// The command repository: b requires a and cascades from it, c is unrelated to both. Every
// module is tagged v0.1.0.
const commandConfig = `version: 1
modules:
  - path: libs/a
    tag_prefix: libs/a/
  - path: libs/b
    tag_prefix: libs/b/
    bump_on: [libs/a]
  - path: services/c
    tag_prefix: services/c/
`

var commandNow = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

type cmdResult struct {
	code           int
	stdout, stderr string
}

func executeIn(t *testing.T, dir string, args ...string) cmdResult {
	t.Helper()
	return executeWith(t, CommandDeps{Now: func() time.Time { return commandNow }}, dir, args...)
}

func executeWith(t *testing.T, d CommandDeps, dir string, args ...string) cmdResult {
	t.Helper()
	var stdout, stderr bytes.Buffer
	env := &spec.Env{
		WorkDir:  dir,
		Stdout:   &stdout,
		Stderr:   &stderr,
		Terminal: func(spec.Stream) bool { return false },
	}
	app := cli.New(spec.Identity{Name: "modyard", Owner: "vipengele", Repo: "modyard", EnvPrefix: "MODYARD", DirName: "modyard"})
	app.Add(Command(d))
	code := app.ExecuteArgs(env, append([]string{Name}, args...))
	return cmdResult{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

// commandRepo returns a repository whose modules are tagged v0.1.0 and whose a and c have a
// commit since: a feature and a fix.
func commandRepo(t *testing.T) *gittest.Repo {
	t.Helper()
	r := gittest.NewRepo(t)
	r.Write(".modyard.yaml", commandConfig)
	r.Write("libs/a/go.mod", "module example.com/a\n\ngo 1.22\n")
	r.Write("libs/a/a.go", "package a\n")
	r.Write("libs/b/go.mod", "module example.com/b\n\ngo 1.22\n\nrequire example.com/a v0.1.0\n")
	r.Write("libs/b/go.sum", sumA1)
	r.Write("libs/b/b.go", "package b\n")
	r.Write("services/c/go.mod", "module example.com/c\n\ngo 1.22\n")
	r.Write("services/c/c.go", "package c\n")
	r.Write("notes/a.md", "## v0.3.0\n\nhand written\n")
	r.Commit("chore: start", ".")
	for _, p := range []string{"libs/a/", "libs/b/", "services/c/"} {
		r.Tag(p + "v0.1.0")
	}
	r.Write("libs/a/a.go", "package a\n\nconst X = 1\n")
	r.Commit("feat: add x", "libs/a")
	r.Write("services/c/c.go", "package c\n\nconst Y = 1\n")
	r.Commit("fix: repair y", "services/c")
	return r
}

func report(t *testing.T, stdout string) Report {
	t.Helper()
	var env struct {
		Schema  int    `json:"schema"`
		Command string `json:"command"`
		Data    Report `json:"data"`
	}
	if err := json.Unmarshal([]byte(stdout), &env); err != nil {
		t.Fatalf("stdout %q is not JSON: %v", stdout, err)
	}
	if env.Schema != output.SchemaVersion || env.Command != Name {
		t.Fatalf("envelope = schema %d command %q", env.Schema, env.Command)
	}
	return env.Data
}

func errorCode(t *testing.T, stdout string) string {
	t.Helper()
	var env struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(stdout), &env); err != nil {
		t.Fatalf("stdout %q is not JSON: %v", stdout, err)
	}
	return env.Error.Code
}

func assertClean(t *testing.T, r *gittest.Repo) {
	t.Helper()
	if got := r.Run("status", "--porcelain"); got != "" {
		t.Errorf("working tree changed:\n%s", got)
	}
}

func TestReleaseNoPRWritesTheReleaseAndPrintsThePlan(t *testing.T) {
	r := commandRepo(t)
	got := executeIn(t, r.Path(), "--no-pr", "--yes", "--skip", "services/c", "--json")
	if got.code != 0 {
		t.Fatalf("exit code = %d, stdout %q, stderr %q", got.code, got.stdout, got.stderr)
	}
	rep := report(t, got.stdout)
	if rep.DryRun || rep.Head != r.Run("rev-parse", "HEAD") {
		t.Errorf("report = %+v", rep)
	}
	if len(rep.Releases) != 2 {
		t.Fatalf("releases = %+v", rep.Releases)
	}
	a, b := rep.Releases[0], rep.Releases[1]
	if a.Path != "libs/a" || a.Level != 0 || a.Reason != "changed" || a.Previous != "v0.1.0" || a.Version != "v0.2.0" || a.Module != "example.com/a" {
		t.Errorf("a = %+v", a)
	}
	if b.Path != "libs/b" || b.Level != 1 || b.Reason != "cascade" || b.Version != "v0.1.1" {
		t.Errorf("b = %+v", b)
	}
	if !strings.Contains(a.Notes, "add x") || !strings.Contains(a.Notes, "2026-12-01") {
		t.Errorf("a notes = %q", a.Notes)
	}
	if len(rep.Skipped) != 1 || rep.Skipped[0].Path != "services/c" || rep.Skipped[0].Reason != DefaultSkipReason {
		t.Errorf("skipped = %+v", rep.Skipped)
	}
	if len(rep.Changes) == 0 || rep.Changes[0].Diff != "" {
		t.Errorf("changes = %+v", rep.Changes)
	}

	r.Commit("chore: release", ".")
	for _, rel := range rep.Releases {
		if want := r.Run("rev-parse", "HEAD:"+rel.Path); rel.Tree != want {
			t.Errorf("tree of %s = %q, want %q as committed", rel.Path, rel.Tree, want)
		}
	}
	read := func(name string) string {
		data, err := os.ReadFile(filepath.Join(r.Path(), name))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	if !strings.Contains(read("libs/a/CHANGELOG.md"), "## v0.2.0 - 2026-12-01") {
		t.Errorf("libs/a/CHANGELOG.md = %q", read("libs/a/CHANGELOG.md"))
	}
	if !strings.Contains(read("libs/b/go.mod"), "require example.com/a v0.2.0") {
		t.Errorf("libs/b/go.mod = %q", read("libs/b/go.mod"))
	}
	if !strings.Contains(read("libs/b/go.sum"), "example.com/a v0.2.0 h1:") {
		t.Errorf("libs/b/go.sum = %q", read("libs/b/go.sum"))
	}
	if !strings.Contains(read(".modyard/release.yaml"), "services/c") {
		t.Errorf("release.yaml = %q", read(".modyard/release.yaml"))
	}
}

func TestReleaseHumanOutputListsReleasesAndSkippedModules(t *testing.T) {
	r := commandRepo(t)
	got := executeIn(t, r.Path(), "--no-pr", "--yes", "--skip", "services/c")
	want := "release libs/a: v0.1.0 -> v0.2.0 (changed)\n" +
		"release libs/b: v0.1.0 -> v0.1.1 (cascade)\n" +
		"skipped services/c: " + DefaultSkipReason + "\n"
	if got.code != 0 || got.stdout != want {
		t.Errorf("exit code = %d, stdout %q, stderr %q; want stdout %q", got.code, got.stdout, got.stderr, want)
	}
}

func TestReleaseHumanOutputWhenEveryChangedModuleIsSkipped(t *testing.T) {
	r := commandRepo(t)
	got := executeIn(t, r.Path(), "--no-pr", "--yes", "--skip", "libs/a,services/c")
	if got.code != 0 || strings.Contains(got.stdout, "nothing to release") ||
		!strings.Contains(got.stdout, "no module released: every changed module was skipped\n") ||
		!strings.Contains(got.stdout, "skipped libs/a: "+DefaultSkipReason+"\n") ||
		!strings.Contains(got.stdout, "skipped services/c: "+DefaultSkipReason+"\n") {
		t.Errorf("exit code = %d, stdout %q, stderr %q", got.code, got.stdout, got.stderr)
	}
}

func TestReleaseAcceptsABumpOverrideAndANotesFile(t *testing.T) {
	r := commandRepo(t)
	notes := filepath.Join(t.TempDir(), "b.md")
	if err := os.WriteFile(notes, []byte("## v0.4.0\n\nfrom a file\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := executeIn(t, r.Path(), "--no-pr", "--yes", "--json", "--skip", "services/c",
		"--bump", "libs/a=v1.0.0,libs/b=minor", "--notes", "libs/a=notes/a.md, libs/b="+notes)
	if got.code != 0 {
		t.Fatalf("exit code = %d, stdout %q, stderr %q", got.code, got.stdout, got.stderr)
	}
	rep := report(t, got.stdout)
	if a := rep.Releases[0]; a.Version != "v1.0.0" || a.Notes != "## v0.3.0\n\nhand written\n" {
		t.Errorf("a = %+v", a)
	}
	if b := rep.Releases[1]; b.Version != "v0.2.0" || b.Notes != "## v0.4.0\n\nfrom a file\n" {
		t.Errorf("b = %+v", b)
	}
}

func TestReleaseRejectsAnInvalidBumpWithItsReason(t *testing.T) {
	r := commandRepo(t)
	got := executeIn(t, r.Path(), "--no-pr", "--yes", "--json", "--bump", "libs/a=v0.0.5")
	if got.code == 0 || errorCode(t, got.stdout) != StepPrompt || !strings.Contains(got.stdout, "--bump libs/a=v0.0.5") {
		t.Errorf("exit code = %d, stdout %q", got.code, got.stdout)
	}
	assertClean(t, r)
}

func TestReleaseRejectsAMalformedAnswerFlag(t *testing.T) {
	r := commandRepo(t)
	for _, args := range [][]string{{"--bump", "libs/a"}, {"--bump", "=minor"}, {"--bump", "libs/a="}, {"--notes", "libs/a"}} {
		got := executeIn(t, r.Path(), append([]string{"--no-pr", "--yes", "--json"}, args...)...)
		if got.code == 0 || errorCode(t, got.stdout) != CodeUsage {
			t.Errorf("%v: exit code = %d, stdout %q", args, got.code, got.stdout)
		}
	}
	assertClean(t, r)
}

func TestReleaseWithoutNoPRIsRefused(t *testing.T) {
	r := commandRepo(t)
	got := executeIn(t, r.Path(), "--yes", "--json")
	if got.code == 0 || errorCode(t, got.stdout) != CodeNoPR {
		t.Errorf("exit code = %d, stdout %q", got.code, got.stdout)
	}
	if got := executeIn(t, r.Path(), "--yes"); got.code == 0 || !strings.Contains(got.stderr, "only --no-pr is supported") {
		t.Errorf("human: exit code = %d, stderr %q", got.code, got.stderr)
	}
}

func TestReleaseLeavesTheTreeUnchangedOnAGuardrailViolation(t *testing.T) {
	r := commandRepo(t)
	r.Write("libs/b/go.mod", "module example.com/b\n\ngo 1.22\n\nrequire example.com/a v0.1.0\n\nreplace example.com/a => ../a\n")
	r.Commit("chore: replace a", "libs/b")
	got := executeIn(t, r.Path(), "--no-pr", "--yes", "--json")
	if got.code == 0 || errorCode(t, got.stdout) != CodeGuard || !strings.Contains(got.stdout, "replace-directive") {
		t.Errorf("exit code = %d, stdout %q, stderr %q", got.code, got.stdout, got.stderr)
	}
	assertClean(t, r)
}

func TestReleaseDryRunWritesNothingAndPrintsTheDiffs(t *testing.T) {
	r := commandRepo(t)
	got := executeIn(t, r.Path(), "--no-pr", "--yes", "--dry-run")
	if got.code != 0 {
		t.Fatalf("exit code = %d, stdout %q, stderr %q", got.code, got.stdout, got.stderr)
	}
	for _, want := range []string{
		"would write libs/a/CHANGELOG.md\n",
		"release libs/a: v0.1.0 -> v0.2.0 (changed)\n",
		"--- /dev/null\n+++ b/libs/a/CHANGELOG.md\n@@ -0,0 +1,",
		"--- a/libs/b/go.mod\n+++ b/libs/b/go.mod\n",
		"-require example.com/a v0.1.0\n+require example.com/a v0.2.0\n",
	} {
		if !strings.Contains(got.stdout, want) {
			t.Errorf("stdout lacks %q:\n%s", want, got.stdout)
		}
	}
	assertClean(t, r)
	if _, err := os.Stat(filepath.Join(r.Path(), "libs/a/CHANGELOG.md")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("CHANGELOG.md exists after a dry run: %v", err)
	}
}

func TestReleaseDryRunJSONKeepsTheEnvelopeAlone(t *testing.T) {
	r := commandRepo(t)
	got := executeIn(t, r.Path(), "--no-pr", "--yes", "--dry-run", "--json")
	if got.code != 0 || !strings.Contains(got.stderr, "would write libs/a/CHANGELOG.md") {
		t.Fatalf("exit code = %d, stdout %q, stderr %q", got.code, got.stdout, got.stderr)
	}
	rep := report(t, got.stdout)
	if !rep.DryRun || len(rep.Changes) == 0 || !strings.Contains(rep.Changes[0].Diff, "+++ b/libs/a/CHANGELOG.md") {
		t.Errorf("report = %+v", rep)
	}
	assertClean(t, r)
}

func TestReleaseRefusesADirtyTree(t *testing.T) {
	r := commandRepo(t)
	r.Write("stray.txt", "x\n")
	got := executeIn(t, r.Path(), "--no-pr", "--yes", "--json")
	if got.code == 0 || errorCode(t, got.stdout) != StepDirty {
		t.Errorf("exit code = %d, stdout %q", got.code, got.stdout)
	}
}

func TestReleaseWithNothingToReleaseSucceeds(t *testing.T) {
	r := commandRepo(t)
	for _, p := range []string{"libs/a/", "libs/b/", "services/c/"} {
		r.Tag(p + "v0.2.0")
	}
	got := executeIn(t, r.Path(), "--no-pr", "--yes")
	if got.code != 0 || got.stdout != "nothing to release\n" {
		t.Errorf("exit code = %d, stdout %q, stderr %q", got.code, got.stdout, got.stderr)
	}
	got = executeIn(t, r.Path(), "--no-pr", "--yes", "--json")
	rep := report(t, got.stdout)
	if got.code != 0 || len(rep.Releases) != 0 || len(rep.Changes) != 0 || len(rep.Skipped) != 0 {
		t.Errorf("exit code = %d, report %+v", got.code, rep)
	}
	assertClean(t, r)
}

func TestReleaseRunsInTheProcessWorkingDirectoryByDefault(t *testing.T) {
	r := commandRepo(t)
	t.Chdir(r.Path())
	got := executeIn(t, "", "--no-pr", "--yes", "--dry-run")
	if got.code != 0 || !strings.Contains(got.stdout, "release libs/a") {
		t.Errorf("exit code = %d, stdout %q, stderr %q", got.code, got.stdout, got.stderr)
	}
}

func TestReleaseOfAnUntaggedModuleHasNoPreviousVersionAndIsDatedByTheClock(t *testing.T) {
	r := gittest.NewRepo(t)
	r.Write(".modyard.yaml", "version: 1\nmodules:\n  - path: a\n    tag_prefix: a/\n")
	r.Write("a/go.mod", "module example.com/a\n\ngo 1.22\n")
	r.Commit("feat: start", ".")
	got := executeWith(t, CommandDeps{}, r.Path(), "--no-pr", "--yes")
	if got.code != 0 || got.stdout != "release a: none -> v0.1.0 (changed)\n" {
		t.Errorf("exit code = %d, stdout %q, stderr %q", got.code, got.stdout, got.stderr)
	}
	data, err := os.ReadFile(filepath.Join(r.Path(), "a/CHANGELOG.md"))
	if err != nil || !strings.Contains(string(data), "## v0.1.0 - "+time.Now().UTC().Format(time.DateOnly)) {
		t.Errorf("CHANGELOG.md = %q, %v", data, err)
	}
}

func TestClassifyKeepsTheCodeOfAnError(t *testing.T) {
	plain := errors.New("plain")
	if got := classify(plain); got != plain {
		t.Errorf("classify(plain) = %v", got)
	}
	var oe *output.Error
	if got := classify(&Error{Step: StepGit, Err: plain}); !errors.As(got, &oe) || oe.Code != StepGit {
		t.Errorf("classify(git) = %v", got)
	}
}

func TestTreesOfReadsThePlanFileAmongTheChanges(t *testing.T) {
	plan := "version: 1\nreleases:\n  - path: libs/a\n    module: example.com/a\n    version: v0.2.0\n    level: 0\n    tree: abc\n    reason: changed\n"
	got := treesOf([]Change{{File: "other"}, {File: ".modyard/release.yaml", After: []byte(plan)}})
	if got["libs/a"] != "abc" || len(got) != 1 {
		t.Errorf("trees = %v", got)
	}
	if got := treesOf(nil); len(got) != 0 {
		t.Errorf("trees without a plan file = %v", got)
	}
}

func TestUnifiedDiff(t *testing.T) {
	tests := []struct {
		name          string
		before, after string
		missing       bool
		want          string
	}{
		{name: "equal", before: "a\nb\n", after: "a\nb\n", want: ""},
		{name: "both empty", before: "", after: "", want: ""},
		{name: "new file", missing: true, after: "a\nb\n",
			want: "--- /dev/null\n+++ b/f\n@@ -0,0 +1,2 @@\n+a\n+b\n"},
		{name: "emptied file", before: "a\n", after: "",
			want: "--- a/f\n+++ b/f\n@@ -1,1 +0,0 @@\n-a\n"},
		{name: "change keeps three lines of context",
			before: "1\n2\n3\n4\n5\n6\n7\n8\n9\n", after: "1\n2\n3\n4\nfive\n6\n7\n8\n9\n",
			want: "--- a/f\n+++ b/f\n@@ -2,7 +2,7 @@\n 2\n 3\n 4\n-5\n+five\n 6\n 7\n 8\n"},
		{name: "near changes share a hunk",
			before: "1\n2\n3\n4\n5\n6\n", after: "one\n2\n3\n4\n5\nsix\n",
			want: "--- a/f\n+++ b/f\n@@ -1,6 +1,6 @@\n-1\n+one\n 2\n 3\n 4\n 5\n-6\n+six\n"},
		{name: "changes whose contexts meet share a hunk",
			before: "1\n2\n3\n4\n5\n6\n7\n8\n9\n", after: "one\n2\n3\n4\n5\n6\n7\neight\n9\n",
			want: "--- a/f\n+++ b/f\n@@ -1,9 +1,9 @@\n-1\n+one\n 2\n 3\n 4\n 5\n 6\n 7\n-8\n+eight\n 9\n"},
		{name: "changes one line past meeting contexts make two hunks",
			before: "1\n2\n3\n4\n5\n6\n7\n8\n9\n10\n", after: "one\n2\n3\n4\n5\n6\n7\n8\nnine\n10\n",
			want: "--- a/f\n+++ b/f\n@@ -1,4 +1,4 @@\n-1\n+one\n 2\n 3\n 4\n" +
				"@@ -6,5 +6,5 @@\n 6\n 7\n 8\n-9\n+nine\n 10\n"},
		{name: "distant changes make two hunks",
			before: "1\n2\n3\n4\n5\n6\n7\n8\n9\n10\n11\n12\n", after: "one\n2\n3\n4\n5\n6\n7\n8\n9\n10\n11\ntwelve\n",
			want: "--- a/f\n+++ b/f\n@@ -1,4 +1,4 @@\n-1\n+one\n 2\n 3\n 4\n" +
				"@@ -9,4 +9,4 @@\n 9\n 10\n 11\n-12\n+twelve\n"},
		{name: "insertion", before: "a\nc\n", after: "a\nb\nc\n",
			want: "--- a/f\n+++ b/f\n@@ -1,2 +1,3 @@\n a\n+b\n c\n"},
	}
	for _, tt := range tests {
		var before []byte
		if !tt.missing {
			before = []byte(tt.before)
		}
		if got := unifiedDiff("f", before, []byte(tt.after)); got != tt.want {
			t.Errorf("%s: unifiedDiff =\n%s\nwant\n%s", tt.name, got, tt.want)
		}
	}
}

func TestUnifiedDiffOfALargeFileWithOneChangedLine(t *testing.T) {
	const n = 50000
	before := make([]string, n)
	for i := range before {
		before[i] = strconv.Itoa(i)
	}
	after := slices.Clone(before)
	after[n/2] = "changed"
	join := func(l []string) []byte { return []byte(strings.Join(l, "\n") + "\n") }

	got := unifiedDiff("f", join(before), join(after))
	want := "--- a/f\n+++ b/f\n@@ -24998,7 +24998,7 @@\n 24997\n 24998\n 24999\n-25000\n+changed\n 25001\n 25002\n 25003\n"
	if got != want {
		t.Errorf("unifiedDiff =\n%s\nwant\n%s", got, want)
	}
}

// fullTableDiffOps is the edit script along the longest common subsequence table of the
// whole of a and b, which diffOps must reproduce line for line.
func fullTableDiffOps(a, b []string) []diffOp {
	lcs := make([][]int, len(a)+1)
	for i := range lcs {
		lcs[i] = make([]int, len(b)+1)
	}
	for i := len(a) - 1; i >= 0; i-- {
		for j := len(b) - 1; j >= 0; j-- {
			if a[i] == b[j] {
				lcs[i][j] = lcs[i+1][j+1] + 1
			} else {
				lcs[i][j] = max(lcs[i+1][j], lcs[i][j+1])
			}
		}
	}
	var ops []diffOp
	i, j := 0, 0
	for i < len(a) || j < len(b) {
		switch {
		case i < len(a) && j < len(b) && a[i] == b[j]:
			ops = append(ops, diffOp{' ', a[i]})
			i++
			j++
		case j == len(b) || (i < len(a) && lcs[i+1][j] >= lcs[i][j+1]):
			ops = append(ops, diffOp{'-', a[i]})
			i++
		default:
			ops = append(ops, diffOp{'+', b[j]})
			j++
		}
	}
	return ops
}

func TestDiffOpsMatchesTheFullTableEditScript(t *testing.T) {
	rng := rand.New(rand.NewPCG(1, 2))
	gen := func() []string {
		l := make([]string, rng.IntN(8))
		for i := range l {
			l[i] = string(rune('x' + rng.IntN(3)))
		}
		return l
	}
	for range 20000 {
		a, b := gen(), gen()
		if got, want := diffOps(a, b), fullTableDiffOps(a, b); !slices.Equal(got, want) {
			t.Fatalf("diffOps(%q, %q) = %v, want %v", a, b, got, want)
		}
	}
}
