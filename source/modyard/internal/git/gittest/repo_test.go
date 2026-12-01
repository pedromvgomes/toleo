package gittest

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// failRecorder wraps a test so a Fatalf is recorded rather than failing the test, and
// stops the calling goroutine as testing.T does.
type failRecorder struct {
	testing.TB
	dir    string
	failed string
}

func (r *failRecorder) Fatalf(format string, args ...any) {
	r.failed = strings.SplitN(fmt.Sprintf(format, args...), ":", 2)[0]
	runtime.Goexit()
}

func (r *failRecorder) TempDir() string {
	if r.dir != "" {
		return r.dir
	}
	return r.TB.TempDir()
}

// fatal runs fn on its own goroutine and returns the format of the Fatalf it ended in.
func fatal(t *testing.T, dir string, fn func(tb testing.TB)) string {
	t.Helper()
	rec := &failRecorder{TB: t, dir: dir}
	done := make(chan struct{})
	go func() {
		defer close(done)
		fn(rec)
	}()
	<-done
	return rec.failed
}

func TestNewRepoInitialisesOnMainBranch(t *testing.T) {
	r := NewRepo(t)
	if got := r.Run("symbolic-ref", "--short", "HEAD"); got != "main" {
		t.Errorf("branch %q", got)
	}
	if b, err := r.Git().CurrentBranch(); err != nil || b != "main" {
		t.Errorf("Exec branch %q, %v", b, err)
	}
	if clean, _ := r.Git().StatusClean(); !clean {
		t.Error("new repo is dirty")
	}
}

func TestRepoWriteCommitAndTag(t *testing.T) {
	r := NewRepo(t)
	r.Write("a/x.txt", "one")
	sha := r.Commit("feat: one", "a/x.txt")
	if len(sha) != 40 || sha != r.Run("rev-parse", "HEAD") {
		t.Errorf("sha %q", sha)
	}
	if got, err := os.ReadFile(filepath.Join(r.Path(), "a", "x.txt")); err != nil || string(got) != "one" {
		t.Errorf("file %q, %v", got, err)
	}
	r.Tag("v1.0.0")
	r.AnnotatedTag("v1.1.0", "release")
	if got := r.Run("cat-file", "-t", "v1.1.0"); got != "tag" {
		t.Errorf("annotated tag is a %s", got)
	}
	if got := r.Run("cat-file", "-t", "v1.0.0"); got != "commit" {
		t.Errorf("lightweight tag is a %s", got)
	}
	empty := r.Commit("chore: empty")
	if empty == sha {
		t.Error("commit without files made no commit")
	}
}

func TestRepoCommitStagesDeletions(t *testing.T) {
	r := NewRepo(t)
	r.Write("x", "1")
	r.Commit("add", "x")
	if err := os.Remove(filepath.Join(r.Path(), "x")); err != nil {
		t.Fatal(err)
	}
	r.Commit("remove", "x")
	if got := r.Run("ls-files"); got != "" {
		t.Errorf("tracked files %q", got)
	}
}

func TestRepoCommitIsHermetic(t *testing.T) {
	r := NewRepo(t)
	r.Commit("one")
	if got := r.Run("log", "-1", "--format=%an <%ae> %cn <%ce> %aI"); got !=
		"Test Author <author@example.com> Test Committer <committer@example.com> 2024-01-01T00:00:00Z" {
		t.Errorf("identity %q", got)
	}
}

func TestHermeticEnvDropsRedirectingGitVariables(t *testing.T) {
	t.Setenv("GIT_DIR", "/elsewhere")
	t.Setenv("GIT_WORK_TREE", "/elsewhere")
	env := hermeticEnv()
	for _, kv := range env {
		if strings.HasPrefix(kv, "GIT_DIR=") || strings.HasPrefix(kv, "GIT_WORK_TREE=") {
			t.Errorf("env kept %s", kv)
		}
	}
	if !slices.Contains(env, "GIT_CONFIG_GLOBAL="+os.DevNull) {
		t.Error("global configuration is not disabled")
	}
}

func TestRepoAddBareRemoteReceivesPushes(t *testing.T) {
	r := NewRepo(t)
	r.Write("x", "1")
	r.Commit("one", "x")
	r.Tag("v1.0.0")
	remote := r.AddBareRemote("origin")
	if got := r.Run("remote", "get-url", "origin"); got != remote {
		t.Errorf("remote url %q, want %q", got, remote)
	}
	if err := r.Git().Push("origin", "main", false); err != nil {
		t.Fatal(err)
	}
	if err := r.Git().PushTags("origin", []string{"v1.0.0"}); err != nil {
		t.Fatal(err)
	}
	if got := r.Run("--git-dir", remote, "tag", "--list"); got != "v1.0.0" {
		t.Errorf("remote tags %q", got)
	}
}

func TestRepoFailuresFailTheTest(t *testing.T) {
	for name, tc := range map[string]struct {
		dir  string
		fn   func(tb testing.TB)
		want string
	}{
		"git failure": {fn: func(tb testing.TB) { NewRepo(tb).Run("no-such-command") }, want: "git no-such-command"},
		"init failure": {
			dir:  filepath.Join(os.DevNull, "missing"),
			fn:   func(tb testing.TB) { NewRepo(tb) },
			want: "git init -q -b main",
		},
		"write: directory": {
			fn: func(tb testing.TB) {
				r := NewRepo(tb)
				r.Write("f", "x")
				r.Write("f/g", "y")
			},
			want: "create directory for f/g",
		},
		"write: file": {
			fn: func(tb testing.TB) {
				r := NewRepo(tb)
				r.Write("d/x", "x")
				r.Write("d", "y")
			},
			want: "write d",
		},
	} {
		if got := fatal(t, tc.dir, tc.fn); got != tc.want {
			t.Errorf("%s: failed with %q, want %q", name, got, tc.want)
		}
	}
}
