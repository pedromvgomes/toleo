package app

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// newPipelineRepo returns a git repository of one Go module whose origin is o/r and whose pipeline
// "toleo repo sync" has rendered.
func newPipelineRepo(t *testing.T, d Deps) string {
	t.Helper()
	dir := t.TempDir()
	files := map[string]string{
		".toleo.yaml": "version: 1\nmodules:\n  - path: .\n    language: go\n",
		"go.mod":      "module example.com/m\n\ngo 1.26\n",
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"init", "-q"}, {"remote", "add", "origin", "https://github.com/o/r.git"}} {
		if out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	if got := runIn(t, d, dir, "repo", "sync"); got.code != 0 {
		t.Fatalf("sync exit code = %d, stderr %q", got.code, got.stderr)
	}
	return dir
}

func TestCheckReleaseFindsNoDriftInASyncedPipeline(t *testing.T) {
	d := testDeps(t, newServer(t))
	dir := newPipelineRepo(t, d)
	if got := runIn(t, d, dir, "check", "--release"); strings.Contains(got.stdout, IDPipelineDrift) || !strings.Contains(got.stdout, "[plan-invalid]") {
		// The repository has no release plan, so the release checks that do run fail on that alone.
		t.Errorf("exit code = %d, stdout %q, stderr %q", got.code, got.stdout, got.stderr)
	}
}

func TestCheckReleaseReportsADriftedMissingOrOutdatedPipelineFile(t *testing.T) {
	d := testDeps(t, newServer(t))
	dir := newPipelineRepo(t, d)
	workflows := filepath.Join(dir, ".github", "workflows")
	if err := os.WriteFile(filepath.Join(workflows, "toleo.yml"), []byte("# edited\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(workflows, "toleo-ship.yml")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(workflows, "toleo-build.yml"), []byte("name: mine\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := runIn(t, d, dir, "check", "--release")
	if got.code != 1 {
		t.Fatalf("exit code = %d, stdout %q, stderr %q", got.code, got.stdout, got.stderr)
	}
	for _, want := range []string{
		"[" + IDPipelineDrift + "] .github/workflows/toleo.yml differs from what .toleo.yaml renders: run `toleo repo sync`",
		"[" + IDPipelineDrift + "] .github/workflows/toleo-ship.yml is missing: run `toleo repo sync`",
		"[" + IDPipelineDrift + "] scaffold .github/workflows/toleo-build.yml names scaffold contract none",
	} {
		if !strings.Contains(got.stdout, want) {
			t.Errorf("stdout lacks %q:\n%s", want, got.stdout)
		}
	}
}

func TestCheckRunsThePipelineDriftOnlyOnTheReleaseBranch(t *testing.T) {
	d := testDeps(t, newServer(t))
	dir := newPipelineRepo(t, d)
	if err := os.WriteFile(filepath.Join(dir, ".github", "workflows", "toleo.yml"), []byte("# edited\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := runIn(t, d, dir, "check"); got.code != 0 || strings.Contains(got.stdout, IDPipelineDrift) {
		t.Errorf("off the release branch: exit code = %d, stdout %q", got.code, got.stdout)
	}
	if out, err := exec.Command("git", "-C", dir, "checkout", "-q", "-b", "toleo/release").CombinedOutput(); err != nil {
		t.Fatalf("git checkout: %v\n%s", err, out)
	}
	if got := runIn(t, d, dir, "check"); got.code != 1 || !strings.Contains(got.stdout, "["+IDPipelineDrift+"]") {
		t.Errorf("on the release branch: exit code = %d, stdout %q", got.code, got.stdout)
	}
}

func TestAManifestThatCannotBeLoadedIsAnErrorNotDrift(t *testing.T) {
	d := testDeps(t, newServer(t))
	dir := newPipelineRepo(t, d)
	if err := os.Remove(filepath.Join(dir, "go.mod")); err != nil {
		t.Fatal(err)
	}
	got := runIn(t, d, dir, "check", "--release", "--json")
	if got.code != 1 || !strings.Contains(got.stdout, `"code": "workspace"`) || strings.Contains(got.stdout, IDPipelineDrift) {
		t.Errorf("exit code = %d, stdout %q", got.code, got.stdout)
	}
}

func TestAPipelineThatCannotBeRenderedIsAnErrorNotDrift(t *testing.T) {
	d := testDeps(t, newServer(t))
	dir := newPipelineRepo(t, d)
	for name, content := range map[string]string{
		".toleo.yaml": "version: 1\nmodules:\n  - path: a/b\n    language: go\n  - path: a-b\n    language: go\n",
		"a/b/go.mod":  "module example.com/ab1\n\ngo 1.26\n",
		"a-b/go.mod":  "module example.com/ab2\n\ngo 1.26\n",
	} {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got := runIn(t, d, dir, "check", "--release", "--json")
	if got.code != 1 || !strings.Contains(got.stdout, `"code": "check"`) || !strings.Contains(got.stdout, IDPipelineDrift+": ") || !strings.Contains(got.stdout, `\"a-b\"`) {
		t.Errorf("exit code = %d, stdout %q", got.code, got.stdout)
	}
}
