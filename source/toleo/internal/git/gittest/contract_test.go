package gittest

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"testing"

	"github.com/pedromvgomes/toleo/internal/git"
)

// step is one commit of the history both implementations are built from.
type step struct {
	subject, body string
	files         map[string]string
}

var steps = []step{
	{"feat: one", "first body", map[string]string{"a/x.txt": "one", "b/y.txt": "why"}},
	{"fix: two", "", map[string]string{"b/y.txt": "why two"}},
	{"feat: three", "line one\n\nline two", map[string]string{"a/x.txt": "three", "ab/z.txt": "zed"}},
	{"chore: four", "", map[string]string{"b/y.txt": "why four"}},
}

// tagged are the tags both implementations carry, by the step they point to.
var tagged = map[string]int{
	"v1.0.0":     0,
	"v1.1.0":     2,
	"vx/y":       0,
	"a/v1.0.0":   0,
	"a/v1.1.0":   2,
	"a/v1/sub":   1,
	"a/other":    1,
	"a/v2.0.0-x": 3,
}

// world is a Git together with the SHA each step got.
type world struct {
	git  git.Git
	shas []string
}

func sortedFiles(files map[string]string) []string {
	var out []string
	for p := range files {
		out = append(out, p)
	}
	sort.Strings(out)
	return out
}

func fakeWorld() world {
	f := NewFake()
	w := world{git: f}
	for _, s := range steps {
		sha := f.AddCommit(s.subject, s.body, sortedFiles(s.files)...)
		for p, c := range s.files {
			f.SetFile(sha, p, []byte(c))
		}
		w.shas = append(w.shas, sha)
	}
	for name, i := range tagged {
		f.AddTag(name, w.shas[i])
	}
	return w
}

func execWorld(t *testing.T) world {
	r := NewRepo(t)
	w := world{git: r.Git()}
	for i, s := range steps {
		for p, c := range s.files {
			r.Write(p, c)
		}
		msg := s.subject
		if s.body != "" {
			msg += "\n\n" + s.body
		}
		w.shas = append(w.shas, r.Commit(msg, sortedFiles(s.files)...))
		for name, at := range tagged {
			if at == i && name != "v1.1.0" {
				r.Tag(name)
			} else if at == i {
				r.AnnotatedTag(name, "release")
			}
		}
	}
	return w
}

// label replaces each SHA by its step index so results compare across implementations.
func (w world) label(sha string) int {
	for i, s := range w.shas {
		if s == sha {
			return i
		}
	}
	return -1
}

func (w world) labels(commits []git.Commit) []git.Commit {
	var out []git.Commit
	for _, c := range commits {
		c.SHA = string(rune('0' + w.label(c.SHA)))
		out = append(out, c)
	}
	return out
}

