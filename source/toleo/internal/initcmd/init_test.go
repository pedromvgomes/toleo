package initcmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"

	cli "go.vipengele.org/cli/core"
	"go.vipengele.org/cli/spec"

	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/git"
	"github.com/pedromvgomes/toleo/internal/git/gittest"
	"github.com/pedromvgomes/toleo/internal/language/languagetest"
	"github.com/pedromvgomes/toleo/internal/output"
	"github.com/pedromvgomes/toleo/internal/workspace"
)

const (
	modA = "module example.com/a\n\ngo 1.22\n"
	modB = "module example.com/b\n\ngo 1.24.1\n\nrequire example.com/a v0.1.0\n"
)

const wantConfig = `# toleo configuration: the modules of this repository that toleo
# versions, releases and tags. Each module takes the defaults unless its entry
# says otherwise. Written by "toleo init", which never rewrites it.
version: 1
modules:
  - path: libs/a
    language: go
  - path: libs/b
    language: go
`

const wantWork = `// Written by "toleo init" from .toleo.yaml. Run it again rather than
// editing this file: every run rewrites it.

go 1.24.1

use (
	./libs/a
	./libs/b
)
`

const gitignoreBlock = "# Go workspace files, written by toleo init\n/go.work\n/go.work.sum\n"

// newRepo returns a temporary directory holding files, keyed by
// slash-separated path.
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

// twoModules is a repository with two modules and no configuration.
func twoModules() map[string]string {
	return map[string]string{"libs/a/go.mod": modA, "libs/b/go.mod": modB}
}

