package gittest

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/pedromvgomes/toleo/internal/git"
)

// history returns a Fake with three commits: the first adds a/x and b/y, the second
// touches b/y, the third touches a/x.
func history() (f *Fake, c1, c2, c3 string) {
	f = NewFake()
	c1 = f.AddCommit("feat: one", "first body", "a/x", "b/y")
	c2 = f.AddCommit("fix: two", "", "b/y")
	c3 = f.AddCommit("feat: three", "", "a/x")
	return
}

func shas(commits []git.Commit) []string {
	var out []string
	for _, c := range commits {
		out = append(out, c.SHA)
	}
	return out
}

func TestFakeAddCommitGivesDistinctSHAsAndMovesCurrentBranch(t *testing.T) {
	f, c1, c2, c3 := history()
	if len(c1) != 40 || c1 == c2 {
		t.Fatalf("SHAs %q, %q", c1, c2)
	}
	for _, sha := range []string{c1, c2, c3} {
		if strings.Trim(sha, "0123456789abcdef") != "" || sha == strings.Repeat("0", 40) {
			t.Errorf("SHA %q is not 40 lowercase hex digits naming an object", sha)
		}
	}
	if _, _, again, _ := history(); again != c2 {
		t.Errorf("SHAs differ between identical histories: %q, %q", again, c2)
	}
	if err := f.Push("origin", "main", false); err != nil {
		t.Fatalf("main has no commit: %v", err)
	}
}

func TestFakeTagsKeepsOnlyPrefixedVersionTagsWithoutSlashInRemainder(t *testing.T) {
	f, c1, c2, _ := history()
	f.AddTag("v2.0.0", c2)
	f.AddTag("v1.0.0", c1)
	f.AddTag("a/v1.0.0", "HEAD")
	f.AddTag("a/v1/sub", c1)
	f.AddTag("a/other", c1)
	f.AddTag("vx/y", c1)

	root, err := f.Tags("")
	if err != nil {
		t.Fatal(err)
	}
	if want := []git.Tag{{Name: "v1.0.0", Commit: c1}, {Name: "v2.0.0", Commit: c2}}; !reflect.DeepEqual(root, want) {
		t.Errorf("root tags %v, want %v", root, want)
	}
	mod, _ := f.Tags("a/")
	if len(mod) != 1 || mod[0].Name != "a/v1.0.0" {
		t.Errorf("module tags %v", mod)
	}
	none, _ := f.Tags("zzz/")
	if none != nil {
		t.Errorf("no match returned %v", none)
	}
}

func TestFakeLogIsNewestFirstAndBoundedBySinceAndUntil(t *testing.T) {
	f, c1, c2, c3 := history()
	f.AddTag("t", c2)
	if err := f.CreateBranch("topic", c3); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name         string
		since, until string
		want         []string
	}{
		{"all", "", "HEAD", []string{c3, c2, c1}},
		{"until sha", "", c2, []string{c2, c1}},
		{"since excludes itself", c1, "HEAD", []string{c3, c2}},
		{"since tag", "t", "topic", []string{c3}},
		{"since equals until", c3, c3, nil},
		{"since after until", c3, c1, nil},
	} {
		got, err := f.Log(tc.since, tc.until, nil)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if !reflect.DeepEqual(shas(got), tc.want) {
			t.Errorf("%s: %v, want %v", tc.name, shas(got), tc.want)
		}
	}
}

func TestFakeLogOfACommitAloneExcludesItsAncestors(t *testing.T) {
	f, c1, c2, _ := history()
	f.AddTag("t", c2)
	for _, tc := range []struct {
		name, until string
		paths       []string
		want        []string
	}{
		{"sha", c2 + "^!", nil, []string{c2}},
		{"root", c1 + "^!", nil, []string{c1}},
		{"tag", "t^!", nil, []string{c2}},
		{"path it touches", c2 + "^!", []string{"b"}, []string{c2}},
		{"path it leaves alone", c2 + "^!", []string{"a"}, nil},
	} {
		got, err := f.Log("", tc.until, tc.paths)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if !reflect.DeepEqual(shas(got), tc.want) {
			t.Errorf("%s: %v, want %v", tc.name, shas(got), tc.want)
		}
	}
	if _, err := f.Log(c1, c2+"^!", nil); err == nil {
		t.Error("Log with a since and a commit alone succeeded, want an error as git gives")
	}
	if _, err := f.Log("", "gone^!", nil); err == nil {
		t.Error("Log of an unknown commit alone succeeded, want an error")
	}
}

