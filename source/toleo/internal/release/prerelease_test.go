package release

import (
	"strings"
	"testing"

	"github.com/pedromvgomes/toleo/internal/git/gittest"
)

// refused runs a release in r and fails unless the guardrails reject it with
// every one of parts, leaving the working tree as it was.
func refused(t *testing.T, r *gittest.Repo, parts []string, args ...string) {
	t.Helper()
	got := executeIn(t, r.Path(), append([]string{"--no-pr", "--yes", "--json"}, args...)...)
	if got.code == 0 || errorCode(t, got.stdout) != CodeGuard {
		t.Fatalf("exit %d: %s%s", got.code, got.stdout, got.stderr)
	}
	for _, part := range parts {
		if !strings.Contains(got.stdout, part) {
			t.Errorf("error lacks %q:\n%s", part, got.stdout)
		}
	}
	assertClean(t, r)
}

func TestAStableVersionIsRefusedWhenItsSiblingReleasesAPreRelease(t *testing.T) {
	refused(t, npmRepo(t), []string{"prerelease-dependency", "require @acme/a ^1.2.0-beta.1 is on a pre-release: release @acme/a as stable too"},
		"--bump", "packages/a=v1.2.0-beta.1,packages/b=v1.1.1")
	refused(t, commandRepo(t), []string{"prerelease-dependency", "require example.com/a v0.2.0-beta.1 is on a pre-release: release example.com/a as stable too"},
		"--bump", "libs/a=v0.2.0-beta.1,libs/b=v0.2.0")
}

func TestAStableVersionIsRefusedWhileItRequiresASiblingsPreRelease(t *testing.T) {
	npm := npmRepo(t)
	npm.Write("packages/a/package.json", `{"name": "@acme/a", "version": "1.2.0-beta.1"}`+"\n")
	npm.Commit("chore: release a", "packages/a")
	npm.Tag("packages/a/v1.2.0-beta.1")
	npm.Write("packages/b/package.json", `{"name": "@acme/b", "version": "1.1.0", "dependencies": {"@acme/a": "^1.2.0-beta.1"}}`+"\n")
	npm.Commit("feat: use the beta", "packages/b")

	golang := commandRepo(t)
	golang.Tag("libs/a/v0.2.0-beta.1")
	golang.Write("libs/b/go.mod", "module example.com/b\n\ngo 1.22\n\nrequire example.com/a v0.2.0-beta.1\n")
	golang.Commit("feat: use the beta", "libs/b")

	refused(t, npm, []string{"release @acme/a as stable too"}, "--bump", "packages/b=v1.1.1", "--skip", "packages/a")
	refused(t, golang, []string{"release example.com/a as stable too"}, "--bump", "libs/b=v0.2.0", "--skip", "libs/a")

	npm.Tag("packages/a/v1.2.0")
	golang.Tag("libs/a/v0.2.0")
	refused(t, npm, []string{"move the requirement to v1.2.0 in an ordinary change first"}, "--bump", "packages/b=v1.1.1")
	refused(t, golang, []string{"move the requirement to v0.2.0 in an ordinary change first"}, "--bump", "libs/b=v0.2.0")
}

func TestStableAndBetaReleasesThatNeedNoRefusalPass(t *testing.T) {
	for _, bump := range []string{
		"packages/a=v1.2.0-beta.1,packages/b=v1.1.1-beta.1",
		"packages/a=v1.2.0,packages/b=v1.1.1",
	} {
		r := npmRepo(t)
		if got := executeIn(t, r.Path(), "--no-pr", "--yes", "--bump", bump); got.code != 0 {
			t.Errorf("%s: exit %d: %s%s", bump, got.code, got.stdout, got.stderr)
		}
	}
}