// snapshot returns the content of every file under dir, keyed by
// slash-separated path.
func snapshot(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		out[filepath.ToSlash(rel)] = string(data)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

type result struct {
	code   int
	stdout string
	stderr string
}

// runInit executes "init" with args in dir, through an App holding only the
// command.
func runInit(t *testing.T, dir string, args ...string) result {
	t.Helper()
	return execute(t, &spec.Env{WorkDir: dir}, args...)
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
	app.Add(Command(git.RunGit))
	code := app.ExecuteArgs(env, append([]string{Name}, args...))
	return result{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

func TestInitWritesConfigWorkFileAndGitignore(t *testing.T) {
	files := twoModules()
	files[".gitignore"] = "*.out"
	dir := newRepo(t, files)
	r := runInit(t, dir)
	if r.code != 0 {
		t.Fatalf("exit %d: %s", r.code, r.stderr)
	}
	got := snapshot(t, dir)
	want := map[string]string{
		"libs/a/go.mod": modA,
		"libs/b/go.mod": modB,
		config.FileName: wantConfig,
		WorkFileName:    wantWork,
		GitignoreName:   "*.out\n\n" + gitignoreBlock,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("files =\n%v\nwant\n%v", got, want)
	}
	wantOut := "created .toleo.yaml\ncreated go.work\nupdated .gitignore\n"
	if r.stdout != wantOut {
		t.Errorf("stdout = %q, want %q", r.stdout, wantOut)
	}
}

func TestSecondRunChangesNoFile(t *testing.T) {
	dir := newRepo(t, twoModules())
	if r := runInit(t, dir); r.code != 0 {
		t.Fatalf("first run: exit %d: %s", r.code, r.stderr)
	}
	before := snapshot(t, dir)
	r := runInit(t, dir)
	if r.code != 0 || r.stdout != "everything is up to date\n" {
		t.Fatalf("second run: exit %d, stdout %q, stderr %q", r.code, r.stdout, r.stderr)
	}
	if after := snapshot(t, dir); !reflect.DeepEqual(after, before) {
		t.Errorf("second run changed files:\n%v\nwas\n%v", after, before)
	}
}

func TestExistingConfigIsNeverModified(t *testing.T) {
	cfg := "# hand-written\nversion: 1\nmodules:\n  - path: libs/b\n    language: go\n    float_major: true\n  - path: libs/a\n    language: go\n"
	files := twoModules()
	files["tools/go.mod"] = "module example.com/tools\n\ngo 1.30\n"
	files[config.FileName] = cfg
	files[GitignoreName] = "/go.work\ngo.work.sum\n"
	files[WorkFileName] = "go 1.20\n"
	dir := newRepo(t, files)
	r := runInit(t, dir)
	if r.code != 0 {
		t.Fatalf("exit %d: %s", r.code, r.stderr)
	}
	got := snapshot(t, dir)
	if got[config.FileName] != cfg {
		t.Errorf("config = %q, want it unchanged", got[config.FileName])
	}
	if got[GitignoreName] != files[GitignoreName] {
		t.Errorf(".gitignore = %q, want it unchanged", got[GitignoreName])
	}
	if got[WorkFileName] != wantWork {
		t.Errorf("go.work = %q, want %q", got[WorkFileName], wantWork)
	}
	if r.stdout != "updated go.work\n" {
		t.Errorf("stdout = %q", r.stdout)
	}
}

func TestDryRunWritesNothingAndListsTheWrites(t *testing.T) {
	dir := newRepo(t, twoModules())
	before := snapshot(t, dir)
	r := runInit(t, dir, "--dry-run")
	if r.code != 0 {
		t.Fatalf("exit %d: %s", r.code, r.stderr)
	}
	if after := snapshot(t, dir); !reflect.DeepEqual(after, before) {
		t.Errorf("dry run wrote files: %v", after)
	}
	want := "would create .toleo.yaml\nwould create go.work\nwould create .gitignore\n"
	if r.stdout != want {
		t.Errorf("stdout = %q, want %q", r.stdout, want)
	}
}

func TestCheckFailsOnAStaleWorkFileAndPassesWhenCurrent(t *testing.T) {
	dir := newRepo(t, twoModules())
	if r := runInit(t, dir); r.code != 0 {
		t.Fatalf("init: exit %d: %s", r.code, r.stderr)
	}
	if r := runInit(t, dir, "--check"); r.code != 0 || r.stdout != "everything is up to date\n" {
		t.Fatalf("current: exit %d, stdout %q, stderr %q", r.code, r.stdout, r.stderr)
	}
	stale := filepath.Join(dir, WorkFileName)
	if err := os.WriteFile(stale, []byte("go 1.20\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	r := runInit(t, dir, "--check")
	if r.code == 0 {
		t.Fatal("stale go.work: exit 0")
	}
	if r.stdout != "would update go.work\n" || !strings.Contains(r.stderr, "out of date: go.work") {
		t.Errorf("stdout %q, stderr %q", r.stdout, r.stderr)
	}
	if data, _ := os.ReadFile(stale); string(data) != "go 1.20\n" {
		t.Errorf("--check wrote go.work: %q", data)
	}
}

func TestCheckAndDryRunAreExclusive(t *testing.T) {
	if r := runInit(t, newRepo(t, twoModules()), "--check", "--dry-run"); r.code != 2 {
		t.Errorf("exit %d, want 2: %s", r.code, r.stderr)
	}
}

func TestGoDirectiveIsTheHighestAmongModules(t *testing.T) {
	tests := []struct {
		name string
		mods map[string]string
		want string
	}{
		{
			name: "highest patch release",
			mods: map[string]string{
				"a/go.mod": "module example.com/a\n\ngo 1.21.10\n",
				"b/go.mod": "module example.com/b\n\ngo 1.21.9\n",
				"c/go.mod": "module example.com/c\n",
			},
			want: "go 1.21.10\n",
		},
		{
			name: "a module without a directive",
			mods: map[string]string{"c/go.mod": "module example.com/c\n"},
			want: "",
		},
		{
			name: "language version below its release",
			mods: map[string]string{
				"a/go.mod": "module example.com/a\n\ngo 1.23\n",
				"b/go.mod": "module example.com/b\n\ngo 1.23.0\n",
			},
			want: "go 1.23.0\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := newRepo(t, tt.mods)
			if r := runInit(t, dir); r.code != 0 {
				t.Fatalf("exit %d: %s", r.code, r.stderr)
			}
			work := snapshot(t, dir)[WorkFileName]
			var got string
			for _, l := range strings.SplitAfter(work, "\n") {
				if strings.HasPrefix(l, "go ") {
					got = l
				}
			}
			if got != tt.want {
				t.Errorf("go directive %q, want %q in\n%s", got, tt.want, work)
			}
		})
	}
}

func TestRootModuleIsUsedAsDot(t *testing.T) {
	dir := newRepo(t, map[string]string{"go.mod": modA, "sub/go.mod": modB})
	if r := runInit(t, dir); r.code != 0 {
		t.Fatalf("exit %d: %s", r.code, r.stderr)
	}
	got := snapshot(t, dir)
	if !strings.Contains(got[WorkFileName], "use (\n\t.\n\t./sub\n)\n") {
		t.Errorf("go.work =\n%s", got[WorkFileName])
	}
	if !strings.Contains(got[config.FileName], "  - path: .\n    language: go\n  - path: sub\n    language: go\n") {
		t.Errorf("config =\n%s", got[config.FileName])
	}
}

func TestHintOnlyWhenToolkitLacksTheStack(t *testing.T) {
	hint := "hint: add " + StackEntry + " to the stacks of " + ToolkitName + " to teach agents to release with toleo\n"
	tests := []struct {
		name    string
		toolkit *string
		want    bool
	}{
		{name: "no manifest"},
		{name: "manifest without the stack", toolkit: ptr("stacks:\n  - github.com/other/stack.git/stacks/x.yaml\n"), want: true},
		{name: "manifest with the stack", toolkit: ptr("stacks:\n  - " + StackEntry + "@main\n")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			files := twoModules()
			if tt.toolkit != nil {
				files[ToolkitName] = *tt.toolkit
			}
			dir := newRepo(t, files)
			r := runInit(t, dir)
			if r.code != 0 {
				t.Fatalf("exit %d: %s", r.code, r.stderr)
			}
			if got := strings.HasSuffix(r.stdout, hint); got != tt.want {
				t.Errorf("hint printed = %t, want %t: %q", got, tt.want, r.stdout)
			}
			if tt.toolkit != nil && snapshot(t, dir)[ToolkitName] != *tt.toolkit {
				t.Error("the manifest changed")
			}
		})
	}
}

func ptr(s string) *string { return &s }

func TestJSONEnvelopeListsTheActions(t *testing.T) {
	files := twoModules()
	files[ToolkitName] = "stacks: []\n"
	dir := newRepo(t, files)
	r := runInit(t, dir, "--json")
	if r.code != 0 {
		t.Fatalf("exit %d: %s", r.code, r.stderr)
	}
	var env struct {
		Schema  int    `json:"schema"`
		Command string `json:"command"`
		Data    Result `json:"data"`
	}
	if err := json.Unmarshal([]byte(r.stdout), &env); err != nil {
		t.Fatalf("stdout is not an envelope: %v\n%s", err, r.stdout)
	}
	want := Result{
		Mode: ModeApply,
		Actions: []Action{
			{File: config.FileName, Change: ChangeCreate},
			{File: WorkFileName, Change: ChangeCreate},
			{File: GitignoreName, Change: ChangeCreate},
		},
		Hint: "add " + StackEntry + " to the stacks of " + ToolkitName + " to teach agents to release with toleo",
	}
	if env.Schema != output.SchemaVersion || env.Command != Name || !reflect.DeepEqual(env.Data, want) {
		t.Errorf("envelope = %+v, want data %+v", env, want)
	}

	r = runInit(t, dir, "--json")
	if !strings.Contains(r.stdout, `"actions": []`) || !strings.Contains(r.stdout, `"mode": "apply"`) {
		t.Errorf("up-to-date envelope = %s", r.stdout)
	}
}

func TestJSONDryRunKeepsTheEnvelopeAloneOnStdout(t *testing.T) {
	r := runInit(t, newRepo(t, twoModules()), "--json", "--dry-run")
	if r.code != 0 {
		t.Fatalf("exit %d: %s", r.code, r.stderr)
	}
	if !strings.Contains(r.stdout, `"mode": "dry-run"`) || r.stderr != "would create .toleo.yaml\nwould create go.work\nwould create .gitignore\n" {
		t.Errorf("stdout %q, stderr %q", r.stdout, r.stderr)
	}
}

func TestJSONCheckFailsWithTheEnvelopeAlone(t *testing.T) {
	r := runInit(t, newRepo(t, twoModules()), "--json", "--check")
	if r.code != 1 {
		t.Fatalf("exit %d, want 1", r.code)
	}
	if !strings.Contains(r.stdout, `"mode": "check"`) || strings.Count(r.stdout, `"file"`) != 3 {
		t.Errorf("stdout %q", r.stdout)
	}
	if r.stderr != "would create .toleo.yaml\nwould create go.work\nwould create .gitignore\n" {
		t.Errorf("stderr %q", r.stderr)
	}
}

func TestErrorsSurfaceAsTheyAre(t *testing.T) {
	tests := []struct {
		name  string
		files map[string]string
		want  string
	}{
		{
			name:  "invalid configuration",
			files: map[string]string{config.FileName: "version: 2\n"},
			want:  ".toleo.yaml:1: version: must be 1",
		},
		{
			name:  "listed module without go.mod",
			files: map[string]string{config.FileName: "version: 1\nmodules:\n  - path: gone\n    language: go\n"},
			want:  "module gone: gone/go.mod not found",
		},
		{
			name:  "no module to configure",
			files: map[string]string{"README.md": "x"},
			want:  "no go.mod or workspace package found in the repository",
		},
		{
			name:  "scanned directory the configuration rejects",
			files: map[string]string{`a\b/go.mod`: modA},
			want:  `invalid path "a\\b"`,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := runInit(t, newRepo(t, tt.files))
			if r.code != 1 || !strings.Contains(r.stderr, tt.want) {
				t.Errorf("exit %d, stderr %q, want %q", r.code, r.stderr, tt.want)
			}
		})
	}
}

func TestJSONErrorCarriesItsCode(t *testing.T) {
	r := runInit(t, newRepo(t, map[string]string{"README.md": "x"}), "--json")
	if r.code != 1 || !strings.Contains(r.stdout, `"code": "`+CodeNoModules+`"`) {
		t.Errorf("exit %d, stdout %q", r.code, r.stdout)
	}
}

type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, errors.New("stdout closed") }

func TestPrintFailureFailsTheRun(t *testing.T) {
	r := execute(t, &spec.Env{WorkDir: newRepo(t, twoModules()), Stdout: failWriter{}})
	if r.code != 1 || !strings.Contains(r.stderr, "stdout closed") {
		t.Errorf("exit %d, stderr %q", r.code, r.stderr)
	}
}

func TestDirFSOfEmptyRootIsTheWorkingDirectory(t *testing.T) {
	dir := newRepo(t, map[string]string{"x": "y"})
	t.Chdir(dir)
	fsys := DirFS("")
	if data, err := fs.ReadFile(fsys, "x"); err != nil || string(data) != "y" {
		t.Fatalf("read = %q, %v", data, err)
	}
	if err := fsys.WriteFile("z", []byte("w")); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "z")); string(data) != "w" {
		t.Errorf("z = %q", data)
	}
}

