package repocmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"

	cli "go.vipengele.org/cli/core"
	"go.vipengele.org/cli/spec"

	"github.com/toleomoja/toleomoja/internal/prompt"
)

var update = flag.Bool("update", false, "rewrite the golden files")

const testVersion = "v0.1.0"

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

func execute(t *testing.T, d Deps, env *spec.Env, args ...string) result {
	t.Helper()
	var stdout, stderr bytes.Buffer
	if env.Stdout == nil {
		env.Stdout = &stdout
	}
	env.Stderr = &stderr
	if env.Terminal == nil {
		env.Terminal = func(spec.Stream) bool { return false }
	}
	app := cli.New(spec.Identity{Name: "toleomoja", Owner: "toleomoja", Repo: "toleomoja", EnvPrefix: "TOLEOMOJA", DirName: "toleomoja"})
	app.Add(Command(d))
	code := app.ExecuteArgs(env, append([]string{Name}, args...))
	return result{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

func runIn(t *testing.T, dir string, args ...string) result {
	t.Helper()
	return execute(t, Deps{Version: testVersion}, &spec.Env{WorkDir: dir}, args...)
}

func readFile(t *testing.T, dir, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(name)))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func exists(dir, name string) bool {
	_, err := os.Stat(filepath.Join(dir, filepath.FromSlash(name)))
	return err == nil
}

func golden(t *testing.T, name, got string) {
	t.Helper()
	p := filepath.Join("testdata", name)
	if *update {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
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

func errorCode(t *testing.T, stdout string) string {
	t.Helper()
	var env struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal([]byte(stdout), &env); err != nil {
		t.Fatalf("not an envelope: %v\n%s", err, stdout)
	}
	return env.Error.Code
}

// synced returns a repository whose pipeline workflows are what minimalConfig renders.
func synced(t *testing.T) string {
	t.Helper()
	dir := newRepo(t, map[string]string{".toleomoja.yaml": minimalConfig})
	if r := runIn(t, dir, "sync"); r.code != 0 {
		t.Fatalf("sync: exit %d, stderr %q", r.code, r.stderr)
	}
	return dir
}

func TestSyncCreatesEveryFile(t *testing.T) {
	dir := newRepo(t, map[string]string{".toleomoja.yaml": minimalConfig})
	r := runIn(t, dir, "sync")
	if r.code != 0 {
		t.Fatalf("exit %d, stderr %q", r.code, r.stderr)
	}
	files := render(t, minimalConfig, testVersion)
	for p, f := range files {
		if got := readFile(t, dir, p); got != string(f.Content) {
			t.Errorf("%s differs from its rendering", p)
		}
	}
	want := "created " + BuildPath + "\ncreated " + ShipPath + "\ncreated " + OrchestratorPath + "\n"
	if r.stdout != want {
		t.Errorf("stdout = %q, want %q", r.stdout, want)
	}
	info, err := os.Stat(filepath.Join(dir, OrchestratorPath))
	if err != nil || info.Mode().Perm() != 0o644 {
		t.Errorf("mode = %v, %v, want 0644", info, err)
	}
}

func TestSyncOfAMatchingRepositoryWritesNothing(t *testing.T) {
	dir := synced(t)
	r := runIn(t, dir, "sync")
	if r.code != 0 || r.stdout != "All 3 file(s) match.\n" {
		t.Errorf("exit %d, stdout %q", r.code, r.stdout)
	}
}

func TestSyncNeverOverwritesAScaffold(t *testing.T) {
	dir := synced(t)
	own := "name: mine\n"
	for _, p := range []string{BuildPath, ShipPath} {
		if err := os.WriteFile(filepath.Join(dir, p), []byte(own), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if r := runIn(t, dir, "check"); r.code != 0 {
		t.Errorf("check of edited scaffolds: exit %d, stdout %q", r.code, r.stdout)
	}
	if r := runIn(t, dir, "sync", "--yes"); r.code != 0 {
		t.Fatalf("exit %d, stderr %q", r.code, r.stderr)
	}
	for _, p := range []string{BuildPath, ShipPath} {
		if got := readFile(t, dir, p); got != own {
			t.Errorf("%s was overwritten: %q", p, got)
		}
	}
}

func TestSyncRecreatesAMissingScaffold(t *testing.T) {
	dir := synced(t)
	if err := os.Remove(filepath.Join(dir, ShipPath)); err != nil {
		t.Fatal(err)
	}
	r := runIn(t, dir, "sync")
	if r.code != 0 || r.stdout != "created "+ShipPath+"\n" || !exists(dir, ShipPath) {
		t.Errorf("exit %d, stdout %q", r.code, r.stdout)
	}
}

func TestSyncRefusesToOverwriteADriftedFileWithoutYes(t *testing.T) {
	dir := synced(t)
	drifted := "# edited by hand\n"
	if err := os.WriteFile(filepath.Join(dir, OrchestratorPath), []byte(drifted), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, ShipPath)); err != nil {
		t.Fatal(err)
	}
	r := runIn(t, dir, "sync", "--json")
	if r.code == 0 || errorCode(t, r.stdout) != CodeConfirm || !strings.Contains(r.stdout, "--yes") {
		t.Errorf("exit %d, stdout %q", r.code, r.stdout)
	}
	if got := readFile(t, dir, OrchestratorPath); got != drifted {
		t.Error("the drifted file was overwritten")
	}
	if exists(dir, ShipPath) {
		t.Error("an unconfirmed sync wrote the missing scaffold")
	}

	r = runIn(t, dir, "sync", "--yes")
	if r.code != 0 {
		t.Fatalf("exit %d, stderr %q", r.code, r.stderr)
	}
	if want := "created " + ShipPath + "\nupdated " + OrchestratorPath + "\n"; r.stdout != want {
		t.Errorf("stdout = %q, want %q", r.stdout, want)
	}
	if got := readFile(t, dir, OrchestratorPath); got != string(render(t, minimalConfig, testVersion)[OrchestratorPath].Content) {
		t.Error("the drifted file was not rewritten")
	}
}

// fakePrompter answers Confirm with answer and records the question.
type fakePrompter struct {
	prompt.Prompter
	answer   bool
	question string
}

func (f *fakePrompter) Confirm(q string) (bool, error) {
	f.question = q
	return f.answer, nil
}

func TestSyncAsksOnATerminal(t *testing.T) {
	for _, answer := range []bool{true, false} {
		dir := synced(t)
		if err := os.WriteFile(filepath.Join(dir, OrchestratorPath), []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		fp := &fakePrompter{answer: answer}
		var gotTTY bool
		d := Deps{Version: testVersion, Prompter: func(isTTY bool, a prompt.ScriptedAnswers) prompt.Prompter {
			gotTTY = isTTY && !a.Yes
			return fp
		}}
		env := &spec.Env{WorkDir: dir, Terminal: func(s spec.Stream) bool { return s == spec.Stdin }}
		r := execute(t, d, env, "sync")
		if r.code != 0 || !gotTTY || !strings.Contains(fp.question, OrchestratorPath) {
			t.Fatalf("answer %v: exit %d, tty %v, question %q, stderr %q", answer, r.code, gotTTY, fp.question, r.stderr)
		}
		rewritten := readFile(t, dir, OrchestratorPath) != "x\n"
		if rewritten != answer {
			t.Errorf("answer %v: rewritten = %v", answer, rewritten)
		}
		if !answer && r.stdout != "Nothing written: the overwrite was declined.\n" {
			t.Errorf("declined stdout = %q", r.stdout)
		}
	}
}

func TestSyncDryRunWritesNothingAndReportsEveryWrite(t *testing.T) {
	dir := newRepo(t, map[string]string{
		".toleomoja.yaml": minimalConfig,
		OrchestratorPath:  "# drifted\n",
	})
	r := runIn(t, dir, "sync", "--dry-run")
	if r.code != 0 {
		t.Fatalf("exit %d, stderr %q", r.code, r.stderr)
	}
	want := "would create " + BuildPath + "\nwould create " + ShipPath + "\nwould update " + OrchestratorPath + "\n"
	if r.stdout != want {
		t.Errorf("stdout = %q, want %q", r.stdout, want)
	}
	if exists(dir, BuildPath) || readFile(t, dir, OrchestratorPath) != "# drifted\n" {
		t.Error("a dry run wrote a file")
	}

	r = runIn(t, dir, "sync", "--dry-run", "--json")
	if r.code != 0 || r.stderr != want {
		t.Fatalf("exit %d, stderr %q", r.code, r.stderr)
	}
	var env struct {
		Command string     `json:"command"`
		Data    SyncReport `json:"data"`
	}
	if err := json.Unmarshal([]byte(r.stdout), &env); err != nil {
		t.Fatal(err)
	}
	wantData := SyncReport{
		DryRun: true,
		Files: []FileReport{
			{BuildPath, StatusMissing, ModeScaffold},
			{ShipPath, StatusMissing, ModeScaffold},
			{OrchestratorPath, StatusDrifted, ModeManaged},
		},
		Changes: []Change{{BuildPath, ChangeCreate}, {ShipPath, ChangeCreate}, {OrchestratorPath, ChangeUpdate}},
	}
	if env.Command != SyncName || !reflect.DeepEqual(env.Data, wantData) {
		t.Errorf("envelope = %+v, want %+v", env, wantData)
	}
}

func TestSyncJSONOfAMatchingRepositoryHasEmptyChanges(t *testing.T) {
	r := runIn(t, synced(t), "sync", "--json")
	if r.code != 0 || !strings.Contains(r.stdout, `"changes": []`) || !strings.Contains(r.stdout, `"dry_run": false`) {
		t.Errorf("exit %d, stdout %s", r.code, r.stdout)
	}
}

func TestCheckReportsEveryStatus(t *testing.T) {
	dir := synced(t)
	if r := runIn(t, dir, "check"); r.code != 0 || !strings.HasPrefix(r.stdout, "All 3 file(s) match.\n") {
		t.Errorf("clean: exit %d, stdout %q", r.code, r.stdout)
	}
	if err := os.WriteFile(filepath.Join(dir, OrchestratorPath), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, BuildPath)); err != nil {
		t.Fatal(err)
	}
	r := runIn(t, dir, "check")
	want := "2 of 3 file(s) need changing:\n" +
		"  missing  " + BuildPath + " (scaffold)\n" +
		"  ok       " + ShipPath + " (scaffold)\n" +
		"  drifted  " + OrchestratorPath + " (managed)\n"
	if r.code == 0 || r.stdout != want || !strings.Contains(r.stderr, "2 of 3 file(s) need changing: run `toleomoja repo sync`") {
		t.Errorf("exit %d, stdout %q, stderr %q", r.code, r.stdout, r.stderr)
	}
}

func TestCheckJSONMatchesTheSchema(t *testing.T) {
	dir := synced(t)
	if err := os.WriteFile(filepath.Join(dir, OrchestratorPath), []byte("x\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(dir, ShipPath)); err != nil {
		t.Fatal(err)
	}
	r := runIn(t, dir, "check", "--json")
	if r.code == 0 {
		t.Error("check of a drifted repository exited 0")
	}
	golden(t, "check_drifted.json", r.stdout)
}

func TestCheckAndSyncRequireAValidConfiguration(t *testing.T) {
	for name, files := range map[string]map[string]string{
		"missing": {},
		"invalid": {".toleomoja.yaml": "version: 2\n"},
	} {
		for _, cmd := range []string{"check", "sync"} {
			r := runIn(t, newRepo(t, files), cmd, "--json")
			if r.code == 0 || errorCode(t, r.stdout) != CodeConfig {
				t.Errorf("%s %s: exit %d, stdout %q", name, cmd, r.code, r.stdout)
			}
		}
	}
}

func TestCheckAndSyncRefuseADevelopmentBuildOfAReleaseSource(t *testing.T) {
	dir := newRepo(t, map[string]string{".toleomoja.yaml": minimalConfig})
	for _, cmd := range []string{"check", "sync"} {
		r := execute(t, Deps{Version: "(devel)"}, &spec.Env{WorkDir: dir}, cmd, "--json")
		if r.code == 0 || errorCode(t, r.stdout) != CodeDevBuild {
			t.Errorf("%s: exit %d, stdout %q", cmd, r.code, r.stdout)
		}
	}
	local := newRepo(t, map[string]string{".toleomoja.yaml": minimalConfig + "pipeline:\n  source: local\n"})
	if r := execute(t, Deps{Version: "(devel)"}, &spec.Env{WorkDir: local}, "sync"); r.code != 0 {
		t.Errorf("local source: exit %d, stderr %q", r.code, r.stderr)
	}
}

// failFS is a repository whose writes fail.
type failFS struct{ fs.FS }

func (failFS) WriteFile(string, []byte) error { return errors.New("disk full") }

func TestSyncReportsAFailedWrite(t *testing.T) {
	var opened string
	d := Deps{Version: testVersion, FS: func(dir string) FS {
		opened = dir
		return failFS{fstest.MapFS{".toleomoja.yaml": {Data: []byte(minimalConfig)}}}
	}}
	r := execute(t, d, &spec.Env{}, "sync")
	if r.code == 0 || !strings.Contains(r.stderr, "write "+BuildPath) || !strings.Contains(r.stderr, "disk full") {
		t.Errorf("exit %d, stderr %q", r.code, r.stderr)
	}
	if opened != "." {
		t.Errorf("an invocation without a working directory opened %q, want .", opened)
	}
}

func TestCheckReportsAnUnreadableFile(t *testing.T) {
	d := Deps{Version: testVersion, FS: func(string) FS {
		return failFS{fstest.MapFS{
			".toleomoja.yaml":            {Data: []byte(minimalConfig)},
			OrchestratorPath + "/inside": {Data: []byte("a directory where the workflow belongs")},
		}}
	}}
	for _, cmd := range []string{"check", "sync"} {
		if r := execute(t, d, &spec.Env{}, cmd); r.code == 0 || !strings.Contains(r.stderr, "read "+OrchestratorPath) {
			t.Errorf("%s: exit %d, stderr %q", cmd, r.code, r.stderr)
		}
	}
}

// failWriter fails every write.
type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, errors.New("closed") }

func TestCheckReportsAFailureToPrint(t *testing.T) {
	dir := synced(t)
	r := execute(t, Deps{Version: testVersion}, &spec.Env{WorkDir: dir, Stdout: failWriter{}}, "check")
	if r.code == 0 || !strings.Contains(r.stderr, "closed") {
		t.Errorf("exit %d, stderr %q", r.code, r.stderr)
	}
	r = execute(t, Deps{Version: testVersion}, &spec.Env{WorkDir: dir, Stdout: failWriter{}}, "sync")
	if r.code == 0 {
		t.Errorf("sync: exit %d, stderr %q", r.code, r.stderr)
	}
}

func TestDirFSReportsWhatItCannotWrite(t *testing.T) {
	dir := newRepo(t, map[string]string{".github": "a file where the directory belongs"})
	if err := DirFS(dir).WriteFile(OrchestratorPath, []byte("x")); err == nil {
		t.Error("WriteFile under a file succeeded")
	}
	dir = newRepo(t, map[string]string{OrchestratorPath + "/inside": "x"})
	if err := DirFS(dir).WriteFile(OrchestratorPath, []byte("x")); err == nil {
		t.Error("WriteFile over a directory succeeded")
	}
}

func TestHelpDescribesTheGroupAndItsCommands(t *testing.T) {
	r := execute(t, Deps{}, &spec.Env{}, "--help")
	for _, s := range []string{"sync", "check", OrchestratorPath, BuildPath, ShipPath} {
		if !strings.Contains(r.stdout, s) {
			t.Errorf("repo --help does not mention %q:\n%s", s, r.stdout)
		}
	}
	for cmd, flags := range map[string][]string{"sync": {"--yes", "--dry-run", "--json"}, "check": {"--json"}} {
		r := execute(t, Deps{}, &spec.Env{}, cmd, "--help")
		for _, f := range flags {
			if r.code != 0 || !strings.Contains(r.stdout, f) {
				t.Errorf("repo %s --help: exit %d, lacks %s:\n%s", cmd, r.code, f, r.stdout)
			}
		}
	}
}