// TestFakeMatchesExec runs each scenario against a Fake and a real repository and requires
// the same answers.
func TestFakeMatchesExec(t *testing.T) {
	worlds := map[string]world{"fake": fakeWorld(), "exec": execWorld(t)}
	outcome := func(w world, scenario string) any {
		g := w.git
		rev := func(i int) string { return w.shas[i] }
		switch scenario {
		case "tags root":
			tags, err := g.Tags("")
			return pair(w.labelTags(tags), err != nil)
		case "tags module":
			tags, err := g.Tags("a/")
			return pair(w.labelTags(tags), err != nil)
		case "tags unmatched":
			tags, err := g.Tags("zzz/")
			return pair(w.labelTags(tags), err != nil)
		case "log all":
			c, err := g.Log("", "HEAD", nil)
			return pair(w.labels(c), err != nil)
		case "log until sha":
			c, err := g.Log("", rev(1), nil)
			return pair(w.labels(c), err != nil)
		case "log since until":
			c, err := g.Log(rev(0), rev(2), nil)
			return pair(w.labels(c), err != nil)
		case "log since tag":
			c, err := g.Log("v1.0.0", "HEAD", nil)
			return pair(w.labels(c), err != nil)
		case "log since equals until":
			c, err := g.Log(rev(2), rev(2), nil)
			return pair(w.labels(c), err != nil)
		case "log directory path":
			c, err := g.Log("", "HEAD", []string{"a"})
			return pair(w.labels(c), err != nil)
		case "log file path":
			c, err := g.Log("", "HEAD", []string{"b/y.txt"})
			return pair(w.labels(c), err != nil)
		case "log several paths":
			c, err := g.Log(rev(0), "HEAD", []string{"a", "ab"})
			return pair(w.labels(c), err != nil)
		case "log unknown until":
			c, err := g.Log("", "nope", nil)
			return pair(w.labels(c), err != nil)
		case "log commit alone":
			c, err := g.Log("", rev(2)+"^!", nil)
			return pair(w.labels(c), err != nil)
		case "log root commit alone":
			c, err := g.Log("", rev(0)+"^!", nil)
			return pair(w.labels(c), err != nil)
		case "log tag alone":
			c, err := g.Log("", "v1.1.0^!", nil)
			return pair(w.labels(c), err != nil)
		case "log head alone":
			c, err := g.Log("", "HEAD^!", nil)
			return pair(w.labels(c), err != nil)
		case "log commit alone on its path":
			c, err := g.Log("", rev(2)+"^!", []string{"ab"})
			return pair(w.labels(c), err != nil)
		case "log commit alone off its path":
			c, err := g.Log("", rev(1)+"^!", []string{"a"})
			return pair(w.labels(c), err != nil)
		case "log unknown commit alone":
			c, err := g.Log("", "nope^!", nil)
			return pair(w.labels(c), err != nil)
		case "log since and commit alone":
			c, err := g.Log(rev(0), rev(2)+"^!", nil)
			return pair(w.labels(c), err != nil)
		case "first commit adding file":
			s, err := g.FirstCommitAdding("ab/z.txt")
			return pair(w.label(s), err != nil)
		case "first commit adding unknown":
			s, err := g.FirstCommitAdding("nope.txt")
			return pair(w.label(s), err != nil)
		case "first commit adding directory":
			s, err := g.FirstCommitAdding("ab")
			return pair(w.label(s), err != nil)
		case "first commit adding directory with later files":
			s, err := g.FirstCommitAdding("a")
			return pair(w.label(s), err != nil)
		case "list directory":
			files, err := g.ListTree("HEAD", "a")
			return pair(files, err != nil)
		case "list directory beside one it prefixes":
			files, err := g.ListTree("HEAD", "ab")
			return pair(files, err != nil)
		case "list root":
			files, err := g.ListTree("HEAD", ".")
			return pair(files, err != nil)
		case "list root by empty name":
			files, err := g.ListTree("HEAD", "")
			return pair(files, err != nil)
		case "list directory at older rev":
			files, err := g.ListTree(rev(0), "b")
			return pair(files, err != nil)
		case "list directory absent at rev":
			files, err := g.ListTree(rev(0), "ab")
			return pair(files, err != nil)
		case "list unknown directory":
			files, err := g.ListTree("HEAD", "nope")
			return pair(files, err != nil)
		case "list unknown rev":
			files, err := g.ListTree("nope", "a")
			return pair(len(files), err != nil)
		case "last commit touching at head":
			s, err := g.LastCommitTouching("b/y.txt", "HEAD")
			return pair(w.label(s), err != nil)
		case "last commit touching at older rev":
			s, err := g.LastCommitTouching("b/y.txt", rev(2))
			return pair(w.label(s), err != nil)
		case "last commit touching unknown path":
			s, err := g.LastCommitTouching("nope.txt", "HEAD")
			return pair(w.label(s), err != nil)
		case "last commit touching unknown rev":
			s, err := g.LastCommitTouching("a/x.txt", "nope")
			return pair(w.label(s), err != nil)
		case "show file at head":
			b, err := g.ShowFile("HEAD", "b/y.txt")
			return pair(string(b), err != nil)
		case "show file carried forward":
			b, err := g.ShowFile(rev(3), "a/x.txt")
			return pair(string(b), err != nil)
		case "show file at older rev":
			b, err := g.ShowFile("v1.0.0", "a/x.txt")
			return pair(string(b), err != nil)
		case "show missing file":
			b, err := g.ShowFile("HEAD", "nope.txt")
			return pair(string(b), err != nil)
		case "show file at unknown rev":
			b, err := g.ShowFile("nope", "a/x.txt")
			return pair(string(b), err != nil)
		case "hash file carried forward":
			return hashesEqual(g, rev(3), "HEAD", "a/x.txt")
		case "hash file changed since":
			return hashesEqual(g, "v1.0.0", "HEAD", "a/x.txt")
		case "hash missing file":
			h, err := g.TreeHash("HEAD", "nope.txt")
			return pair(h, err != nil)
		case "older is ancestor":
			ok, err := g.IsAncestor(rev(1), "HEAD")
			return pair(ok, err != nil)
		case "newer is not ancestor":
			ok, err := g.IsAncestor("HEAD", "v1.0.0")
			return pair(ok, err != nil)
		case "commit is its own ancestor":
			ok, err := g.IsAncestor(rev(2), rev(2))
			return pair(ok, err != nil)
		case "unknown is no ancestor":
			ok, err := g.IsAncestor("nope", "HEAD")
			return pair(ok, err != nil)
		}
		t.Fatalf("unknown scenario %q", scenario)
		return nil
	}
	for _, scenario := range []string{
		"tags root", "tags module", "tags unmatched",
		"log all", "log until sha", "log since until", "log since tag", "log since equals until",
		"log directory path", "log file path", "log several paths", "log unknown until",
		"log commit alone", "log root commit alone", "log tag alone", "log head alone",
		"log commit alone on its path", "log commit alone off its path",
		"log unknown commit alone", "log since and commit alone",
		"first commit adding file", "first commit adding unknown",
		"first commit adding directory", "first commit adding directory with later files",
		"list directory", "list directory beside one it prefixes", "list root", "list root by empty name",
		"list directory at older rev", "list directory absent at rev", "list unknown directory", "list unknown rev",
		"last commit touching at head", "last commit touching at older rev",
		"last commit touching unknown path", "last commit touching unknown rev",
		"show file at head", "show file carried forward", "show file at older rev",
		"show missing file", "show file at unknown rev",
		"hash file carried forward", "hash file changed since", "hash missing file",
	} {
		t.Run(scenario, func(t *testing.T) {
			fake, exec := outcome(worlds["fake"], scenario), outcome(worlds["exec"], scenario)
			if !reflect.DeepEqual(fake, exec) {
				t.Errorf("fake %+v\nexec %+v", fake, exec)
			}
		})
	}
}

