package publish

import (
	"strings"
	"testing"

	"github.com/pedromvgomes/toleo/internal/forge"
	"github.com/pedromvgomes/toleo/internal/git"
	"github.com/pedromvgomes/toleo/internal/github"
	"github.com/pedromvgomes/toleo/internal/github/githubtest"
	"github.com/pedromvgomes/toleo/internal/platform/githubactions"
)

// optedOut is [newFixture] with latest: false on the module at path, and a
// GitHub emulator, reached through the REST forge, for the command to publish to.
func optedOut(t *testing.T, path string) (fixture, *githubtest.Server, forge.Forge, func(args ...string)) {
	t.Helper()
	entry := "  - path: " + path + "\n"
	f := newConfiguredFixture(t, strings.Replace(commandConfig, entry, entry+"    latest: false\n", 1), nil)
	server := githubtest.New(t)
	gh := github.NewREST(github.Repo{Owner: githubtest.Owner, Name: githubtest.Repo}, githubtest.Emulator, server.Client(), server.URL())
	d := f.deps()
	d.Forge = func(string, git.Runner, func(string) string) (forge.Forge, error) { return gh, nil }
	return f, server, gh, func(args ...string) {
		t.Helper()
		if got := execute(t, d, f.repo.Path(), nil, args...); got.code != 0 {
			t.Fatalf("%v = %+v", args, got)
		}
	}
}

// publishing names the runs that make a Release final: one finalizes the draft
// --assets staged, the other creates the Release published.
func publishing(assets string, module ...string) map[string][][]string {
	return map[string][][]string{
		"finalized draft":   {append([]string{"--assets", assets}, module...), append([]string{"--finalize"}, module...)},
		"created published": {append([]string{"--finalize"}, module...)},
	}
}

// libs/a releases before services/b, so the opted-out module is published
// first in one case and last in the other.
var optOuts = map[string]struct{ tag, other string }{
	"libs/a":     {"libs/a/v0.2.0", "services/b/v0.1.1"},
	"services/b": {"services/b/v0.1.1", "libs/a/v0.2.0"},
}

func TestPublishingBothLeavesTheOtherModulesReleaseLatest(t *testing.T) {
	for path, tt := range optOuts {
		for name, run := range publishing(t.TempDir()) {
			t.Run(path+" "+name, func(t *testing.T) {
				f, server, gh, publish := optedOut(t, path)
				f.tag(t, "libs/a/v0.2.0", "services/b/v0.1.1")
				for _, args := range run {
					publish(args...)
				}
				if rel, err := gh.FindRelease(tt.tag); err != nil || !rel.Final {
					t.Errorf("release of %s = %+v, %v", tt.tag, rel, err)
				}
				if got := server.LatestTag(); got != tt.other {
					t.Errorf("latest = %q, want %s", got, tt.other)
				}
			})
		}
	}
}

func TestPublishingAnOptedOutModuleAloneLeavesTheLatestReleaseWhereItIs(t *testing.T) {
	held := map[string]string{"libs/a": "services/b/v0.1.0", "services/b": "libs/a/v0.1.0"}
	for path, tt := range optOuts {
		for name, run := range publishing(t.TempDir(), "--module", path) {
			t.Run(path+" "+name, func(t *testing.T) {
				f, server, gh, publish := optedOut(t, path)
				f.tag(t, "libs/a/v0.2.0", "services/b/v0.1.1")
				if _, err := gh.PublishRelease(held[path], f.merged, held[path], "", forge.Marks{Latest: true}); err != nil {
					t.Fatal(err)
				}
				for _, args := range run {
					publish(args...)
				}
				if rel, err := gh.FindRelease(tt.tag); err != nil || !rel.Final {
					t.Errorf("release of %s = %+v, %v", tt.tag, rel, err)
				}
				if got := server.LatestTag(); got != held[path] {
					t.Errorf("latest = %q, want %s", got, held[path])
				}
			})
		}
	}
}

func TestAnOptedOutVersionStaysTheLatestOfItsModule(t *testing.T) {
	f, _, _, _ := optedOut(t, "libs/a")
	// A ship workflow of contract 2 refuses every version that is not latest.
	f.ship(githubactions.ShipPath, "# toleo-scaffold-contract: 2\n")
	pending := planOfRun(t, f).Pending
	if len(pending) != 2 || pending[0].Path != "libs/a" || !pending[0].Latest {
		t.Errorf("pending = %+v, want libs/a reported latest", pending)
	}
}