func TestDirFSWriteFileModes(t *testing.T) {
	dir := newRepo(t, map[string]string{"old": "x"})
	if err := os.Chmod(filepath.Join(dir, "old"), 0o640); err != nil {
		t.Fatal(err)
	}
	fsys := DirFS(dir)
	for _, name := range []string{"old", "new"} {
		if err := fsys.WriteFile(name, []byte("w")); err != nil {
			t.Fatal(err)
		}
	}
	for name, want := range map[string]os.FileMode{"old": 0o640, "new": 0o600} {
		info, err := os.Stat(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != want {
			t.Errorf("%s mode = %v, want %v", name, got, want)
		}
	}
}

func TestReadOptionalReportsAbsenceOnReadError(t *testing.T) {
	fsys := faultFS{FS: DirFS(newRepo(t, nil)), failRead: "f"}
	data, exists, err := readOptional(fsys, "f")
	if !errors.Is(err, errFault) || exists || data != nil {
		t.Errorf("readOptional = %q, %v, %v", data, exists, err)
	}
}

func TestWorkFileKeepsTheFirstOfEquallyRankedVersions(t *testing.T) {
	ws := &workspace.Workspace{Modules: []*workspace.Module{
		{Dir: "a", GoVersion: "first"},
		{Dir: "b", GoVersion: "second"},
	}}
	_, err := workFile(ws)
	if err == nil || !strings.Contains(err.Error(), "first") {
		t.Errorf("err = %v, want the first version", err)
	}
}

// faultFS is an [FS] whose reads of failRead and writes of failWrite fail.
type faultFS struct {
	FS
	failRead  string
	failWrite string
}

var errFault = errors.New("injected fault")

func (f faultFS) Open(name string) (fs.File, error) {
	if name == f.failRead {
		return nil, errFault
	}
	return f.FS.Open(name)
}

func (f faultFS) WriteFile(name string, data []byte) error {
	if name == f.failWrite {
		return errFault
	}
	return f.FS.WriteFile(name, data)
}

func TestFileSystemFailuresSurface(t *testing.T) {
	tests := []struct {
		name      string
		failRead  string
		failWrite string
		want      string
	}{
		{name: "scan", failRead: ".", want: "scan for go.mod files: "},
		{name: "go.work read", failRead: WorkFileName, want: "read go.work: "},
		{name: ".gitignore read", failRead: GitignoreName, want: "read .gitignore: "},
		{name: "manifest read", failRead: ToolkitName, want: "read .agentic-toolkit.yaml: "},
		{name: "config write", failWrite: config.FileName, want: "write .toleo.yaml: "},
		{name: "go.work write", failWrite: WorkFileName, want: "write go.work: "},
		{name: ".gitignore write", failWrite: GitignoreName, want: "write .gitignore: "},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fsys := faultFS{FS: DirFS(newRepo(t, twoModules())), failRead: tt.failRead, failWrite: tt.failWrite}
			_, err := apply(fsys, output.Real{}, false)
			if !errors.Is(err, errFault) || !strings.HasPrefix(err.Error(), tt.want) {
				t.Errorf("err = %v, want %q wrapping the fault", err, tt.want)
			}
		})
	}
}

