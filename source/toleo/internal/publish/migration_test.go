package publish

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/pedromvgomes/toleo/internal/forge/forgetest"
	"github.com/pedromvgomes/toleo/internal/git/gittest"
	"github.com/pedromvgomes/toleo/internal/language/languagetest"
	"github.com/pedromvgomes/toleo/internal/output"
	"github.com/pedromvgomes/toleo/internal/prompt"
	"github.com/pedromvgomes/toleo/internal/release"
)

// migratedFixture returns a repository whose libs/a, tagged v1.2.0 and imported by
// services/b, takes a breaking change that `toleo release --yes` prepares as a migration
// to example.com/a/v2. The release is committed and pushed to origin as merged.
func migratedFixture(t *testing.T) fixture {
	t.Helper()
	r := gittest.NewRepo(t)
	r.Write(".toleo.yaml", commandConfig)
	r.Write("libs/a/go.mod", "module example.com/a\n\ngo 1.22\n")
	r.Write("libs/a/a.go", "package a\n\nconst X = 1\n")
	r.Write("services/b/go.mod", "module example.com/b\n\ngo 1.22\n\nrequire example.com/a v1.2.0\n")
	r.Write("services/b/b.go", "package b\n\nimport \"example.com/a\"\n\nconst Y = a.X\n")
	r.Commit("chore: start", ".")
	r.Tag("libs/a/v1.2.0")
	r.Tag("services/b/v1.0.0")
	r.Write("libs/a/a.go", "package a\n\nconst X = 2\n")
	r.Commit("feat!: change x", "libs/a")

	_, err := release.Prepare(release.Deps{
		FS:       os.DirFS(r.Path()),
		Git:      r.Git(),
		Prompter: prompt.NewScripted(prompt.ScriptedAnswers{Yes: true}, nil),
		Now:      func() time.Time { return time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC) },
		Write:    release.NewWriter(r.Path(), r.Runner(), languagetest.SumTidyRunner, output.Real{}).Write,
	}, release.Options{})
	if err != nil {
		t.Fatal(err)
	}
	merged := r.Commit("chore(release): libs/a@v2.0.0, services/b@v1.0.1", ".")
	remote := r.AddBareRemote("origin")
	r.Run("push", "-q", "origin", "main")
	return fixture{repo: r, remote: remote, gh: forgetest.NewFake(), merged: merged}
}

func TestPublishTagsTheNewMajorOfAMigratedModule(t *testing.T) {
	f := migratedFixture(t)
	if got := f.repo.Run("show", "HEAD:libs/a/go.mod"); !strings.HasPrefix(got, "module example.com/a/v2\n") {
		t.Fatalf("libs/a/go.mod on the release commit =\n%s", got)
	}

	got := f.run(t, "--json")
	if got.code != 0 {
		t.Fatalf("exit code = %d, stdout %q, stderr %q", got.code, got.stdout, got.stderr)
	}
	for _, tag := range []string{"libs/a/v2.0.0", "services/b/v1.0.1"} {
		if at := f.remoteTag(tag); at != f.merged {
			t.Errorf("%s on origin is at %q, want the release commit %s", tag, at, f.merged)
		}
	}
}
