package graphcmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	cli "go.vipengele.org/cli/core"
	"go.vipengele.org/cli/spec"
)

var update = flag.Bool("update", false, "rewrite the golden files")

// threeLevels is a repository whose modules sit at levels 0, 1 and 2. b
// requires a and bumps on it; c requires a and b but bumps on b only; a
// requirement outside the workspace is not an edge.
var threeLevels = map[string]string{
	".toleo.yaml": `version: 1
modules:
  - path: libs/a
    language: go
    tag_prefix: libs/a/
  - path: libs/b
    language: go
    tag_prefix: libs/b/
    bump_on: [libs/a]
  - path: libs/c
    language: go
    bump_on: [libs/b]
`,
	"libs/a/go.mod": "module example.com/a\n\ngo 1.22\n",
	"libs/b/go.mod": "module example.com/b\n\ngo 1.24.1\n\nrequire example.com/a v0.1.0\n",
	"libs/c/go.mod": "module example.com/c\n\nrequire (\n\texample.com/a v0.1.0\n\texample.com/b v0.2.0\n\texample.com/other v1.0.0\n)\n",
}

type result struct {
	code           int
	stdout, stderr string
}

func newRepo(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		p := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func execute(t *testing.T, env *spec.Env, args ...string) result {
	t.Helper()
	var stdout, stderr bytes.Buffer
	if env.Stdout == nil {
		env.Stdout = &stdout
	}
	env.Stderr = &stderr
	env.Terminal = func(spec.Stream) bool { return false }
	app := cli.New(spec.Identity{Name: "toleo", Owner: "toleo", Repo: "toleo", EnvPrefix: "TOLEO", DirName: "toleo"})
	app.Add(Command())
	code := app.ExecuteArgs(env, append([]string{Name}, args...))
	return result{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

func runGraph(t *testing.T, files map[string]string, args ...string) result {
	t.Helper()
	return execute(t, &spec.Env{WorkDir: newRepo(t, files)}, args...)
}

func golden(t *testing.T, name, got string) {
	t.Helper()
	p := filepath.Join("testdata", name)
	if *update {
		if err := os.WriteFile(p, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Errorf("output differs from %s:\n%s", p, got)
	}
}

func TestHumanOutputListsLevelsWithTheirDependencies(t *testing.T) {
	r := runGraph(t, threeLevels)
	if r.code != 0 {
		t.Fatalf("exit %d, stderr %q", r.code, r.stderr)
	}
	golden(t, "three_levels.txt", r.stdout)
}

func TestJSONOutputMatchesTheSchema(t *testing.T) {
	r := runGraph(t, threeLevels, "--json")
	if r.code != 0 {
		t.Fatalf("exit %d, stderr %q", r.code, r.stderr)
	}
	golden(t, "three_levels.json", r.stdout)
}

func TestEmptyWorkspacePrintsNothingAndEmptyLists(t *testing.T) {
	files := map[string]string{".toleo.yaml": "version: 1\nmodules: []\n"}
	if r := runGraph(t, files); r.code != 0 || r.stdout != "" {
		t.Errorf("human: exit %d, stdout %q", r.code, r.stdout)
	}
	r := runGraph(t, files, "--json")
	if r.code != 0 || !strings.Contains(r.stdout, `"modules": []`) || !strings.Contains(r.stdout, `"levels": []`) {
		t.Errorf("json: exit %d, stdout %q", r.code, r.stdout)
	}
}

func TestErrorsExitNonZeroWithTheirCodes(t *testing.T) {
	cycle := map[string]string{
		".toleo.yaml": "version: 1\nmodules:\n  - path: a\n    language: go\n  - path: b\n    language: go\n",
		"a/go.mod":    "module example.com/a\n\nrequire example.com/b v0.1.0\n",
		"b/go.mod":    "module example.com/b\n\nrequire example.com/a v0.1.0\n",
	}
	badBump := map[string]string{
		".toleo.yaml": "version: 1\nmodules:\n  - path: a\n    language: go\n    bump_on: [b]\n  - path: b\n    language: go\n",
		"a/go.mod":    "module example.com/a\n",
		"b/go.mod":    "module example.com/b\n",
	}
	tests := []struct {
		name  string
		files map[string]string
		code  string
		text  string
	}{
		{"missing configuration", map[string]string{"README.md": "x"}, CodeConfig, ".toleo.yaml"},
		{"invalid configuration", map[string]string{".toleo.yaml": "version: 2\n"}, CodeConfig, "version"},
		{"missing go.mod", map[string]string{".toleo.yaml": "version: 1\nmodules:\n  - path: a\n    language: go\n"}, CodeWorkspace, "a/go.mod"},
		{"bump_on that is not a dependency", badBump, CodeWorkspace, "bump_on b"},
		{"dependency cycle", cycle, CodeWorkspace, "dependency cycle"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := runGraph(t, tt.files)
			if r.code != 1 || r.stdout != "" || !strings.Contains(r.stderr, tt.text) {
				t.Errorf("human: exit %d, stdout %q, stderr %q", r.code, r.stdout, r.stderr)
			}
			r = runGraph(t, tt.files, "--json")
			if r.code != 1 || !strings.Contains(r.stdout, `"code": "`+tt.code+`"`) || !strings.Contains(r.stdout, tt.text) {
				t.Errorf("json: exit %d, stdout %q", r.code, r.stdout)
			}
		})
	}
}

type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, errors.New("stdout closed") }

func TestPrintFailureFailsTheRun(t *testing.T) {
	for _, args := range [][]string{nil, {"--json"}} {
		r := execute(t, &spec.Env{WorkDir: newRepo(t, threeLevels), Stdout: failWriter{}}, args...)
		if r.code != 1 || !strings.Contains(r.stderr, "stdout closed") {
			t.Errorf("args %v: exit %d, stderr %q", args, r.code, r.stderr)
		}
	}
}

func TestEmptyWorkDirIsTheProcessWorkingDirectory(t *testing.T) {
	dir := newRepo(t, threeLevels)
	t.Chdir(dir)
	r := execute(t, &spec.Env{})
	if r.code != 0 || !strings.Contains(r.stdout, "level 2") {
		t.Errorf("exit %d, stdout %q, stderr %q", r.code, r.stdout, r.stderr)
	}
}

func TestGenericModuleSitsAtLevelZeroWithNoRequirements(t *testing.T) {
	files := map[string]string{
		".toleo.yaml":   "version: 1\nmodules:\n  - path: a\n    language: go\n  - path: docs\n    language: generic\n",
		"a/go.mod":      "module example.com/a\n\ngo 1.22\n",
		"docs/index.md": "hi\n",
	}
	r := runGraph(t, files, "--json")
	if r.code != 0 {
		t.Fatalf("exit %d, stderr %q", r.code, r.stderr)
	}
	var env struct {
		Data Result `json:"data"`
	}
	if err := json.Unmarshal([]byte(r.stdout), &env); err != nil {
		t.Fatal(err)
	}
	var docs Module
	for _, m := range env.Data.Modules {
		if m.Path == "docs" {
			docs = m
		}
	}
	if docs.Language != "generic" || docs.Distribution != "tag" || docs.Module != "docs" ||
		docs.Level != 0 || len(docs.Requires) != 0 || docs.Go != "" {
		t.Errorf("docs = %+v, want a generic, tag-distributed module at level 0 with no requirements", docs)
	}
	if !strings.Contains(r.stdout, `"language": "generic"`) || !strings.Contains(r.stdout, `"distribution": "tag"`) {
		t.Errorf("stdout lacks the language and distribution:\n%s", r.stdout)
	}
}

func TestTypeScriptPackagesShowTheirDistributionAndExactRequirements(t *testing.T) {
	files := map[string]string{
		".toleo.yaml": "version: 1\nmodules:\n  - path: packages/a\n    language: typescript\n  - path: packages/b\n    language: typescript\n" +
			"  - path: packages/c\n    language: typescript\n    distribution: assets\n",
		"package.json":            `{"name":"root","private":true,"workspaces":["packages/*"]}`,
		"pnpm-lock.yaml":          "",
		"packages/a/package.json": `{"name":"@acme/a","version":"1.2.0"}`,
		"packages/b/package.json": `{"name":"@acme/b","private":true,"dependencies":{"@acme/a":"1.2.0"}}`,
		"packages/c/package.json": `{"name":"@acme/c","dependencies":{"@acme/a":"^1.2.0"}}`,
	}
	r := runGraph(t, files, "--json")
	if r.code != 0 {
		t.Fatalf("exit %d, stderr %q", r.code, r.stderr)
	}
	var env struct {
		Data Result `json:"data"`
	}
	if err := json.Unmarshal([]byte(r.stdout), &env); err != nil {
		t.Fatal(err)
	}
	got := map[string]Module{}
	for _, m := range env.Data.Modules {
		got[m.Path] = m
	}
	a, b, c := got["packages/a"], got["packages/b"], got["packages/c"]
	if a.Module != "@acme/a" || a.Language != "typescript" || a.Distribution != "registry" || a.Level != 0 || a.Go != "" {
		t.Errorf("a = %+v, want a registry package at level 0", a)
	}
	if b.Distribution != "tag" || b.Level != 1 || len(b.Requires) != 1 || b.Requires[0].Path != "packages/a" || b.Requires[0].Version != "v1.2.0" {
		t.Errorf("b = %+v, want a private, tag-distributed package requiring packages/a v1.2.0", b)
	}
	if c.Distribution != "assets" || c.Level != 1 || len(c.Requires) != 1 || c.Requires[0].Version != "^1.2.0" {
		t.Errorf("c = %+v, want an assets package requiring packages/a by its range", c)
	}
}
