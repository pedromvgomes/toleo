package release

import (
	"bytes"
	"encoding/json"
	"errors"
	"github.com/pedromvgomes/toleo/internal/forge"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	cli "go.vipengele.org/cli/core"
	"go.vipengele.org/cli/spec"

	"github.com/pedromvgomes/toleo/internal/forge/forgetest"
	"github.com/pedromvgomes/toleo/internal/git"
	"github.com/pedromvgomes/toleo/internal/git/gittest"
	"github.com/pedromvgomes/toleo/internal/github"
	"github.com/pedromvgomes/toleo/internal/language/languagetest"
	"github.com/pedromvgomes/toleo/internal/output"
)

// The command repository: b requires a and cascades from it, c is unrelated to both. Every
// module is tagged v0.1.0.
const commandConfig = `version: 1
modules:
  - path: libs/a
    language: go
    tag_prefix: libs/a/
  - path: libs/b
    language: go
    tag_prefix: libs/b/
    bump_on: [libs/a]
  - path: services/c
    language: go
    tag_prefix: services/c/
`

var commandNow = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

type cmdResult struct {
	code           int
	stdout, stderr string
}

func executeIn(t *testing.T, dir string, args ...string) cmdResult {
	t.Helper()
	return executeWith(t, CommandDeps{Now: func() time.Time { return commandNow }, Go: languagetest.SumTidyRunner}, dir, args...)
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
	app := cli.New(spec.Identity{Name: "toleo", Owner: "toleo", Repo: "toleo", EnvPrefix: "TOLEO", DirName: "toleo"})
	app.Add(Command(d))
	code := app.ExecuteArgs(env, append([]string{Name}, args...))
	return cmdResult{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

// commandRepo returns a repository whose modules are tagged v0.1.0 and whose a and c have a
// commit since: a feature and a fix.
func commandRepo(t *testing.T) *gittest.Repo {
	t.Helper()
	r := gittest.NewRepo(t)
	r.Write(".toleo.yaml", commandConfig)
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
	if !strings.Contains(read(".toleo/release.yaml"), "services/c") {
		t.Errorf("release.yaml = %q", read(".toleo/release.yaml"))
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
		!strings.Contains(got.stdout, "no module released: every module that would release was skipped\n") ||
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
	r.Write(".toleo.yaml", "version: 1\nmodules:\n  - path: a\n    language: go\n    tag_prefix: a/\n")
	r.Write("a/go.mod", "module example.com/a\n\ngo 1.22\n")
	r.Commit("feat: start", ".")
	got := executeWith(t, CommandDeps{Go: languagetest.SumTidyRunner}, r.Path(), "--no-pr", "--yes")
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
	if got := classify(&output.Error{Code: CodeUsage, Message: "usage"}); !errors.As(got, &oe) || oe.Code != CodeUsage {
		t.Errorf("classify(usage) = %v", got)
	}
}

func TestTreesOfReadsThePlanFileAmongTheChanges(t *testing.T) {
	plan := "version: 1\nreleases:\n  - path: libs/a\n    module: example.com/a\n    version: v0.2.0\n    level: 0\n    tree: abc\n    reason: changed\n"
	got := treesOf([]Change{{File: "other"}, {File: ".toleo/release.yaml", After: []byte(plan)}})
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

func TestUnifiedDiffOfALargeFileChangedNearBothEnds(t *testing.T) {
	const n = 50000
	before := make([]string, n)
	for i := range before {
		before[i] = strconv.Itoa(i)
	}
	after := slices.Clone(before)
	after[10], after[n-10] = "first", "last"
	join := func(l []string) []byte { return []byte(strings.Join(l, "\n") + "\n") }

	got := unifiedDiff("f", join(before), join(after))
	want := "--- a/f\n+++ b/f\n@@ -8,7 +8,7 @@\n 7\n 8\n 9\n-10\n+first\n 11\n 12\n 13\n" +
		"@@ -49988,7 +49988,7 @@\n 49987\n 49988\n 49989\n-49990\n+last\n 49991\n 49992\n 49993\n"
	if got != want {
		t.Errorf("unifiedDiff =\n%s\nwant\n%s", got, want)
	}
}

func TestDiffOpsOfARemovedBlockCostsNoMoreThanItsLines(t *testing.T) {
	const n = 12000
	a := make([]string, n)
	for i := range a {
		a[i] = strconv.Itoa(i)
	}
	b := slices.Concat(a[:n/3], a[2*n/3:])
	for name, files := range map[string][2][]string{"removed": {a, b}, "added": {b, a}} {
		var before, after runtime.MemStats
		runtime.ReadMemStats(&before)
		diffOps(files[0], files[1])
		runtime.ReadMemStats(&after)
		// A search that starts at the first line allocates 32 MB for its rounds.
		if got := after.TotalAlloc - before.TotalAlloc; got > 8<<20 {
			t.Errorf("%s: diffOps allocated %d bytes, want at most 8 MB", name, got)
		}
	}
}

// The rounds hold at most one entry for each cell of the subsequence table, however the
// sizes of the files compare and however little they share.
func TestDiffRoundsHoldNoMoreThanTheTable(t *testing.T) {
	file := func(prefix string, n int) []string {
		l := make([]string, n)
		for i := range l {
			l[i] = prefix + strconv.Itoa(i)
		}
		return l
	}
	for _, size := range [][2]int{{300, 300}, {300, 1}, {1, 300}, {300, 0}, {0, 300}, {200, 100}} {
		a, b := file("a", size[0]), file("b", size[1])
		held := 0
		for _, r := range diffRounds(a, b) {
			held += cap(r.far)
		}
		if cells := (len(a) + 1) * (len(b) + 1); held > cells {
			t.Errorf("diffRounds of %d and %d lines holds %d entries, want at most the table's %d", len(a), len(b), held, cells)
		}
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

// prRepo returns the command repository with a bare origin that holds main and names it
// the default branch, and the GitHub fake the command reaches.
func prRepo(t *testing.T) (*gittest.Repo, string, *forgetest.Fake) {
	t.Helper()
	r := commandRepo(t)
	remote := r.AddBareRemote("origin")
	r.Run("push", "-q", "origin", "main")
	r.Run("remote", "set-head", "origin", "main")
	return r, remote, forgetest.NewFake()
}

func prDeps(r *gittest.Repo, gh *forgetest.Fake) CommandDeps {
	return CommandDeps{
		Run: r.Runner(),
		Now: func() time.Time { return commandNow },
		Go:  languagetest.SumTidyRunner,
		Forge: func(string, git.Runner, func(string) string) (forge.Forge, error) {
			return gh, nil
		},
	}
}

func remoteRun(t *testing.T, remote string, args ...string) string {
	t.Helper()
	out, err := gittest.NewRepo(t).Runner()(remote, args...)
	if err != nil {
		t.Fatalf("git %v in the remote: %v", args, err)
	}
	return strings.TrimSpace(string(out))
}

func TestReleasePushesTheBranchAndOpensOnePullRequest(t *testing.T) {
	r, remote, gh := prRepo(t)
	got := executeWith(t, prDeps(r, gh), r.Path(), "--yes", "--json")
	if got.code != 0 {
		t.Fatalf("exit code = %d, stdout %q, stderr %q", got.code, got.stdout, got.stderr)
	}
	subject := "chore(release): libs/a@v0.2.0, services/c@v0.1.1, libs/b@v0.1.1"
	if s := remoteRun(t, remote, "log", "-1", "--format=%s", "toleo/release"); s != subject {
		t.Errorf("subject on origin = %q, want %q", s, subject)
	}
	if parent := remoteRun(t, remote, "rev-parse", "toleo/release^"); parent != r.Run("rev-parse", "main") {
		t.Errorf("release commit's parent = %s, want main", parent)
	}
	if b := r.Run("branch", "--show-current"); b != "main" {
		t.Errorf("branch after release = %q", b)
	}
	assertClean(t, r)

	prs := gh.PRs()
	if len(prs) != 1 || prs[0].Head != "toleo/release" || prs[0].Base != "main" || prs[0].Title != subject {
		t.Fatalf("PRs = %+v", prs)
	}
	for _, row := range []string{
		"| libs/a | v0.1.0 | v0.2.0 | 0 | changed |\n",
		"| libs/b | v0.1.0 | v0.1.1 | 1 | cascade |\n",
		"| services/c | v0.1.0 | v0.1.1 | 0 | changed |\n",
	} {
		if !strings.Contains(prs[0].Body, row) {
			t.Errorf("body lacks %q:\n%s", row, prs[0].Body)
		}
	}

	rep := report(t, got.stdout)
	want := &ReportPR{Action: "create", Number: 1, URL: prs[0].URL, Title: subject, Body: prs[0].Body}
	if !reflect.DeepEqual(rep.PullRequest, want) || rep.Base != "main" || rep.Branch != "toleo/release" || rep.Commit != subject {
		t.Errorf("report = %+v, pull request %+v", rep, rep.PullRequest)
	}
	if len(rep.Releases) != 3 || rep.Releases[0].Version != "v0.2.0" || len(rep.Changes) == 0 {
		t.Errorf("plan = %+v", rep)
	}
}

func TestReleaseAgainUpdatesTheSamePullRequestAndBranch(t *testing.T) {
	r, remote, gh := prRepo(t)
	if got := executeWith(t, prDeps(r, gh), r.Path(), "--yes", "--skip", "services/c"); got.code != 0 ||
		!strings.Contains(got.stdout, "opened pull request #1: https://") {
		t.Fatalf("first run: exit code = %d, stdout %q, stderr %q", got.code, got.stdout, got.stderr)
	}
	first := remoteRun(t, remote, "rev-parse", "toleo/release")

	r.Write("libs/b/b.go", "package b\n\nconst Z = 1\n")
	r.Commit("feat: add z", "libs/b")
	r.Run("push", "-q", "origin", "main")
	got := executeWith(t, prDeps(r, gh), r.Path(), "--yes", "--skip", "services/c")
	if got.code != 0 || !strings.Contains(got.stdout, "updated pull request #1: https://") {
		t.Fatalf("second run: exit code = %d, stdout %q, stderr %q", got.code, got.stdout, got.stderr)
	}
	if n := len(gh.CallsTo("CreatePR")); n != 1 || len(gh.CallsTo("UpdatePR")) != 1 || len(gh.PRs()) != 1 {
		t.Fatalf("creates %d, calls %v", n, gh.Calls())
	}
	second := remoteRun(t, remote, "rev-parse", "toleo/release")
	if second == first || remoteRun(t, remote, "rev-parse", "toleo/release^") != r.Run("rev-parse", "main") {
		t.Errorf("toleo/release = %s after %s; want a commit on the new main", second, first)
	}
	if body := gh.PRs()[0].Body; !strings.Contains(body, "| libs/b | v0.1.0 | v0.2.0 | 1 | changed |\n") {
		t.Errorf("updated body:\n%s", body)
	}
}

func TestReleaseRefusesABaseBehindOriginWithAMessageToPull(t *testing.T) {
	r, remote, gh := prRepo(t)
	r.Commit("chore: elsewhere")
	r.Run("push", "-q", "origin", "main")
	r.Run("reset", "-q", "--hard", "HEAD~1")
	got := executeWith(t, prDeps(r, gh), r.Path(), "--yes", "--json")
	if got.code == 0 || errorCode(t, got.stdout) != StepBase || !strings.Contains(got.stdout, "main is behind origin/main: pull before releasing") {
		t.Errorf("exit code = %d, stdout %q", got.code, got.stdout)
	}
	if refs := remoteRun(t, remote, "branch", "--list", "toleo/release"); refs != "" || len(gh.Calls()) != 0 {
		t.Errorf("remote branches %q, calls %v", refs, gh.Calls())
	}
	if got := executeWith(t, prDeps(r, gh), r.Path(), "--yes"); got.code == 0 || !strings.Contains(got.stderr, "pull before releasing") {
		t.Errorf("human: exit code = %d, stderr %q", got.code, got.stderr)
	}
}

func TestReleaseDryRunPushesNothingAndWritesNothingToGitHub(t *testing.T) {
	r, remote, gh := prRepo(t)
	got := executeWith(t, prDeps(r, gh), r.Path(), "--yes", "--dry-run")
	if got.code != 0 {
		t.Fatalf("exit code = %d, stdout %q, stderr %q", got.code, got.stdout, got.stderr)
	}
	for _, want := range []string{
		"would reset branch toleo/release to main\n",
		"would write libs/a/CHANGELOG.md\n",
		"would force-push toleo/release to origin\n",
		"would open a pull request from toleo/release into main\n",
		"commit on toleo/release:\n\nchore(release): libs/a@v0.2.0, services/c@v0.1.1, libs/b@v0.1.1\n\n",
		"pull request into main: chore(release): libs/a@v0.2.0, services/c@v0.1.1, libs/b@v0.1.1\n\n| Module | Current |",
		"Merging this pull request releases the versions above.",
	} {
		if !strings.Contains(got.stdout, want) {
			t.Errorf("stdout lacks %q:\n%s", want, got.stdout)
		}
	}
	for _, c := range gh.Calls() {
		if c.Method != "FindOpenPR" {
			t.Errorf("dry run called %s", c.Method)
		}
	}
	if refs := remoteRun(t, remote, "branch", "--list", "toleo/release"); refs != "" {
		t.Errorf("dry run pushed %q", refs)
	}
	if refs := r.Run("branch", "--list", "toleo/release"); refs != "" {
		t.Errorf("dry run created %q", refs)
	}
	assertClean(t, r)

	got = executeWith(t, prDeps(r, gh), r.Path(), "--yes", "--dry-run", "--json")
	rep := report(t, got.stdout)
	if got.code != 0 || !rep.DryRun || rep.PullRequest == nil || rep.PullRequest.Action != "create" || rep.PullRequest.URL != "" {
		t.Errorf("exit code = %d, report %+v", got.code, rep)
	}
}

func TestReleaseOnAGivenBase(t *testing.T) {
	r, _, gh := prRepo(t)
	r.Run("switch", "-q", "-c", "next")
	r.Run("push", "-q", "origin", "next")
	got := executeWith(t, prDeps(r, gh), r.Path(), "--yes", "--base", "next")
	if got.code != 0 || len(gh.PRs()) != 1 || gh.PRs()[0].Base != "next" {
		t.Fatalf("exit code = %d, stdout %q, stderr %q, PRs %+v", got.code, got.stdout, got.stderr, gh.PRs())
	}
	if b := r.Run("branch", "--show-current"); b != "next" {
		t.Errorf("branch after release = %q", b)
	}
}

func TestReleaseWithNothingToReleaseOpensNoPullRequest(t *testing.T) {
	r, _, gh := prRepo(t)
	for _, p := range []string{"libs/a/", "libs/b/", "services/c/"} {
		r.Tag(p + "v0.2.0")
	}
	got := executeWith(t, prDeps(r, gh), r.Path(), "--yes")
	if got.code != 0 || got.stdout != "nothing to release\n" || len(gh.Calls()) != 0 {
		t.Errorf("exit code = %d, stdout %q, stderr %q, calls %v", got.code, got.stdout, got.stderr, gh.Calls())
	}
}

func TestReleaseReportsAGitHubClientThatCannotBeMadeBeforePushingAnything(t *testing.T) {
	r, remote, _ := prRepo(t)
	d := prDeps(r, nil)
	d.Forge = func(string, git.Runner, func(string) string) (forge.Forge, error) {
		return nil, github.ErrNoToken
	}
	got := executeWith(t, d, r.Path(), "--yes", "--json")
	if got.code == 0 || errorCode(t, got.stdout) != StepGitHub {
		t.Errorf("exit code = %d, stdout %q", got.code, got.stdout)
	}
	if refs := remoteRun(t, remote, "branch", "--list", "toleo/release"); refs != "" {
		t.Errorf("pushed %q without a GitHub client", refs)
	}
	if refs := r.Run("branch", "--list", "toleo/release"); refs != "" {
		t.Errorf("created %q without a GitHub client", refs)
	}
	assertClean(t, r)
}

func TestReleaseWithoutATokenReportsADirtyTreeFirst(t *testing.T) {
	r, _, _ := prRepo(t)
	r.Write("stray.txt", "x\n")
	d := prDeps(r, nil)
	d.Forge = func(string, git.Runner, func(string) string) (forge.Forge, error) {
		return nil, github.ErrNoToken
	}
	got := executeWith(t, d, r.Path(), "--yes", "--json")
	if got.code == 0 || errorCode(t, got.stdout) != StepDirty {
		t.Errorf("exit code = %d, stdout %q", got.code, got.stdout)
	}
}

func TestReleaseReachesGitHubWithTheEnvironmentOfTheInvocation(t *testing.T) {
	r, _, gh := prRepo(t)
	d := prDeps(r, gh)
	var token string
	d.Forge = func(_ string, _ git.Runner, getenv func(string) string) (forge.Forge, error) {
		token = getenv("GH_TOKEN")
		return gh, nil
	}
	var stdout bytes.Buffer
	env := &spec.Env{
		WorkDir:   r.Path(),
		Stdout:    &stdout,
		LookupEnv: func(k string) (string, bool) { return map[string]string{"GH_TOKEN": "t0k"}[k], k == "GH_TOKEN" },
		Terminal:  func(spec.Stream) bool { return false },
	}
	app := cli.New(spec.Identity{Name: "toleo", Owner: "toleo", Repo: "toleo", EnvPrefix: "TOLEO", DirName: "toleo"})
	app.Add(Command(d))
	if code := app.ExecuteArgs(env, []string{Name, "--yes", "--dry-run"}); code != 0 || token != "t0k" {
		t.Errorf("exit code = %d, token %q, stdout %q", code, token, stdout.String())
	}
}

func TestNewGitHubNamesTheRepositoryAndTheToken(t *testing.T) {
	r := gittest.NewRepo(t)
	vars := map[string]string{"GITHUB_REPOSITORY": "o/n", "GH_TOKEN": "t"}
	c, err := NewGitHub(r.Path(), r.Runner(), func(k string) string { return vars[k] })
	if _, ok := c.(*github.REST); err != nil || !ok {
		t.Errorf("NewGitHub = %T, %v", c, err)
	}

	r.Run("remote", "add", "origin", "https://github.com/o/n.git")
	vars = map[string]string{"GITHUB_TOKEN": "t"}
	if c, err := NewGitHub(r.Path(), r.Runner(), func(k string) string { return vars[k] }); err != nil || c == nil {
		t.Errorf("NewGitHub from the origin URL = %v, %v", c, err)
	}

	bare := gittest.NewRepo(t)
	if _, err := NewGitHub(bare.Path(), bare.Runner(), func(string) string { return "" }); err == nil ||
		!strings.Contains(err.Error(), "origin remote") {
		t.Errorf("NewGitHub without an origin = %v", err)
	}

	t.Setenv("PATH", "")
	vars = map[string]string{"GITHUB_REPOSITORY": "o/n"}
	if _, err := NewGitHub(r.Path(), r.Runner(), func(k string) string { return vars[k] }); !errors.Is(err, github.ErrNoToken) {
		t.Errorf("NewGitHub without a token = %v", err)
	}
}

func TestReleaseReachesGitHubThroughTheRESTClientByDefault(t *testing.T) {
	r, _, _ := prRepo(t)
	r.Write("stray.txt", "x\n")
	var stdout bytes.Buffer
	vars := map[string]string{"GITHUB_REPOSITORY": "o/n", "GH_TOKEN": "t"}
	env := &spec.Env{
		WorkDir:   r.Path(),
		Stdout:    &stdout,
		LookupEnv: func(k string) (string, bool) { v, ok := vars[k]; return v, ok },
		Terminal:  func(spec.Stream) bool { return false },
	}
	app := cli.New(spec.Identity{Name: "toleo", Owner: "toleo", Repo: "toleo", EnvPrefix: "TOLEO", DirName: "toleo"})
	app.Add(Command(CommandDeps{Run: r.Runner()}))
	if code := app.ExecuteArgs(env, []string{Name, "--yes", "--json"}); code == 0 || errorCode(t, stdout.String()) != StepDirty {
		t.Errorf("exit code = %d, stdout %q", code, stdout.String())
	}
}

func TestReportOfNamesThePathAMigratedModuleLeft(t *testing.T) {
	res := Result{Releases: []Release{
		{Dir: "libs/a", Module: "example.com/a/v2", MigratedFrom: "example.com/a", Version: "v2.0.0"},
		{Dir: "libs/b", Module: "example.com/b", Version: "v1.0.1"},
	}}
	rep := reportOf(res, nil, false)
	if got := rep.Releases[0]; got.Module != "example.com/a/v2" || got.MigratedFrom != "example.com/a" {
		t.Errorf("migrated release = %+v", got)
	}
	if got := rep.Releases[1]; got.MigratedFrom != "" {
		t.Errorf("ordinary release = %+v", got)
	}
	data, err := json.Marshal(rep.Releases[1])
	if err != nil || strings.Contains(string(data), "migrated_from") {
		t.Errorf("ordinary release JSON = %s, %v", data, err)
	}
}

func TestReleaseForceReleasesAnUnchangedModuleAsAnOverride(t *testing.T) {
	r := commandRepo(t)
	got := executeIn(t, r.Path(), "--no-pr", "--yes", "--json", "--skip", "libs/a,services/c", "--force", "libs/b")
	if got.code != 0 {
		t.Fatalf("exit code = %d, stdout %q, stderr %q", got.code, got.stdout, got.stderr)
	}
	rep := report(t, got.stdout)
	if len(rep.Releases) != 1 || rep.Releases[0].Path != "libs/b" || rep.Releases[0].Version != "v0.1.1" || rep.Releases[0].Reason != "override" {
		t.Errorf("releases = %+v", rep.Releases)
	}
	if rep.UnreleasedDependents == nil || len(rep.UnreleasedDependents) != 0 {
		t.Errorf("unreleased dependents = %+v, want an empty list", rep.UnreleasedDependents)
	}
}

func TestReleaseForceReportsTheDependentsThatDoNotReleaseWithIt(t *testing.T) {
	r := commandRepo(t)
	args := []string{"--no-pr", "--yes", "--skip", "libs/b,services/c", "--force", "libs/a"}
	got := executeIn(t, r.Path(), append([]string{"--json"}, args...)...)
	if got.code != 0 {
		t.Fatalf("exit code = %d, stdout %q, stderr %q", got.code, got.stdout, got.stderr)
	}
	want := []ReportDependent{{Path: "libs/b", Requires: "libs/a", Version: "v0.1.0"}}
	if rep := report(t, got.stdout); !reflect.DeepEqual(rep.UnreleasedDependents, want) {
		t.Errorf("unreleased dependents = %+v, want %+v", rep.UnreleasedDependents, want)
	}

	r = commandRepo(t)
	human := executeIn(t, r.Path(), args...)
	if want := "not released: libs/b still requires libs/a v0.1.0\n"; !strings.Contains(human.stdout, want) {
		t.Errorf("stdout %q lacks %q", human.stdout, want)
	}
}

func TestReleaseForceRejectsAModuleThatIsAlsoSkipped(t *testing.T) {
	r := commandRepo(t)
	got := executeIn(t, r.Path(), "--no-pr", "--yes", "--json", "--skip", "libs/b", "--force", "libs/b")
	if got.code == 0 || errorCode(t, got.stdout) != CodeUsage || !strings.Contains(got.stdout, "libs/b") {
		t.Errorf("exit code = %d, stdout %q", got.code, got.stdout)
	}
	assertClean(t, r)
}

func TestReleaseForceRejectsAnUnknownModule(t *testing.T) {
	r := commandRepo(t)
	got := executeIn(t, r.Path(), "--no-pr", "--yes", "--json", "--force", "libs/nope")
	if got.code == 0 || errorCode(t, got.stdout) != StepForce {
		t.Errorf("exit code = %d, stdout %q", got.code, got.stdout)
	}
	assertClean(t, r)
}

func TestReleaseForceOpensThePullRequestWithTheForcedModuleMarked(t *testing.T) {
	r, _, gh := prRepo(t)
	got := executeWith(t, prDeps(r, gh), r.Path(), "--yes", "--json", "--skip", "libs/b,services/c", "--force", "libs/a")
	if got.code != 0 {
		t.Fatalf("exit code = %d, stdout %q, stderr %q", got.code, got.stdout, got.stderr)
	}
	prs := gh.PRs()
	if len(prs) != 1 || !strings.Contains(prs[0].Body, "- libs/b requires libs/a v0.1.0\n") {
		t.Errorf("PRs = %+v", prs)
	}
}

func TestReleaseForceRejectsAListThatNamesNoModule(t *testing.T) {
	r := commandRepo(t)
	got := executeIn(t, r.Path(), "--no-pr", "--yes", "--json", "--force", ",")
	if got.code == 0 || errorCode(t, got.stdout) != CodeUsage {
		t.Errorf("exit code = %d, stdout %q", got.code, got.stdout)
	}
	assertClean(t, r)
}