func TestDryRunPrintFailureSurfaces(t *testing.T) {
	fsys := DirFS(newRepo(t, twoModules()))
	if _, err := apply(fsys, output.NewDryRun(failWriter{}), false); err == nil {
		t.Error("want the print error")
	}
}

func TestInvalidGoVersionIsAnError(t *testing.T) {
	if _, err := formatWorkFile("not-a-version", nil); err == nil || !strings.HasPrefix(err.Error(), "go.work: ") {
		t.Errorf("err = %v", err)
	}
}

func TestYAMLScalarReadsBackAsTheSameString(t *testing.T) {
	tests := map[string]string{
		"libs/a": "libs/a",
		".":      ".",
		"null":   `"null"`,
		"true":   `"true"`,
		"a\nb":   `"a\nb"`,
	}
	for in, want := range tests {
		got := yamlScalar(in)
		if got != want {
			t.Errorf("yamlScalar(%q) = %s, want %s", in, got, want)
		}
		cfg, err := config.Parse([]byte("version: 1\nmodules:\n  - path: " + got + "\n    language: go\n"))
		if err != nil || cfg.Modules[0].Path != in {
			t.Errorf("%q does not read back: %v, %+v", got, err, cfg.Modules)
		}
	}
}

func TestGeneratedConfigWithAnUnusualDirectoryParses(t *testing.T) {
	data, err := generateConfig(fstest.MapFS{"null/go.mod": {Data: []byte(modA)}})
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Parse(data)
	if err != nil || len(cfg.Modules) != 1 || cfg.Modules[0].Path != "null" {
		t.Errorf("config %q: %v, %+v", data, err, cfg.Modules)
	}
}

