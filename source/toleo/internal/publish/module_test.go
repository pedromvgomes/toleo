package publish

import (
	"strings"
	"testing"

	"github.com/pedromvgomes/toleo/internal/planfile"
)

func TestPublishAssetsForTheModuleWithNoRequirementTagsOnlyIt(t *testing.T) {
	f := newFixture(t, nil)
	got := f.run(t, "--assets", writeAssets(t, fixtureAssets), "--module", "libs/a", "--json")
	if got.code != 0 {
		t.Fatalf("run = %+v", got)
	}
	if at := f.remoteTag("libs/a/v0.2.0"); at != f.merged {
		t.Errorf("libs/a/v0.2.0 on origin is at %q, want %s", at, f.merged)
	}
	if at := f.remoteTag("services/b/v0.1.1"); at != "" {
		t.Errorf("services/b/v0.1.1 on origin is at %q, want no tag", at)
	}
	if tags := f.repo.Run("tag", "-l"); tags != "libs/a/v0.1.0\nlibs/a/v0.2.0\nservices/b/v0.1.0" {
		t.Errorf("tags = %q, want only libs/a/v0.2.0 added", tags)
	}
	if rels := f.gh.Releases(); len(rels) != 1 || rels[0].Tag != "libs/a/v0.2.0" || rels[0].Final {
		t.Errorf("releases = %+v, want the one draft of libs/a/v0.2.0", rels)
	}
	if data, ok := f.gh.Asset("libs/a/v0.2.0", "checksums.txt"); !ok || string(data) != "abc  a.tar.gz\n" {
		t.Errorf("checksums.txt = %q, %v", data, ok)
	}
}

func TestPublishAssetsForADependentOnceItsRequirementIsTagged(t *testing.T) {
	f := newFixture(t, nil)
	if got := f.run(t, "--assets", writeAssets(t, fixtureAssets), "--module", "libs/a"); got.code != 0 {
		t.Fatalf("--module libs/a = %+v", got)
	}
	if got := f.run(t, "--assets", writeAssets(t, nil), "--module", "./services/b/"); got.code != 0 {
		t.Fatalf("--module ./services/b/ = %+v", got)
	}
	if at := f.remoteTag("services/b/v0.1.1"); at != f.merged {
		t.Errorf("services/b/v0.1.1 on origin is at %q, want %s", at, f.merged)
	}
	if len(f.gh.Releases()) != 2 {
		t.Errorf("releases = %+v, want both drafts", f.gh.Releases())
	}
}

func TestPublishFinalizeForOneModulePublishesOnlyIt(t *testing.T) {
	f := newFixture(t, nil)
	if got := f.run(t, "--assets", writeAssets(t, fixtureAssets)); got.code != 0 {
		t.Fatalf("--assets = %+v", got)
	}
	got := f.run(t, "--finalize", "--module", "services/b", "--json")
	if got.code != 0 {
		t.Fatalf("--finalize = %+v", got)
	}
	for _, rel := range f.gh.Releases() {
		if rel.Final != (rel.Tag == "services/b/v0.1.1") {
			t.Errorf("release %s Final = %v, want only services/b/v0.1.1 published", rel.Tag, rel.Final)
		}
	}
	if got := f.run(t, "--finalize", "--module", "libs/a"); got.code != 0 {
		t.Fatalf("--finalize libs/a = %+v", got)
	}
	for _, rel := range f.gh.Releases() {
		if !rel.Final {
			t.Errorf("release %s is a draft, want it published", rel.Tag)
		}
	}
}

func TestPublishModuleRefusesWhileARequirementHasNoTag(t *testing.T) {
	for _, args := range [][]string{
		{"--assets", "dist"},
		{"--finalize"},
		{"--assets", "dist", "--dry-run"},
		{"--finalize", "--dry-run"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			f := newFixture(t, nil)
			got := f.run(t, append(args, "--module", "services/b", "--json")...)
			if got.code == 0 || !strings.Contains(got.stdout, `"code": "requirement-untagged"`) || !strings.Contains(got.stdout, "libs/a/v0.2.0") {
				t.Errorf("run = %+v, want the requirement-untagged refusal naming libs/a/v0.2.0", got)
			}
			if tags := f.repo.Run("tag", "-l"); tags != "libs/a/v0.1.0\nservices/b/v0.1.0" || len(f.gh.Calls()) != 0 {
				t.Errorf("tags = %q, GitHub calls %+v; want nothing done", tags, f.gh.Calls())
			}
		})
	}
}

func TestPublishModuleThatIsNotPlannedHasNothingToDo(t *testing.T) {
	f := newFixture(t, func(p *planfile.File) { p.Releases = p.Releases[:1] })
	for _, args := range [][]string{{"--assets", writeAssets(t, nil)}, {"--finalize"}} {
		got := f.run(t, append(args, "--module", "services/b")...)
		if got.code != 0 || got.stdout != "nothing to release\n" {
			t.Errorf("%v = %+v, want nothing to release", args, got)
		}
	}
	if tags := f.repo.Run("tag", "-l"); tags != "libs/a/v0.1.0\nservices/b/v0.1.0" || len(f.gh.Calls()) != 0 {
		t.Errorf("tags = %q, GitHub calls %+v; want nothing done", tags, f.gh.Calls())
	}
}

func TestPublishModuleThatIsNotInTheWorkspaceIsAUsageError(t *testing.T) {
	f := newFixture(t, nil)
	got := f.run(t, "--finalize", "--module", "libs/zzz", "--json")
	if got.code == 0 || !strings.Contains(got.stdout, `"code": "usage"`) || !strings.Contains(got.stdout, "libs/zzz, which is not a module of the workspace") {
		t.Errorf("run = %+v, want the usage error", got)
	}
}

func TestPublishModuleWithoutAPlanHasNothingToDo(t *testing.T) {
	r := newFixture(t, nil)
	r.repo.Run("rm", "-q", planfile.FileName)
	r.repo.Run("commit", "-q", "-m", "chore: drop the plan")
	got := r.run(t, "--finalize", "--module", "libs/a")
	if got.code != 0 || got.stdout != "nothing to release\n" {
		t.Errorf("run = %+v, want nothing to release", got)
	}
}

func TestPublishModuleUsageErrors(t *testing.T) {
	tests := map[string][]string{
		"--module needs --assets or --finalize":   {"--module", "libs/a"},
		"--module needs --assets or --finalize ":  {"--plan", "--module", "libs/a"},
		"--module needs --assets or --finalize  ": {"--verify-only", "--tags", "libs/a/v0.2.0", "--module", "libs/a"},
		"--module and --tags exclude each other":  {"--finalize", "--tags", "libs/a/v0.2.0", "--module", "libs/a"},
	}
	for name, args := range tests {
		want := strings.TrimSpace(name)
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, nil)
			got := f.run(t, append(args, "--json")...)
			if got.code == 0 || !strings.Contains(got.stdout, `"code": "usage"`) || !strings.Contains(got.stdout, want) {
				t.Errorf("run = %+v, want the usage error %q", got, want)
			}
			if tags := f.repo.Run("tag", "-l"); tags != "libs/a/v0.1.0\nservices/b/v0.1.0" || len(f.gh.Calls()) != 0 {
				t.Errorf("tags = %q, GitHub calls %+v; want nothing done", tags, f.gh.Calls())
			}
		})
	}
}