func TestFakeLogFiltersByPathButListsEveryFile(t *testing.T) {
	f := NewFake()
	f.AddCommit("one", "", "a/x", "b/y")
	c2 := f.AddCommit("two", "", "ab/z")
	got, err := f.Log("", "HEAD", []string{"a"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || !reflect.DeepEqual(got[0].Files, []string{"a/x", "b/y"}) {
		t.Errorf("got %+v", got)
	}
	got, _ = f.Log("", "HEAD", []string{"ab/z", "nope"})
	if !reflect.DeepEqual(shas(got), []string{c2}) {
		t.Errorf("exact file path: %v", shas(got))
	}
	got[0].Files[0] = "mutated"
	again, _ := f.Log("", "HEAD", []string{"ab"})
	if again[0].Files[0] != "ab/z" {
		t.Error("Log returned the Fake's own file slice")
	}
}

func TestFakeLogReturnsCommitSubjectAndBody(t *testing.T) {
	f, c1, _, _ := history()
	got, _ := f.Log("", c1, nil)
	if got[0].Subject != "feat: one" || got[0].Body != "first body" {
		t.Errorf("got %+v", got[0])
	}
}

func TestFakeFirstAndLastCommitTouching(t *testing.T) {
	f, c1, c2, c3 := history()
	if got, err := f.FirstCommitAdding("b"); err != nil || got != c1 {
		t.Errorf("FirstCommitAdding = %q, %v", got, err)
	}
	if got, _ := f.LastCommitTouching("a/x", "HEAD"); got != c3 {
		t.Errorf("last at HEAD = %q", got)
	}
	if got, _ := f.LastCommitTouching("a/x", c2); got != c1 {
		t.Errorf("last at c2 = %q", got)
	}
	if _, err := f.FirstCommitAdding("nope"); err == nil || errors.As(err, new(*git.ShallowError)) {
		t.Errorf("FirstCommitAdding unknown path: %v", err)
	}
	if _, err := f.LastCommitTouching("nope", "HEAD"); err == nil || errors.As(err, new(*git.ShallowError)) {
		t.Errorf("LastCommitTouching unknown path: %v", err)
	}
	if _, err := f.LastCommitTouching("a/x", "missing"); err == nil {
		t.Error("LastCommitTouching unknown rev succeeded")
	}
}

func TestFakeResolveRevNamesTheCommit(t *testing.T) {
	f, c1, _, c3 := history()
	f.AddTag("v1.0.0", c1)
	for rev, want := range map[string]string{"HEAD": c3, c1: c1, "v1.0.0": c1} {
		if got, err := f.ResolveRev(rev); err != nil || got != want {
			t.Errorf("ResolveRev(%s) = %q, %v; want %q", rev, got, err, want)
		}
	}
}

func TestFakeShowFileCarriesContentForwardAndCopies(t *testing.T) {
	f, c1, c2, c3 := history()
	f.SetFile(c1, "a/x", []byte("one"))
	f.SetFile(c1, "b/y", []byte("why"))
	f.SetFile(c3, "a/x", []byte("three"))
	for rev, want := range map[string]string{c1: "one", c2: "one", "HEAD": "three"} {
		got, err := f.ShowFile(rev, "a/x")
		if err != nil || string(got) != want {
			t.Errorf("ShowFile(%s) = %q, %v; want %q", rev[:7], got, err, want)
		}
	}
	got, _ := f.ShowFile("HEAD", "b/y")
	got[0] = 'X'
	if again, _ := f.ShowFile("HEAD", "b/y"); string(again) != "why" {
		t.Errorf("ShowFile returned the Fake's own bytes: %q", again)
	}
	if _, err := f.ShowFile(c1, "missing"); err == nil {
		t.Error("missing path succeeded")
	}
	if _, err := f.ShowFile("missing", "a/x"); err == nil {
		t.Error("missing rev succeeded")
	}
}

func TestFakeTreeHashTreatsDotAndEmptyAsRoot(t *testing.T) {
	f, c1, _, _ := history()
	f.SetTreeHash(c1, ".", "root")
	f.SetTreeHash(c1, "a", "adir")
	for dir, want := range map[string]string{"": "root", ".": "root", "a": "adir"} {
		if got, err := f.TreeHash(c1, dir); err != nil || got != want {
			t.Errorf("TreeHash(%q) = %q, %v", dir, got, err)
		}
	}
	if _, err := f.TreeHash(c1, "b"); err == nil {
		t.Error("unset tree succeeded")
	}
	if _, err := f.TreeHash("missing", "a"); err == nil {
		t.Error("missing rev succeeded")
	}
}

func TestFakeShallowAndCleanFlags(t *testing.T) {
	f := NewFake()
	if s, _ := f.IsShallow(); s {
		t.Error("new Fake is shallow")
	}
	if c, _ := f.StatusClean(); !c {
		t.Error("new Fake is dirty")
	}
	f.SetShallow(true)
	f.SetClean(false)
	if s, _ := f.IsShallow(); !s {
		t.Error("SetShallow ignored")
	}
	if c, _ := f.StatusClean(); c {
		t.Error("SetClean ignored")
	}
}

func TestFakeShallowReportsMissingRevisionsAsShallowError(t *testing.T) {
	f, _, _, _ := history()
	f.SetShallow(true)
	check := func(name string, err error) {
		t.Helper()
		var se *git.ShallowError
		if !errors.As(err, &se) {
			t.Errorf("%s: %v, want *git.ShallowError", name, err)
		}
	}
	_, err := f.Log("gone", "HEAD", nil)
	check("Log since", err)
	if _, err = f.Log("", "gone", nil); err == nil || errors.As(err, new(*git.ShallowError)) {
		t.Errorf("Log until: %v, want a plain error for an unknown until", err)
	}
	if _, err = f.Log("gone", "also gone", nil); err == nil || errors.As(err, new(*git.ShallowError)) {
		t.Errorf("Log since and until: %v, want a plain error for an unknown until", err)
	}
	_, err = f.LastCommitTouching("a/x", "gone")
	check("LastCommitTouching rev", err)
	_, err = f.FirstCommitAdding("nope")
	check("FirstCommitAdding", err)
	_, err = f.LastCommitTouching("nope", "HEAD")
	check("LastCommitTouching", err)
	if _, err = f.Log("", "HEAD", nil); err != nil {
		t.Errorf("present history failed: %v", err)
	}
}

func TestFakeCreateAnnotatedTagRecordsAndAddsTag(t *testing.T) {
	f, c1, _, _ := history()
	if err := f.CreateAnnotatedTag("a/v1.0.0", c1, "release"); err != nil {
		t.Fatal(err)
	}
	if want := []CreatedTag{{Name: "a/v1.0.0", Commit: c1, Message: "release"}}; !reflect.DeepEqual(f.CreatedTags, want) {
		t.Errorf("CreatedTags %v", f.CreatedTags)
	}
	if tags, _ := f.Tags("a/"); len(tags) != 1 || tags[0].Commit != c1 {
		t.Errorf("tag not listed: %v", tags)
	}
	if err := f.CreateAnnotatedTag("a/v1.0.0", c1, "again"); err == nil {
		t.Error("duplicate tag succeeded")
	}
	if err := f.CreateAnnotatedTag("a/v2.0.0", "missing", "m"); err == nil {
		t.Error("unknown rev succeeded")
	}
	if len(f.CreatedTags) != 1 {
		t.Errorf("failed calls were recorded: %v", f.CreatedTags)
	}
}

func TestFakeDeleteTagRecordsAndRemovesTag(t *testing.T) {
	f, c1, _, _ := history()
	f.AddTag("a/v1.0.0", c1)
	if err := f.DeleteTag("a/v1.0.0"); err != nil {
		t.Fatal(err)
	}
	if tags, _ := f.Tags("a/"); len(tags) != 0 {
		t.Errorf("deleted tag still listed: %v", tags)
	}
	if err := f.DeleteTag("a/v1.0.0"); err == nil {
		t.Error("deleting a missing tag succeeded")
	}
	if want := []string{"a/v1.0.0"}; !reflect.DeepEqual(f.DeletedTags, want) {
		t.Errorf("DeletedTags %v", f.DeletedTags)
	}
}

func TestFakePushTagsRecordsAndRejectsEmptyOrUnknown(t *testing.T) {
	f, c1, _, _ := history()
	f.AddTag("v1.0.0", c1)
	if err := f.PushTags("origin", nil); err == nil {
		t.Error("empty push succeeded")
	}
	if err := f.PushTags("origin", []string{"v1.0.0", "v9"}); err == nil {
		t.Error("unknown tag succeeded")
	}
	tags := []string{"v1.0.0"}
	if err := f.PushTags("origin", tags); err != nil {
		t.Fatal(err)
	}
	tags[0] = "changed"
	if want := []PushedTags{{Remote: "origin", Tags: []string{"v1.0.0"}}}; !reflect.DeepEqual(f.PushedTags, want) {
		t.Errorf("PushedTags %v", f.PushedTags)
	}
}

func TestFakeMoveAnnotatedTagRepointsAndRecords(t *testing.T) {
	f, c1, c2, _ := history()
	f.AddTag("a/v1", c1)
	if err := f.MoveAnnotatedTag("a/v1", c2, "move"); err != nil {
		t.Fatal(err)
	}
	if err := f.MoveAnnotatedTag("a/v2", c1, "new"); err != nil {
		t.Fatal(err)
	}
	if tags, _ := f.Tags("a/"); len(tags) != 2 || tags[0].Commit != c2 || tags[1].Commit != c1 {
		t.Errorf("tags = %v", tags)
	}
	want := []CreatedTag{{Name: "a/v1", Commit: c2, Message: "move"}, {Name: "a/v2", Commit: c1, Message: "new"}}
	if !reflect.DeepEqual(f.MovedTags, want) {
		t.Errorf("MovedTags %v", f.MovedTags)
	}
	if err := f.MoveAnnotatedTag("a/v3", "missing", "m"); err == nil {
		t.Error("unknown rev succeeded")
	}
	if len(f.MovedTags) != 2 {
		t.Errorf("failed call was recorded: %v", f.MovedTags)
	}
}

func TestFakeForcePushTagRecordsAndRejectsUnknown(t *testing.T) {
	f, c1, _, _ := history()
	f.AddTag("v1", c1)
	if err := f.ForcePushTag("origin", "v9"); err == nil {
		t.Error("unknown tag succeeded")
	}
	if err := f.ForcePushTag("origin", "v1"); err != nil {
		t.Fatal(err)
	}
	if want := []PushedTags{{Remote: "origin", Tags: []string{"v1"}}}; !reflect.DeepEqual(f.ForcePushedTags, want) {
		t.Errorf("ForcePushedTags %v", f.ForcePushedTags)
	}
}

func TestFakeBranchesAndPush(t *testing.T) {
	f, c1, _, _ := history()
	if b, _ := f.CurrentBranch(); b != "main" {
		t.Errorf("branch %q", b)
	}
	if err := f.CreateBranch("release", c1); err != nil {
		t.Fatal(err)
	}
	if b, _ := f.CurrentBranch(); b != "release" {
		t.Errorf("branch %q after create", b)
	}
	if want := []CreatedBranch{{Name: "release", Commit: c1}}; !reflect.DeepEqual(f.CreatedBranches, want) {
		t.Errorf("CreatedBranches %v", f.CreatedBranches)
	}
	if err := f.CreateBranch("release", c1); err == nil {
		t.Error("duplicate branch succeeded")
	}
	if err := f.CreateBranch("other", "missing"); err == nil {
		t.Error("unknown rev succeeded")
	}
	if err := f.Push("origin", "release", true); err != nil {
		t.Fatal(err)
	}
	if err := f.Push("origin", "nope", false); err == nil {
		t.Error("unknown branch succeeded")
	}
	if want := []PushedBranch{{Remote: "origin", Branch: "release", Force: true}}; !reflect.DeepEqual(f.PushedBranches, want) {
		t.Errorf("PushedBranches %v", f.PushedBranches)
	}
	f.SetCurrentBranch("elsewhere")
	if b, _ := f.CurrentBranch(); b != "elsewhere" {
		t.Errorf("branch %q after SetCurrentBranch", b)
	}
}

func TestFakeResetBranchSwitchAndRemote(t *testing.T) {
	f, c1, c2, c3 := history()
	if err := f.ResetBranch("release", c3); err != nil {
		t.Fatal(err)
	}
	if err := f.ResetBranch("release", c1); err != nil {
		t.Fatal(err)
	}
	if b, _ := f.CurrentBranch(); b != "release" {
		t.Errorf("branch %q after reset", b)
	}
	if want := []CreatedBranch{{Name: "release", Commit: c3}, {Name: "release", Commit: c1}}; !reflect.DeepEqual(f.ResetBranches, want) {
		t.Errorf("ResetBranches %v", f.ResetBranches)
	}
	if err := f.ResetBranch("other", "missing"); err == nil {
		t.Error("unknown rev succeeded")
	}
	if err := f.Switch("main"); err != nil {
		t.Fatal(err)
	}
	if err := f.Switch("nope"); err == nil {
		t.Error("unknown branch succeeded")
	}
	if b, _ := f.CurrentBranch(); b != "main" || !reflect.DeepEqual(f.Switches, []string{"main"}) {
		t.Errorf("branch %q, Switches %v", b, f.Switches)
	}

	if err := f.Fetch("origin"); err != nil || !reflect.DeepEqual(f.Fetches, []string{"origin"}) {
		t.Errorf("Fetch = %v, Fetches %v", err, f.Fetches)
	}
	if b, err := f.DefaultBranch("origin"); err != nil || b != "main" {
		t.Errorf("DefaultBranch = %q, %v", b, err)
	}
	f.SetDefaultBranch("trunk")
	if b, err := f.DefaultBranch("origin"); err != nil || b != "trunk" {
		t.Errorf("DefaultBranch = %q, %v", b, err)
	}
	f.SetDefaultBranch("")
	if b, err := f.DefaultBranch("origin"); err == nil {
		t.Errorf("DefaultBranch without a default = %q", b)
	}

	f.SetBranch("origin/main", c2)
	if b, _ := f.CurrentBranch(); b != "main" {
		t.Errorf("SetBranch checked out %q", b)
	}
	for _, tc := range []struct {
		ancestor, rev string
		want          bool
	}{
		{"origin/main", "HEAD", true},
		{"HEAD", "origin/main", false},
		{c2, "origin/main", true},
	} {
		if got, err := f.IsAncestor(tc.ancestor, tc.rev); err != nil || got != tc.want {
			t.Errorf("IsAncestor(%s, %s) = %v, %v; want %v", tc.ancestor, tc.rev, got, err, tc.want)
		}
	}
	if _, err := f.IsAncestor("nope", "HEAD"); err == nil {
		t.Error("unknown ancestor succeeded")
	}
	if _, err := f.IsAncestor("HEAD", "nope"); err == nil {
		t.Error("unknown rev succeeded")
	}
}

func TestFakeCommitAddsCommitSplitsMessageAndRecords(t *testing.T) {
	f, _, _, _ := history()
	paths := []string{"a/x"}
	sha, err := f.Commit("chore: release\n\nnotes here\n", paths)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := f.Log("", "HEAD", nil)
	if got[0].SHA != sha || got[0].Subject != "chore: release" || got[0].Body != "notes here" {
		t.Errorf("head commit %+v", got[0])
	}
	if want := []MadeCommit{{Message: "chore: release\n\nnotes here\n", Paths: []string{"a/x"}, SHA: sha}}; !reflect.DeepEqual(f.MadeCommits, want) {
		t.Errorf("MadeCommits %v", f.MadeCommits)
	}
	if _, err := f.Commit("empty", nil); err == nil {
		t.Error("no paths succeeded")
	}
}

func TestFakeFailNextFailsOnlyTheNextCallOfThatMethod(t *testing.T) {
	boom := errors.New("boom")
	calls := map[string]func(f *Fake) error{
		"Tags":               func(f *Fake) error { _, err := f.Tags(""); return err },
		"Log":                func(f *Fake) error { _, err := f.Log("", "HEAD", nil); return err },
		"FirstCommitAdding":  func(f *Fake) error { _, err := f.FirstCommitAdding("a/x"); return err },
		"LastCommitTouching": func(f *Fake) error { _, err := f.LastCommitTouching("a/x", "HEAD"); return err },
		"ResolveRev":         func(f *Fake) error { _, err := f.ResolveRev("HEAD"); return err },
		"ShowFile":           func(f *Fake) error { _, err := f.ShowFile("HEAD", "a/x"); return err },
		"TreeHash":           func(f *Fake) error { _, err := f.TreeHash("HEAD", ""); return err },
		"ListTree":           func(f *Fake) error { _, err := f.ListTree("HEAD", "."); return err },
		"IsShallow":          func(f *Fake) error { _, err := f.IsShallow(); return err },
		"CreateAnnotatedTag": func(f *Fake) error { return f.CreateAnnotatedTag("v1", "HEAD", "m") },
		"PushTags":           func(f *Fake) error { return f.PushTags("origin", []string{"v1"}) },
		"DeleteTag":          func(f *Fake) error { return f.DeleteTag("v1") },
		"MoveAnnotatedTag":   func(f *Fake) error { return f.MoveAnnotatedTag("v1", "HEAD", "m") },
		"ForcePushTag":       func(f *Fake) error { return f.ForcePushTag("origin", "v1") },
		"CurrentBranch":      func(f *Fake) error { _, err := f.CurrentBranch(); return err },
		"CreateBranch":       func(f *Fake) error { return f.CreateBranch("b", "HEAD") },
		"Commit":             func(f *Fake) error { _, err := f.Commit("m", []string{"p"}); return err },
		"Push":               func(f *Fake) error { return f.Push("origin", "main", false) },
		"StatusClean":        func(f *Fake) error { _, err := f.StatusClean(); return err },
		"ResetBranch":        func(f *Fake) error { return f.ResetBranch("b", "HEAD") },
		"Switch":             func(f *Fake) error { return f.Switch("main") },
		"DefaultBranch":      func(f *Fake) error { _, err := f.DefaultBranch("origin"); return err },
		"Fetch":              func(f *Fake) error { return f.Fetch("origin") },
		"IsAncestor":         func(f *Fake) error { _, err := f.IsAncestor("HEAD", "HEAD"); return err },
	}
	for method, call := range calls {
		f, c1, _, _ := history()
		f.SetFile(c1, "a/x", []byte("x"))
		f.SetTreeHash("HEAD", "", "h")
		f.FailNext(method, boom)
		if err := call(f); !errors.Is(err, boom) {
			t.Errorf("%s: first call = %v, want injected error", method, err)
		}
		if err := call(f); errors.Is(err, boom) {
			t.Errorf("%s: injected error repeated", method)
		}
	}
}

func TestFakeSetupPanicsOnUnknownRevision(t *testing.T) {
	defer func() {
		r := recover()
		if s, _ := r.(string); !strings.Contains(s, `unknown revision "nope"`) {
			t.Errorf("recovered %v", r)
		}
	}()
	NewFake().AddTag("v1", "nope")
}

func TestFakeFullSHAWinsOverATagOfTheSameName(t *testing.T) {
	f, c1, _, c3 := history()
	f.AddTag(c1, c3)
	got, err := f.Log("", c1, nil)
	if err != nil || !reflect.DeepEqual(shas(got), []string{c1}) {
		t.Fatalf("Log until %s = %v, %v; want only that commit", c1, shas(got), err)
	}
}

func TestFakeFailuresReturnZeroValues(t *testing.T) {
	boom := errors.New("boom")
	type strCall struct {
		method string
		call   func(f *Fake) (string, error)
	}
	strs := map[string]strCall{
		"FirstCommitAdding injected":  {"FirstCommitAdding", func(f *Fake) (string, error) { return f.FirstCommitAdding("a/x") }},
		"FirstCommitAdding none":      {"", func(f *Fake) (string, error) { return f.FirstCommitAdding("nope") }},
		"LastCommitTouching injected": {"LastCommitTouching", func(f *Fake) (string, error) { return f.LastCommitTouching("a/x", "HEAD") }},
		"LastCommitTouching rev":      {"", func(f *Fake) (string, error) { return f.LastCommitTouching("a/x", "gone") }},
		"LastCommitTouching none":     {"", func(f *Fake) (string, error) { return f.LastCommitTouching("nope", "HEAD") }},
		"ResolveRev injected":         {"ResolveRev", func(f *Fake) (string, error) { return f.ResolveRev("HEAD") }},
		"ResolveRev rev":              {"", func(f *Fake) (string, error) { return f.ResolveRev("gone") }},
		"TreeHash injected":           {"TreeHash", func(f *Fake) (string, error) { return f.TreeHash("HEAD", "") }},
		"TreeHash rev":                {"", func(f *Fake) (string, error) { return f.TreeHash("gone", "") }},
		"TreeHash dir":                {"", func(f *Fake) (string, error) { return f.TreeHash("HEAD", "nope") }},
		"CurrentBranch injected":      {"CurrentBranch", func(f *Fake) (string, error) { return f.CurrentBranch() }},
		"Commit injected":             {"Commit", func(f *Fake) (string, error) { return f.Commit("m", []string{"p"}) }},
		"Commit no paths":             {"", func(f *Fake) (string, error) { return f.Commit("m", nil) }},
		"DefaultBranch injected":      {"DefaultBranch", func(f *Fake) (string, error) { return f.DefaultBranch("origin") }},
		"DefaultBranch none": {"", func(f *Fake) (string, error) {
			f.SetDefaultBranch("")
			return f.DefaultBranch("origin")
		}},
	}
	for name, tc := range strs {
		f, _, _, _ := history()
		f.SetTreeHash("HEAD", "", "h")
		if tc.method != "" {
			f.FailNext(tc.method, boom)
		}
		if got, err := tc.call(f); err == nil || got != "" {
			t.Errorf("%s = %q, %v; want \"\" and an error", name, got, err)
		}
	}
	type boolCall struct {
		method string
		call   func(f *Fake) (bool, error)
	}
	for name, tc := range map[string]boolCall{
		"IsShallow injected":   {"IsShallow", (*Fake).IsShallow},
		"StatusClean injected": {"StatusClean", (*Fake).StatusClean},
		"IsAncestor injected":  {"IsAncestor", func(f *Fake) (bool, error) { return f.IsAncestor("HEAD", "HEAD") }},
		"IsAncestor ancestor":  {"", func(f *Fake) (bool, error) { return f.IsAncestor("gone", "HEAD") }},
		"IsAncestor rev":       {"", func(f *Fake) (bool, error) { return f.IsAncestor("HEAD", "gone") }},
	} {
		f, _, _, _ := history()
		f.SetShallow(true)
		if tc.method != "" {
			f.FailNext(tc.method, boom)
		}
		if got, err := tc.call(f); err == nil || got {
			t.Errorf("%s = %v, %v; want false and an error", name, got, err)
		}
	}
}