// hashesEqual reports whether path has one hash at both revisions. The fake and git hash with
// different algorithms, so they agree on which contents differ and not on a hash.
func hashesEqual(g git.Git, a, b, path string) result {
	first, err := g.TreeHash(a, path)
	second, secondErr := g.TreeHash(b, path)
	return result{Value: first == second, Failed: err != nil || secondErr != nil}
}

type result struct {
	Value  any
	Failed bool
}

func pair(v any, failed bool) result { return result{v, failed} }

func (w world) labelTags(tags []git.Tag) []git.Tag {
	var out []git.Tag
	for _, tg := range tags {
		tg.Commit = string(rune('0' + w.label(tg.Commit)))
		out = append(out, tg)
	}
	return out
}

// TestFakeCommitMatchesExec commits each message through git.Git's Commit on a Fake and on
// a real repository and requires Log to split it into the same subject and body.
func TestFakeCommitMatchesExec(t *testing.T) {
	for name, message := range map[string]string{
		"subject only":               "feat: one",
		"subject and body":           "feat: one\n\nthe body",
		"multi-line first paragraph": "a\nb\n\nbody",
		"body of several paragraphs": "fix: two\n\nfirst\nsecond\n\n\n\nthird\n",
		"surrounding blank lines":    "\n\n  chore: three  \n \n\nbody  \n\n",
		"trailing whitespace":        "feat: four\t\nwraps \n\nbody\t\n",
	} {
		t.Run(name, func(t *testing.T) {
			f := NewFake()
			r := NewRepo(t)
			r.Write("f", "x")
			var got [2][]git.Commit
			for i, g := range []git.Git{f, r.Git()} {
				if _, err := g.Commit(message, []string{"f"}); err != nil {
					t.Fatal(err)
				}
				commits, err := g.Log("", "HEAD", nil)
				if err != nil {
					t.Fatal(err)
				}
				for j := range commits {
					commits[j].SHA = ""
				}
				got[i] = commits
			}
			if !reflect.DeepEqual(got[0], got[1]) {
				t.Errorf("fake %+v\nexec %+v", got[0], got[1])
			}
		})
	}
}

// TestFakeRestoreMatchesExec requires Restore to succeed for a resolvable revision and fail
// for an unknown one or for no paths, on a Fake and on a real repository, and the real one
// to put the file back.
func TestFakeRestoreMatchesExec(t *testing.T) {
	f := NewFake()
	f.AddCommit("feat: one", "", "f")
	r := NewRepo(t)
	r.Write("f", "x")
	r.Commit("feat: one", "f")
	r.Write("f", "y")
	for _, g := range []git.Git{f, r.Git()} {
		if err := g.Restore("HEAD", nil); err == nil {
			t.Errorf("%T: Restore with no paths succeeded", g)
		}
		if err := g.Restore("nope", []string{"f"}); err == nil {
			t.Errorf("%T: Restore of an unknown revision succeeded", g)
		}
		if err := g.Restore("HEAD", []string{"f"}); err != nil {
			t.Errorf("%T: Restore = %v", g, err)
		}
	}
	if got, _ := os.ReadFile(filepath.Join(r.Path(), "f")); string(got) != "x" {
		t.Errorf("f = %q, want x", got)
	}
	if len(f.Restores) != 1 || f.Restores[0].Rev != "HEAD" {
		t.Errorf("Restores = %+v", f.Restores)
	}
	f.FailNext("Restore", errors.New("boom"))
	if err := f.Restore("HEAD", []string{"f"}); err == nil {
		t.Error("Restore ignored the injected failure")
	}
}
