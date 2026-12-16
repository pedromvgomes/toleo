package git

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// TestMain isolates every git the tests run from the machine's configuration and from
// any repository the test binary happens to be started inside.
func TestMain(m *testing.M) {
	for _, k := range []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_OBJECT_DIRECTORY",
		"GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_CEILING_DIRECTORIES"} {
		if err := os.Unsetenv(k); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
	for k, v := range map[string]string{
		"GIT_CONFIG_GLOBAL":   os.DevNull,
		"GIT_CONFIG_SYSTEM":   os.DevNull,
		"GIT_CONFIG_NOSYSTEM": "1",
		"GIT_AUTHOR_NAME":     "Test",
		"GIT_AUTHOR_EMAIL":    "test@example.com",
		"GIT_COMMITTER_NAME":  "Test",
		"GIT_COMMITTER_EMAIL": "test@example.com",
	} {
		if err := os.Setenv(k, v); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
	}
	os.Exit(m.Run())
}

func mustGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := RunGit(dir, args...)
	if err != nil {
		t.Fatalf("git %v: %v", args, err)
	}
	return strings.TrimSpace(string(out))
}

func newRepo(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	mustGit(t, dir, "init", "-q", "-b", "main")
	return dir
}

func writeFile(t *testing.T, dir, path, content string) {
	t.Helper()
	full := filepath.Join(dir, path)
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// commitFiles writes files, commits everything with message and returns the new SHA.
func commitFiles(t *testing.T, dir, message string, files map[string]string) string {
	t.Helper()
	for p, c := range files {
		writeFile(t, dir, p, c)
	}
	mustGit(t, dir, "add", "-A")
	mustGit(t, dir, "commit", "-q", "--allow-empty", "--cleanup=verbatim", "-m", message)
	return mustGit(t, dir, "rev-parse", "HEAD")
}

// fakeRunner answers each git invocation with respond and records the arguments.
type fakeRunner struct {
	calls   [][]string
	respond func(args []string) ([]byte, error)
}

func (f *fakeRunner) run(_ string, args ...string) ([]byte, error) {
	f.calls = append(f.calls, args)
	return f.respond(args)
}

func failing(args []string) ([]byte, error) { return nil, errors.New("exit status 128: boom") }

func answering(out string) func([]string) ([]byte, error) {
	return func([]string) ([]byte, error) { return []byte(out), nil }
}

func TestLogKeepsMessagesAndPathsWithAnyCharacter(t *testing.T) {
	dir := newRepo(t)
	base := commitFiles(t, dir, "chore: base", map[string]string{"README": "r"})
	subject := "feat(ü): tab\there ✓"
	body := "line one\n\twith tab\n\x01" + base + "\nünïcödé"
	first := commitFiles(t, dir, subject+"\n\n"+body, map[string]string{
		"libs/a/x.go":         "a",
		"libs/b/y.go":         "b",
		"odd dir/ü\tname.txt": "c",
	})
	empty := commitFiles(t, dir, "chore: nothing", nil)

	g := New(dir)
	got, err := g.Log(base, "HEAD", nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []Commit{
		{SHA: empty, Subject: "chore: nothing"},
		{SHA: first, Subject: subject, Body: body,
			Files: []string{"libs/a/x.go", "libs/b/y.go", "odd dir/ü\tname.txt"}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("Log = %#v\nwant %#v", got, want)
	}
}

func TestLogFromRootLimitedToPaths(t *testing.T) {
	dir := newRepo(t)
	a := commitFiles(t, dir, "feat: a", map[string]string{"libs/a/x.go": "1"})
	commitFiles(t, dir, "feat: b", map[string]string{"libs/b/y.go": "1"})
	a2 := commitFiles(t, dir, "fix: a", map[string]string{"libs/a/x.go": "2", "libs/b/y.go": "2"})

	got, err := New(dir).Log("", "HEAD", []string{"libs/a"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].SHA != a2 || got[1].SHA != a {
		t.Fatalf("Log = %#v", got)
	}
	if !reflect.DeepEqual(got[0].Files, []string{"libs/a/x.go", "libs/b/y.go"}) {
		t.Fatalf("files = %q", got[0].Files)
	}
}

func TestLogOfEmptyRangeIsEmpty(t *testing.T) {
	dir := newRepo(t)
	commitFiles(t, dir, "feat: a", map[string]string{"a": "1"})
	got, err := New(dir).Log("HEAD", "HEAD", nil)
	if err != nil || got != nil {
		t.Fatalf("Log = %#v, %v", got, err)
	}
}

func TestLogRejectsUnparsableOutput(t *testing.T) {
	sha := strings.Repeat("a", 40)
	for name, out := range map[string]string{
		"no marker":        "garbage\x00",
		"uppercase sha":    "\x01" + strings.Repeat("A", 40) + "\x00\x00s\x00b\x00",
		"short sha":        "\x01abc\x00\x00s\x00b\x00",
		"truncated record": "\x01" + sha + "\x00\x00subject",
	} {
		t.Run(name, func(t *testing.T) {
			g := NewWithRunner("r", (&fakeRunner{respond: answering(out)}).run)
			if _, err := g.Log("", "HEAD", nil); err == nil || !strings.Contains(err.Error(), "unparsable") {
				t.Fatalf("err = %v", err)
			}
		})
	}
}

func TestTagsMatchOnlyTheirOwnPrefix(t *testing.T) {
	dir := newRepo(t)
	c1 := commitFiles(t, dir, "feat: one", map[string]string{"a": "1"})
	c2 := commitFiles(t, dir, "feat: two", map[string]string{"a": "2"})
	mustGit(t, dir, "tag", "v1.0.0", c1)
	mustGit(t, dir, "tag", "-a", "-m", "release", "v1.1.0", c2)
	mustGit(t, dir, "tag", "vx/y", c1)
	mustGit(t, dir, "tag", "libs/a/v1.0.0", c1)
	mustGit(t, dir, "tag", "-a", "-m", "release", "libs/a/v1.1.0", c2)
	mustGit(t, dir, "tag", "libs/a/vx/y", c1)
	mustGit(t, dir, "tag", "libs/ab/v1.0.0", c1)
	mustGit(t, dir, "tag", "other", c1)
	g := New(dir)

	for prefix, want := range map[string][]Tag{
		"":        {{"v1.0.0", c1}, {"v1.1.0", c2}},
		"libs/a/": {{"libs/a/v1.0.0", c1}, {"libs/a/v1.1.0", c2}},
		"libs/c/": nil,
	} {
		got, err := g.Tags(prefix)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("Tags(%q) = %v, want %v", prefix, got, want)
		}
	}
}

func TestTagsRejectsTagsOfNonCommits(t *testing.T) {
	dir := newRepo(t)
	commitFiles(t, dir, "feat: one", map[string]string{"a": "1"})
	mustGit(t, dir, "tag", "v0.0.1", "HEAD^{tree}")
	if _, err := New(dir).Tags(""); err == nil || !strings.Contains(err.Error(), "not a commit") {
		t.Fatalf("err = %v", err)
	}
}

func TestTagsRejectsUnparsableOutput(t *testing.T) {
	for _, out := range []string{"v1\x00commit\n", "heads/v1\x00commit\x00x\x00\x00\n"} {
		g := NewWithRunner("r", (&fakeRunner{respond: answering(out)}).run)
		if _, err := g.Tags(""); err == nil || !strings.Contains(err.Error(), "unparsable") {
			t.Fatalf("Tags with %q: err = %v", out, err)
		}
	}
}

func TestFirstCommitAddingFindsTheOldestAddition(t *testing.T) {
	dir := newRepo(t)
	commitFiles(t, dir, "chore: base", map[string]string{"other": "1"})
	added := commitFiles(t, dir, "feat: add", map[string]string{"libs/a/go.mod": "1"})
	commitFiles(t, dir, "fix: edit", map[string]string{"libs/a/go.mod": "2"})
	mustGit(t, dir, "rm", "-q", "libs/a/go.mod")
	mustGit(t, dir, "commit", "-q", "-m", "chore: remove")
	commitFiles(t, dir, "feat: re-add", map[string]string{"libs/a/go.mod": "3"})
	g := New(dir)

	got, err := g.FirstCommitAdding("libs/a/go.mod")
	if err != nil || got != added {
		t.Fatalf("FirstCommitAdding = %q, %v; want %q", got, err, added)
	}
	if _, err := g.FirstCommitAdding("missing"); err == nil || !strings.Contains(err.Error(), "no commit adds missing") {
		t.Fatalf("err = %v", err)
	}
}

func TestLastCommitTouchingStopsAtRev(t *testing.T) {
	dir := newRepo(t)
	first := commitFiles(t, dir, "feat: a", map[string]string{"libs/a/x": "1"})
	second := commitFiles(t, dir, "feat: b", map[string]string{"libs/b/x": "1"})
	third := commitFiles(t, dir, "feat: a2", map[string]string{"libs/a/x": "2"})
	g := New(dir)

	for rev, want := range map[string]string{"HEAD": third, second: first} {
		got, err := g.LastCommitTouching("libs/a", rev)
		if err != nil || got != want {
			t.Errorf("LastCommitTouching(libs/a, %s) = %q, %v; want %q", rev, got, err, want)
		}
	}
	if _, err := g.LastCommitTouching("libs/c", "HEAD"); err == nil || !strings.Contains(err.Error(), "touches libs/c") {
		t.Fatalf("err = %v", err)
	}
}

func TestResolveRevNamesTheCommitEvenWhenItTouchesNothing(t *testing.T) {
	dir := newRepo(t)
	first := commitFiles(t, dir, "feat: a", map[string]string{"libs/a/x": "1"})
	empty := commitFiles(t, dir, "fix: force release", nil)
	g := New(dir)
	for rev, want := range map[string]string{"HEAD": empty, first: first} {
		if got, err := g.ResolveRev(rev); err != nil || got != want {
			t.Errorf("ResolveRev(%s) = %q, %v; want %q", rev, got, err, want)
		}
	}
	if _, err := g.ResolveRev("nope"); err == nil {
		t.Error("ResolveRev of an unknown rev succeeded")
	}
}

func TestHeadLinesRejectUnparsableOutput(t *testing.T) {
	for _, out := range []string{"nonul\n", "xyz\x00\n"} {
		g := NewWithRunner("r", (&fakeRunner{respond: answering(out)}).run)
		if _, err := g.LastCommitTouching("p", "HEAD"); err == nil || !strings.Contains(err.Error(), "unparsable") {
			t.Fatalf("LastCommitTouching with %q: err = %v", out, err)
		}
	}
}

func TestShowFileAndTreeHash(t *testing.T) {
	dir := newRepo(t)
	first := commitFiles(t, dir, "feat: a", map[string]string{"libs/a/go.mod": "module a\n"})
	commitFiles(t, dir, "feat: b", map[string]string{"libs/a/go.mod": "module a\n\ngo 1.22\n", "b": "b"})
	g := New(dir)

	got, err := g.ShowFile(first, "libs/a/go.mod")
	if err != nil || string(got) != "module a\n" {
		t.Fatalf("ShowFile = %q, %v", got, err)
	}
	if _, err := g.ShowFile("HEAD", "missing"); err == nil {
		t.Fatal("ShowFile of a missing path succeeded")
	}

	for dirArg, rev := range map[string]string{"": "HEAD^{tree}", ".": "HEAD^{tree}", "libs/a": "HEAD:libs/a"} {
		got, err := g.TreeHash("HEAD", dirArg)
		if want := mustGit(t, dir, "rev-parse", rev); err != nil || got != want {
			t.Errorf("TreeHash(HEAD, %q) = %q, %v; want %q", dirArg, got, err, want)
		}
	}
	if _, err := g.TreeHash("HEAD", "missing"); err == nil {
		t.Fatal("TreeHash of a missing dir succeeded")
	}
}

func TestIsShallow(t *testing.T) {
	dir := newRepo(t)
	commitFiles(t, dir, "feat: a", nil)
	if shallow, err := New(dir).IsShallow(); err != nil || shallow {
		t.Fatalf("IsShallow = %v, %v", shallow, err)
	}
	g := NewWithRunner("r", (&fakeRunner{respond: answering("maybe\n")}).run)
	if _, err := g.IsShallow(); err == nil || !strings.Contains(err.Error(), "maybe") {
		t.Fatalf("err = %v", err)
	}
}

// shallowClone returns a depth-depth clone of a repository holding three commits, and
// the SHAs of those commits oldest first.
func shallowClone(t *testing.T, depth string) (string, []string) {
	t.Helper()
	src := newRepo(t)
	shas := []string{
		commitFiles(t, src, "feat: one", map[string]string{"libs/a/go.mod": "1"}),
		commitFiles(t, src, "feat: two", map[string]string{"libs/b/go.mod": "1"}),
		commitFiles(t, src, "feat: three", map[string]string{"libs/b/go.mod": "2"}),
	}
	dst := filepath.Join(t.TempDir(), "clone")
	mustGit(t, src, "clone", "-q", "--depth", depth, "file://"+src, dst)
	return dst, shas
}

func TestShallowCloneHistoryQueriesReportShallowError(t *testing.T) {
	dir, shas := shallowClone(t, "1")
	g := New(dir)

	if shallow, err := g.IsShallow(); err != nil || !shallow {
		t.Fatalf("IsShallow = %v, %v", shallow, err)
	}
	queries := map[string]struct {
		rev string
		run func() error
	}{
		"Log from a missing since": {shas[0], func() error { _, err := g.Log(shas[0], "HEAD", nil); return err }},
		"Log from the root":        {"HEAD", func() error { _, err := g.Log("", "HEAD", nil); return err }},
		"FirstCommitAdding":        {"HEAD", func() error { _, err := g.FirstCommitAdding("libs/a/go.mod"); return err }},
		"FirstCommitAdding none":   {"HEAD", func() error { _, err := g.FirstCommitAdding("missing"); return err }},
		"LastCommitTouching":       {"HEAD", func() error { _, err := g.LastCommitTouching("libs/a", "HEAD"); return err }},
		"LastCommitTouching none":  {"HEAD", func() error { _, err := g.LastCommitTouching("missing", "HEAD"); return err }},
		"LastCommitTouching gone":  {shas[0], func() error { _, err := g.LastCommitTouching("libs/a", shas[0]); return err }},
		"LastCommitTouching typo":  {"v9.9.9", func() error { _, err := g.LastCommitTouching("libs/a", "v9.9.9"); return err }},
	}
	for name, q := range queries {
		var shallow *ShallowError
		if err := q.run(); !errors.As(err, &shallow) || shallow.Rev != q.rev {
			t.Errorf("%s: err = %v, want ShallowError for %s", name, err, q.rev)
		}
	}
}

// failingLog runs real git in dir but fails every `git log` with a fatal error that has
// nothing to do with the clone's depth.
func failingLog(dir string) *Exec {
	return NewWithRunner(dir, func(d string, args ...string) ([]byte, error) {
		if args[0] == "log" {
			return nil, errors.New("fatal: bad object")
		}
		return RunGit(d, args...)
	})
}

func TestShallowCloneFailuresWithEveryRevisionPresentAreNotShallowErrors(t *testing.T) {
	dir, shas := shallowClone(t, "1")
	g := New(dir)

	queries := map[string]func() error{
		"Log to a missing until":               func() error { _, err := g.Log(shas[2], "v9.9.9", nil); return err },
		"Log between two missing revisions":    func() error { _, err := g.Log(shas[0], "v9.9.9", nil); return err },
		"Log from the root to a missing until": func() error { _, err := g.Log("", "v9.9.9", nil); return err },
		"Log failing between held revisions": func() error {
			_, err := failingLog(dir).Log(shas[2], "HEAD", nil)
			return err
		},
		"Log failing from the root": func() error { _, err := failingLog(dir).Log("", "HEAD", nil); return err },
		"FirstCommitAdding failed": func() error {
			_, err := failingLog(dir).FirstCommitAdding("x")
			return err
		},
		"LastCommitTouching failed at a held rev": func() error {
			_, err := failingLog(dir).LastCommitTouching("libs/a", "HEAD")
			return err
		},
	}
	for name, run := range queries {
		err := run()
		if err == nil || errors.As(err, new(*ShallowError)) {
			t.Errorf("%s: err = %v, want a plain git error", name, err)
		}
	}
}

func TestShallowErrorNamesTheMissingSinceNotUntil(t *testing.T) {
	dir, shas := shallowClone(t, "1")
	_, err := New(dir).Log(shas[0], shas[2], nil)
	var shallow *ShallowError
	if !errors.As(err, &shallow) || shallow.Rev != shas[0] {
		t.Fatalf("err = %v, want ShallowError for %s", err, shas[0])
	}
}

func TestShallowCloneAnswersWithinItsHistory(t *testing.T) {
	dir, shas := shallowClone(t, "2")
	got, err := New(dir).Log(shas[1], "HEAD", nil)
	if err != nil || len(got) != 1 || got[0].SHA != shas[2] {
		t.Fatalf("Log = %#v, %v", got, err)
	}
}

func TestFailuresNameTheGitCommand(t *testing.T) {
	f := &fakeRunner{respond: failing}
	g := NewWithRunner("r", f.run)
	calls := map[string]func() error{
		"tag --list":    func() error { _, err := g.Tags(""); return err },
		"log":           func() error { _, err := g.Log("a", "b", []string{"p"}); return err },
		"--diff-filter": func() error { _, err := g.FirstCommitAdding("p"); return err },
		"log -1":        func() error { _, err := g.LastCommitTouching("p", "HEAD"); return err },
		"cat-file":      func() error { _, err := g.ShowFile("HEAD", "p"); return err },
		"^{commit}":     func() error { _, err := g.ResolveRev("HEAD"); return err },
		"rev-parse --verify": func() error {
			_, err := g.TreeHash("HEAD", "p")
			return err
		},
		"--is-shallow-repository": func() error { _, err := g.IsShallow(); return err },
		"tag -a":                  func() error { return g.CreateAnnotatedTag("v1", "HEAD", "m") },
		"push --atomic":           func() error { return g.PushTags("origin", []string{"v1"}) },
		"tag -d":                  func() error { return g.DeleteTag("v1") },
		"tag -a -f":               func() error { return g.MoveAnnotatedTag("v1", "HEAD", "m") },
		"push --force":            func() error { return g.ForcePushTag("origin", "v1") },
		"symbolic-ref":            func() error { _, err := g.CurrentBranch(); return err },
		"switch -c":               func() error { return g.CreateBranch("b", "HEAD") },
		"add --all":               func() error { _, err := g.Commit("m", []string{"p"}); return err },
		"push origin":             func() error { return g.Push("origin", "b", false) },
		"status":                  func() error { _, err := g.StatusClean(); return err },
		"switch -C":               func() error { return g.ResetBranch("b", "HEAD") },
		"switch --no-guess":       func() error { return g.Switch("b") },
		"symbolic-ref --quiet":    func() error { _, err := g.DefaultBranch("origin"); return err },
		"fetch":                   func() error { return g.Fetch("origin") },
		"rev-list --count":        func() error { _, err := g.IsAncestor("a", "b"); return err },
	}
	for want, call := range calls {
		err := call()
		if err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "boom") {
			t.Errorf("%s: err = %v", want, err)
		}
	}
}

func TestCommitFailsAtEachStep(t *testing.T) {
	for _, step := range []string{"commit", "rev-parse"} {
		g := NewWithRunner("r", (&fakeRunner{respond: func(args []string) ([]byte, error) {
			if args[0] == step {
				return failing(args)
			}
			return nil, nil
		}}).run)
		if _, err := g.Commit("m", []string{"p"}); err == nil || !strings.HasPrefix(err.Error(), "git "+step) {
			t.Errorf("failing %s: err = %v", step, err)
		}
	}
	if _, err := NewWithRunner("r", nil).Commit("m", nil); err == nil {
		t.Fatal("Commit with no paths succeeded")
	}
}

func TestPushTagsPushesEveryTagInOneAtomicPush(t *testing.T) {
	dir := newRepo(t)
	commitFiles(t, dir, "feat: a", nil)
	remote := t.TempDir()
	mustGit(t, remote, "init", "-q", "--bare")

	pushes := 0
	g := NewWithRunner(dir, func(d string, args ...string) ([]byte, error) {
		if args[0] == "push" {
			pushes++
		}
		return RunGit(d, args...)
	})
	tags := []string{"v1.0.0", "libs/a/v1.0.0", "libs/b/v0.1.0"}
	for _, tag := range tags {
		if err := g.CreateAnnotatedTag(tag, "HEAD", "release "+tag); err != nil {
			t.Fatal(err)
		}
	}
	if msg := mustGit(t, dir, "tag", "-l", "--format=%(contents:subject)", "v1.0.0"); msg != "release v1.0.0" {
		t.Fatalf("tag message = %q", msg)
	}
	if err := g.PushTags(remote, tags); err != nil {
		t.Fatal(err)
	}
	if pushes != 1 {
		t.Fatalf("pushes = %d, want 1", pushes)
	}
	got := strings.Split(mustGit(t, remote, "tag", "-l"), "\n")
	if want := []string{"libs/a/v1.0.0", "libs/b/v0.1.0", "v1.0.0"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("remote tags = %q, want %q", got, want)
	}

	if err := g.PushTags(remote, []string{"v2.0.0", "missing"}); err == nil {
		t.Fatal("PushTags of a missing tag succeeded")
	}
	if err := g.PushTags(remote, nil); err == nil {
		t.Fatal("PushTags with no tags succeeded")
	}
}

func TestDeleteTagRemovesTheLocalTagAlone(t *testing.T) {
	dir := newRepo(t)
	commitFiles(t, dir, "feat: a", nil)
	remote := t.TempDir()
	mustGit(t, remote, "init", "-q", "--bare")
	g := New(dir)
	for _, tag := range []string{"libs/a/v1.0.0", "libs/b/v1.0.0"} {
		if err := g.CreateAnnotatedTag(tag, "HEAD", "release "+tag); err != nil {
			t.Fatal(err)
		}
	}
	if err := g.PushTags(remote, []string{"libs/a/v1.0.0"}); err != nil {
		t.Fatal(err)
	}
	for _, tag := range []string{"libs/a/v1.0.0", "libs/b/v1.0.0"} {
		if err := g.DeleteTag(tag); err != nil {
			t.Fatal(err)
		}
	}
	if tags := mustGit(t, dir, "tag", "-l"); tags != "" {
		t.Errorf("local tags = %q, want none", tags)
	}
	if tags := mustGit(t, remote, "tag", "-l"); tags != "libs/a/v1.0.0" {
		t.Errorf("remote tags = %q, want the pushed tag kept", tags)
	}
	if err := g.DeleteTag("libs/a/v1.0.0"); err == nil {
		t.Error("DeleteTag of a missing tag succeeded")
	}
}

func TestForcePushTagMovesOnlyThatTagOnTheRemote(t *testing.T) {
	dir := newRepo(t)
	first := commitFiles(t, dir, "feat: a", nil)
	remote := t.TempDir()
	mustGit(t, remote, "init", "-q", "--bare")
	g := New(dir)
	for _, tag := range []string{"v1", "v2"} {
		if err := g.CreateAnnotatedTag(tag, "HEAD", "release "+tag); err != nil {
			t.Fatal(err)
		}
	}
	if err := g.PushTags(remote, []string{"v1", "v2"}); err != nil {
		t.Fatal(err)
	}
	second := commitFiles(t, dir, "feat: b", nil)
	if err := g.MoveAnnotatedTag("v1", second, "moved"); err != nil {
		t.Fatal(err)
	}
	if err := g.MoveAnnotatedTag("v2", second, "moved"); err != nil {
		t.Fatal(err)
	}
	if err := g.PushTags(remote, []string{"v1"}); err == nil {
		t.Fatal("a plain push replaced a remote tag")
	}
	if err := g.ForcePushTag(remote, "v1"); err != nil {
		t.Fatal(err)
	}
	if got := mustGit(t, remote, "rev-parse", "v1^{commit}"); got != second {
		t.Errorf("remote v1 = %s, want %s", got, second)
	}
	if got := mustGit(t, remote, "rev-parse", "v2^{commit}"); got != first {
		t.Errorf("remote v2 = %s, want it left at %s", got, first)
	}
	if msg := mustGit(t, remote, "tag", "-l", "--format=%(contents:subject)", "v1"); msg != "moved" {
		t.Errorf("remote v1 message = %q", msg)
	}
	if got := mustGit(t, remote, "cat-file", "-t", "v1"); got != "tag" {
		t.Errorf("remote v1 is a %s, want an annotated tag", got)
	}
}

func TestBranchCommitAndPush(t *testing.T) {
	remote := t.TempDir()
	mustGit(t, remote, "init", "-q", "--bare", "-b", "main")
	seed := newRepo(t)
	commitFiles(t, seed, "chore: seed", map[string]string{"keep": "k", "gone": "g"})
	mustGit(t, seed, "push", "-q", remote, "main")
	dir := filepath.Join(t.TempDir(), "clone")
	mustGit(t, seed, "clone", "-q", remote, dir)
	g := New(dir)

	if clean, err := g.StatusClean(); err != nil || !clean {
		t.Fatalf("StatusClean = %v, %v", clean, err)
	}
	if err := g.CreateBranch("release", "HEAD"); err != nil {
		t.Fatal(err)
	}
	if b, err := g.CurrentBranch(); err != nil || b != "release" {
		t.Fatalf("CurrentBranch = %q, %v", b, err)
	}

	writeFile(t, dir, "CHANGELOG.md", "notes\n")
	writeFile(t, dir, "keep", "changed")
	writeFile(t, dir, "staged-elsewhere", "s")
	mustGit(t, dir, "add", "staged-elsewhere")
	if err := os.Remove(filepath.Join(dir, "gone")); err != nil {
		t.Fatal(err)
	}
	if clean, err := g.StatusClean(); err != nil || clean {
		t.Fatalf("StatusClean = %v, %v", clean, err)
	}
	sha, err := g.Commit("chore: release\n\nbody", []string{"CHANGELOG.md", "gone"})
	if err != nil {
		t.Fatal(err)
	}
	if head := mustGit(t, dir, "rev-parse", "HEAD"); sha != head {
		t.Fatalf("Commit = %q, HEAD = %q", sha, head)
	}
	files := mustGit(t, dir, "show", "--name-status", "--format=", "HEAD")
	if files != "A\tCHANGELOG.md\nD\tgone" {
		t.Fatalf("committed files = %q", files)
	}
	if staged := mustGit(t, dir, "diff", "--cached", "--name-only"); staged != "staged-elsewhere" {
		t.Fatalf("still staged = %q", staged)
	}

	if err := g.Push("origin", "release", false); err != nil {
		t.Fatal(err)
	}
	mustGit(t, dir, "fetch", "-q", "origin")
	mustGit(t, dir, "commit", "-q", "--amend", "-m", "chore: release again")
	if err := g.Push("origin", "release", false); err == nil {
		t.Fatal("non-fast-forward Push without force succeeded")
	}
	if err := g.Push("origin", "release", true); err != nil {
		t.Fatal(err)
	}
	if got, want := mustGit(t, remote, "rev-parse", "release"), mustGit(t, dir, "rev-parse", "HEAD"); got != want {
		t.Fatalf("remote release = %q, want %q", got, want)
	}

	mustGit(t, dir, "switch", "-q", "--detach")
	if _, err := g.CurrentBranch(); err == nil {
		t.Fatal("CurrentBranch on a detached HEAD succeeded")
	}
}

func TestBranchesFollowTheRemote(t *testing.T) {
	remote := t.TempDir()
	mustGit(t, remote, "init", "-q", "--bare", "-b", "main")
	seed := newRepo(t)
	first := commitFiles(t, seed, "chore: seed", map[string]string{"f": "1"})
	mustGit(t, seed, "push", "-q", remote, "main", "main:gone")
	dir := filepath.Join(t.TempDir(), "clone")
	mustGit(t, seed, "clone", "-q", remote, dir)
	g := New(dir)

	if b, err := g.DefaultBranch("origin"); err != nil || b != "main" {
		t.Fatalf("DefaultBranch = %q, %v", b, err)
	}
	if b, err := New(seed).DefaultBranch("origin"); err == nil {
		t.Fatalf("DefaultBranch without a remote HEAD = %q", b)
	}

	second := commitFiles(t, seed, "feat: second", map[string]string{"f": "2"})
	mustGit(t, seed, "push", "-q", remote, "main")
	mustGit(t, seed, "push", "-q", remote, ":gone")
	if err := g.Fetch("origin"); err != nil {
		t.Fatal(err)
	}
	if got := mustGit(t, dir, "rev-parse", "origin/main"); got != second {
		t.Fatalf("origin/main = %q, want %q", got, second)
	}
	if refs := mustGit(t, dir, "branch", "-r", "--list", "origin/gone"); refs != "" {
		t.Fatalf("pruned branch remains: %q", refs)
	}
	if err := g.Fetch("nowhere"); err == nil {
		t.Fatal("Fetch of an unknown remote succeeded")
	}

	for _, tc := range []struct {
		ancestor, rev string
		want          bool
	}{
		{"HEAD", "origin/main", true},
		{"origin/main", "HEAD", false},
		{"HEAD", "HEAD", true},
	} {
		if got, err := g.IsAncestor(tc.ancestor, tc.rev); err != nil || got != tc.want {
			t.Errorf("IsAncestor(%s, %s) = %v, %v; want %v", tc.ancestor, tc.rev, got, err, tc.want)
		}
	}
	if _, err := g.IsAncestor("nope", "HEAD"); err == nil {
		t.Error("IsAncestor of an unknown revision succeeded")
	}

	if err := g.ResetBranch("release", "origin/main"); err != nil {
		t.Fatal(err)
	}
	if err := g.ResetBranch("release", first); err != nil {
		t.Fatal(err)
	}
	if b, _ := g.CurrentBranch(); b != "release" || mustGit(t, dir, "rev-parse", "HEAD") != first {
		t.Fatalf("after ResetBranch: branch %q at %s", b, mustGit(t, dir, "rev-parse", "HEAD"))
	}
	if err := g.Switch("main"); err != nil {
		t.Fatal(err)
	}
	if b, _ := g.CurrentBranch(); b != "main" {
		t.Fatalf("after Switch: branch %q", b)
	}
	if err := g.Switch("gone"); err == nil {
		t.Fatal("Switch to a branch only the remote had succeeded")
	}
}

func TestRunGitReportsStderr(t *testing.T) {
	_, err := RunGit(filepath.Join(t.TempDir(), "missing"), "status")
	if err == nil || !strings.Contains(err.Error(), "exit status") || !strings.Contains(err.Error(), "missing") {
		t.Fatalf("err = %v", err)
	}
}

func TestRunGitRunsInTheCLocale(t *testing.T) {
	bin := t.TempDir()
	script := "#!/bin/sh\necho \"LC_ALL=$LC_ALL\" >&2\nexit 1\n"
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o755); err != nil { // #nosec G306 -- a test executable
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("LC_ALL", "de_DE.UTF-8")
	_, err := RunGit(t.TempDir(), "status")
	if err == nil || !strings.Contains(err.Error(), "LC_ALL=C") {
		t.Fatalf("err = %v", err)
	}
}

func TestRunGitWithoutGitOnPath(t *testing.T) {
	t.Setenv("PATH", "")
	if _, err := RunGit(t.TempDir(), "status"); err == nil {
		t.Fatal("RunGit without git on PATH succeeded")
	}
}

func TestFailuresReturnZeroValues(t *testing.T) {
	g := NewWithRunner("r", (&fakeRunner{respond: failing}).run)
	strs := map[string]func() (string, error){
		"FirstCommitAdding":  func() (string, error) { return g.FirstCommitAdding("p") },
		"LastCommitTouching": func() (string, error) { return g.LastCommitTouching("p", "HEAD") },
		"TreeHash":           func() (string, error) { return g.TreeHash("HEAD", "p") },
		"ResolveRev":         func() (string, error) { return g.ResolveRev("HEAD") },
		"CurrentBranch":      g.CurrentBranch,
		"Commit":             func() (string, error) { return g.Commit("m", []string{"p"}) },
		"Commit no paths":    func() (string, error) { return g.Commit("m", nil) },
		"DefaultBranch":      func() (string, error) { return g.DefaultBranch("origin") },
	}
	for name, call := range strs {
		if got, err := call(); err == nil || got != "" {
			t.Errorf("%s = %q, %v; want \"\" and an error", name, got, err)
		}
	}
	bools := map[string]func() (bool, error){
		"IsShallow":   g.IsShallow,
		"StatusClean": g.StatusClean,
		"IsAncestor":  func() (bool, error) { return g.IsAncestor("a", "b") },
	}
	for name, call := range bools {
		if got, err := call(); err == nil || got {
			t.Errorf("%s = %v, %v; want false and an error", name, got, err)
		}
	}
	if got, err := g.Tags(""); err == nil || got != nil {
		t.Errorf("Tags = %v, %v", got, err)
	}
	if got, err := g.Log("", "HEAD", nil); err == nil || got != nil {
		t.Errorf("Log = %v, %v", got, err)
	}
	if got, err := g.ShowFile("HEAD", "p"); err == nil || got != nil {
		t.Errorf("ShowFile = %q, %v", got, err)
	}
}

func TestCommitFailingAtEachStepReturnsNoSHA(t *testing.T) {
	for _, step := range []string{"add", "commit", "rev-parse"} {
		g := NewWithRunner("r", (&fakeRunner{respond: func(args []string) ([]byte, error) {
			if args[0] == step {
				return failing(args)
			}
			return []byte("deadbeef\n"), nil
		}}).run)
		if sha, err := g.Commit("m", []string{"p"}); err == nil || sha != "" {
			t.Errorf("failing %s: Commit = %q, %v", step, sha, err)
		}
	}
}

// scripted answers each git subcommand with the output keyed by its name.
func scripted(out map[string]string) func([]string) ([]byte, error) {
	return func(args []string) ([]byte, error) { return []byte(out[args[0]]), nil }
}

func TestCommitQueriesReturnNoSHAWithTheirErrors(t *testing.T) {
	sha := strings.Repeat("a", 40)
	for name, out := range map[string]map[string]string{
		"boundary": {"log": sha + "\x00grafted\n", "rev-parse": "true\n"},
		"none":     {"log": "", "rev-parse": "false\n"},
	} {
		g := NewWithRunner("r", (&fakeRunner{respond: scripted(out)}).run)
		if got, err := g.FirstCommitAdding("p"); err == nil || got != "" {
			t.Errorf("%s: FirstCommitAdding = %q, %v", name, got, err)
		}
		if got, err := g.LastCommitTouching("p", "HEAD"); err == nil || got != "" {
			t.Errorf("%s: LastCommitTouching = %q, %v", name, got, err)
		}
	}
}

func TestIsShallowOnUnexpectedOutputIsFalse(t *testing.T) {
	g := NewWithRunner("r", (&fakeRunner{respond: answering("true-ish\n")}).run)
	if shallow, err := g.IsShallow(); err == nil || shallow {
		t.Fatalf("IsShallow = %v, %v", shallow, err)
	}
}

func TestStatusCleanIsFalseWithChanges(t *testing.T) {
	g := NewWithRunner("r", (&fakeRunner{respond: answering("?? new\n")}).run)
	if clean, err := g.StatusClean(); err != nil || clean {
		t.Fatalf("StatusClean = %v, %v", clean, err)
	}
}

func TestParseLogFailureReportsNoBoundary(t *testing.T) {
	sha := strings.Repeat("a", 40)
	for _, out := range []string{"garbage\x00", "\x01" + sha + "\x00grafted\x00subject"} {
		commits, grafted, err := parseLog(out)
		if err == nil || grafted || commits != nil {
			t.Errorf("parseLog(%q) = %v, %v, %v", out, commits, grafted, err)
		}
	}
}

func TestHeadLinesFailureReportsNoBoundary(t *testing.T) {
	sha := strings.Repeat("a", 40)
	for name, respond := range map[string]func([]string) ([]byte, error){
		"git fails":  failing,
		"unparsable": answering(sha + "\x00grafted\nnonul\n"),
	} {
		g := NewWithRunner("r", (&fakeRunner{respond: respond}).run)
		shas, grafted, err := g.headLines("log")
		if err == nil || grafted || shas != nil {
			t.Errorf("%s: headLines = %v, %v, %v", name, shas, grafted, err)
		}
	}
}

func TestRestoreResetsTheIndexAndWorkingTree(t *testing.T) {
	dir := newRepo(t)
	commitFiles(t, dir, "chore: base", map[string]string{"f": "x"})
	if err := os.WriteFile(filepath.Join(dir, "f"), []byte("y"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustGit(t, dir, "add", "f")
	g := New(dir)

	if err := g.Restore("HEAD", []string{"f"}); err != nil {
		t.Fatal(err)
	}
	if clean, err := g.StatusClean(); err != nil || !clean {
		t.Errorf("StatusClean = %v, %v; want clean", clean, err)
	}
	if err := g.Restore("HEAD", nil); err == nil {
		t.Error("Restore with no paths succeeded")
	}
}