func TestGitignoreLines(t *testing.T) {
	tests := []struct {
		name string
		old  string
		want string
	}{
		{name: "missing file", old: "", want: gitignoreBlock},
		{name: "ends in a newline", old: "*.out\n", want: "*.out\n\n" + gitignoreBlock},
		{name: "one present", old: "/go.work\n", want: "/go.work\n\n# Go workspace files, written by toleo init\n/go.work.sum\n"},
		{name: "unanchored both present", old: "go.work\ngo.work.sum\n", want: "go.work\ngo.work.sum\n"},
		{name: "crlf both present", old: "/go.work\r\n/go.work.sum\r\n", want: "/go.work\r\n/go.work.sum\r\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := string(withGitignoreLines([]byte(tt.old))); got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestWorkFileHoldsGoModulesOnly(t *testing.T) {
	languagetest.Use(t, languagetest.Stub{})
	fsys := fstest.MapFS{"libs/a/go.mod": {Data: []byte("module example.com/a\n\ngo 1.22\n")}}
	cfg := config.Config{Modules: []config.Module{
		{Path: "libs/a", Language: config.LanguageGo},
		{Path: "stubs/s", Language: languagetest.StubName},
	}}
	ws, err := workspace.Load(fsys, cfg)
	if err != nil {
		t.Fatal(err)
	}
	got, err := workFile(ws)
	if err != nil || !strings.Contains(string(got), "./libs/a") || strings.Contains(string(got), "stubs/s") {
		t.Errorf("go.work = %q, %v", got, err)
	}
	cfg.Modules = cfg.Modules[1:]
	if ws, err = workspace.Load(fsys, cfg); err != nil {
		t.Fatal(err)
	}
	if got, err := workFile(ws); got != nil || err != nil {
		t.Errorf("go.work of a workspace without Go modules = %q, %v; want none", got, err)
	}
}

func TestInitWritesNoGoWorkWithoutGoModules(t *testing.T) {
	languagetest.Use(t, languagetest.Stub{})
	dir := newRepo(t, map[string]string{config.FileName: "version: 1\nmodules:\n  - path: stubs/s\n    language: stub\n"})
	res, err := apply(DirFS(dir), output.Real{}, false)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range res.Actions {
		if a.File == WorkFileName {
			t.Errorf("actions = %+v, want no go.work", res.Actions)
		}
	}
}

func TestGoWorkOmitsAGenericModule(t *testing.T) {
	files := twoModules()
	files["docs/index.md"] = "hi\n"
	files[config.FileName] = "version: 1\nmodules:\n  - path: libs/a\n    language: go\n  - path: libs/b\n    language: go\n  - path: docs\n    language: generic\n"
	dir := newRepo(t, files)
	r := runInit(t, dir)
	if r.code != 0 {
		t.Fatalf("exit %d: %s", r.code, r.stderr)
	}
	if got := snapshot(t, dir)[WorkFileName]; got != wantWork {
		t.Errorf("go.work = %q, want %q", got, wantWork)
	}
}

func TestInitListsTheGoModulesAndTheWorkspacePackagesSorted(t *testing.T) {
	dir := newRepo(t, map[string]string{
		"package.json":              `{"name":"root","private":true,"workspaces":["packages/*","libs/*"]}`,
		"package-lock.json":         `{}`,
		"packages/web/package.json": `{"name":"web","version":"1.0.0"}`,
		"libs/core/package.json":    `{"name":"core","version":"1.0.0"}`,
		"libs/core/go.mod":          modA,
		"libs/api/go.mod":           modB,
	})
	r := runInit(t, dir)
	if r.code != 0 {
		t.Fatalf("exit %d: %s", r.code, r.stderr)
	}
	got := snapshot(t, dir)[config.FileName]
	want := "version: 1\nmodules:\n" +
		"  - path: libs/api\n    language: go\n" +
		"  - path: libs/core\n    language: go\n" +
		"  - path: packages/web\n    language: typescript\n"
	if !strings.HasSuffix(got, want) {
		t.Errorf(".toleo.yaml = %q, want it to end with %q", got, want)
	}
	if work := snapshot(t, dir)[WorkFileName]; strings.Contains(work, "packages/web") {
		t.Errorf("go.work = %q lists a TypeScript package", work)
	}
}

func TestInitConfiguresAWorkspaceWithoutGoModules(t *testing.T) {
	dir := newRepo(t, map[string]string{
		"pnpm-workspace.yaml":   "packages:\n  - 'apps/*'\n",
		"pnpm-lock.yaml":        "",
		"apps/web/package.json": `{"name":"web"}`,
	})
	if r := runInit(t, dir); r.code != 0 {
		t.Fatalf("exit %d: %s", r.code, r.stderr)
	}
	files := snapshot(t, dir)
	if !strings.Contains(files[config.FileName], "  - path: apps/web\n    language: typescript\n") {
		t.Errorf(".toleo.yaml = %q", files[config.FileName])
	}
	if _, ok := files[WorkFileName]; ok {
		t.Error("init wrote a go.work for a repository without Go modules")
	}
}

func TestInitReportsAWorkspaceItCannotRead(t *testing.T) {
	dir := newRepo(t, map[string]string{"package.json": "{"})
	r := runInit(t, dir)
	if r.code != 1 || !strings.Contains(r.stderr, "discover workspace packages") {
		t.Errorf("exit %d, stderr %q", r.code, r.stderr)
	}
}

func TestInitSortsAPackageThatPrecedesAGoModule(t *testing.T) {
	dir := newRepo(t, map[string]string{
		"package.json":          `{"name":"root","private":true,"workspaces":["apps/*"]}`,
		"package-lock.json":     `{}`,
		"apps/web/package.json": `{"name":"web"}`,
		"libs/a/go.mod":         modA,
	})
	if r := runInit(t, dir); r.code != 0 {
		t.Fatalf("exit %d: %s", r.code, r.stderr)
	}
	want := "modules:\n  - path: apps/web\n    language: typescript\n  - path: libs/a\n    language: go\n"
	if got := snapshot(t, dir)[config.FileName]; !strings.HasSuffix(got, want) {
		t.Errorf(".toleo.yaml = %q, want it to end with %q", got, want)
	}
}

// trackedWorkRepo is a repository whose HEAD tracks a hand-written go.work
// next to two modules and the configuration.
func trackedWorkRepo(t *testing.T) *gittest.Repo {
	t.Helper()
	repo := gittest.NewRepo(t)
	for name, content := range twoModules() {
		repo.Write(name, content)
	}
	repo.Write(config.FileName, wantConfig)
	repo.Write(WorkFileName, "go 1.20\n")
	repo.Commit("seed", ".")
	return repo
}

func TestInitLeavesATrackedGoWorkAlone(t *testing.T) {
	repo := trackedWorkRepo(t)
	before := snapshot(t, repo.Path())
	for _, args := range [][]string{nil, {"--check"}, {"--dry-run"}} {
		r := execute(t, &spec.Env{WorkDir: repo.Path()}, args...)
		if r.code != 0 || r.stdout != "everything is up to date\n" {
			t.Errorf("init %v: exit %d, stdout %q, stderr %q", args, r.code, r.stdout, r.stderr)
		}
	}
	if after := snapshot(t, repo.Path()); !reflect.DeepEqual(after, before) {
		t.Errorf("files changed:\n%v\nwas\n%v", after, before)
	}
}

func TestInitRewritesAnUntrackedGoWork(t *testing.T) {
	repo := trackedWorkRepo(t)
	repo.Run("rm", "-q", "--cached", WorkFileName)
	repo.Commit("untrack go.work")
	r := execute(t, &spec.Env{WorkDir: repo.Path()}, "--check")
	if r.code == 0 || !strings.Contains(r.stderr, "go.work") {
		t.Errorf("check: exit %d, stderr %q; want drift in go.work", r.code, r.stderr)
	}
	if r := execute(t, &spec.Env{WorkDir: repo.Path()}); r.code != 0 {
		t.Fatalf("exit %d: %s", r.code, r.stderr)
	}
	files := snapshot(t, repo.Path())
	if files[WorkFileName] != wantWork || files[GitignoreName] != gitignoreBlock {
		t.Errorf("go.work = %q, .gitignore = %q", files[WorkFileName], files[GitignoreName])
	}
}

func TestGoWorkTracked(t *testing.T) {
	repo := trackedWorkRepo(t)
	unborn := gittest.NewRepo(t)
	unborn.Write(WorkFileName, "go 1.20\n")
	staged := gittest.NewRepo(t)
	staged.Write(WorkFileName, "go 1.20\n")
	staged.Run("add", WorkFileName)
	dubious := func(string, ...string) ([]byte, error) {
		return nil, errors.New("exit status 128: fatal: detected dubious ownership in repository")
	}
	noGit := func(string, ...string) ([]byte, error) { return nil, fmt.Errorf("git: %w", exec.ErrNotFound) }
	for name, tc := range map[string]struct {
		root string
		run  git.Runner
		want bool
	}{
		"tracked":           {repo.Path(), repo.Runner(), true},
		"no repository":     {t.TempDir(), git.RunGit, false},
		"unborn HEAD":       {unborn.Path(), unborn.Runner(), false},
		"staged, no commit": {staged.Path(), staged.Runner(), true},
		"git not installed": {t.TempDir(), noGit, false},
		"working directory": {"", func(string, ...string) ([]byte, error) { return []byte("go.work\x00"), nil }, true},
	} {
		got, err := goWorkTracked(tc.root, tc.run)
		if err != nil || got != tc.want {
			t.Errorf("%s: got %v, %v; want %v, nil", name, got, err, tc.want)
		}
	}
	checkout := t.TempDir()
	if err := os.Mkdir(filepath.Join(checkout, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	nested := filepath.Join(checkout, "sub")
	if err := os.Mkdir(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	if got, err := goWorkTracked(nested, noGit); err == nil || got || !strings.Contains(err.Error(), "git is needed") {
		t.Errorf("git not installed in a checkout: got %v, %v; want an error", got, err)
	}
	t.Setenv("GIT_DIR", checkout)
	if got, err := goWorkTracked(t.TempDir(), noGit); err == nil || got {
		t.Errorf("git not installed with GIT_DIR: got %v, %v; want an error", got, err)
	}
	if got, err := goWorkTracked(repo.Path(), dubious); err == nil || got || !strings.Contains(err.Error(), "dubious ownership") {
		t.Errorf("dubious ownership: got %v, %v; want an error", got, err)
	}
}

func TestInitWithoutGitWritesItsFiles(t *testing.T) {
	dir := newRepo(t, twoModules())
	var stdout, stderr bytes.Buffer
	app := cli.New(spec.Identity{Name: "toleo", Owner: "toleo", Repo: "toleo", EnvPrefix: "TOLEO", DirName: "toleo"})
	app.Add(Command(func(string, ...string) ([]byte, error) { return nil, fmt.Errorf("git: %w", exec.ErrNotFound) }))
	env := &spec.Env{WorkDir: dir, Stdout: &stdout, Stderr: &stderr, Terminal: func(spec.Stream) bool { return false }}
	if code := app.ExecuteArgs(env, []string{Name}); code != 0 {
		t.Fatalf("init: exit %d, stdout %q, stderr %q", code, stdout.String(), stderr.String())
	}
	if _, err := os.Stat(filepath.Join(dir, WorkFileName)); err != nil {
		t.Errorf("go.work not written: %v", err)
	}
}

func TestInitWritesNothingWhenGitFails(t *testing.T) {
	dir := newRepo(t, twoModules())
	before := snapshot(t, dir)
	var stdout, stderr bytes.Buffer
	app := cli.New(spec.Identity{Name: "toleo", Owner: "toleo", Repo: "toleo", EnvPrefix: "TOLEO", DirName: "toleo"})
	app.Add(Command(func(string, ...string) ([]byte, error) {
		return nil, errors.New("detected dubious ownership")
	}))
	env := &spec.Env{WorkDir: dir, Stdout: &stdout, Stderr: &stderr, Terminal: func(spec.Stream) bool { return false }}
	for _, args := range [][]string{{Name}, {Name, "--json"}} {
		stdout.Reset()
		if code := app.ExecuteArgs(env, args); code == 0 || !strings.Contains(stdout.String()+stderr.String(), "dubious ownership") {
			t.Errorf("init %v: exit %d, stdout %q, stderr %q", args, code, stdout.String(), stderr.String())
		}
	}
	if after := snapshot(t, dir); !reflect.DeepEqual(after, before) {
		t.Errorf("files changed:\n%v\nwas\n%v", after, before)
	}
}
