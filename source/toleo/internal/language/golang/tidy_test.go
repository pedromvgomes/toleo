package golang

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/language"
	"github.com/pedromvgomes/toleo/internal/output"
)

// tidyCall is one run of go mod tidy as the fake go command saw it.
type tidyCall struct {
	cmd language.Cmd
	// goMod is the go.mod in the run's directory, and proxied the .mod of
	// example.com/a v0.2.0 in the file proxy, "" when it serves none.
	goMod, proxied string
}

// fakeTidy records each run of go mod tidy and lets tidy rewrite the module.
type fakeTidy struct {
	calls []tidyCall
	tidy  func(dir string) ([]byte, error)
}

func (f *fakeTidy) run(_ context.Context, c language.Cmd) ([]byte, error) {
	goMod, _ := os.ReadFile(filepath.Join(c.Dir, "go.mod"))
	call := tidyCall{cmd: c, goMod: string(goMod)}
	if proxy, ok := envValue(c.Env, "GOPROXY"); ok {
		dir := strings.TrimPrefix(strings.Split(proxy, ",")[0], "file://")
		mod, _ := os.ReadFile(filepath.Join(dir, "example.com", "a", "@v", "v0.2.0.mod"))
		call.proxied = string(mod)
	}
	f.calls = append(f.calls, call)
	if f.tidy == nil {
		return nil, nil
	}
	return f.tidy(c.Dir)
}

func envValue(env []string, key string) (string, bool) {
	for _, kv := range env {
		if k, v, _ := strings.Cut(kv, "="); k == key {
			return v, true
		}
	}
	return "", false
}

// tidyPrepare prepares a release of us over fsys whose go command is f, with
// temporary directories made in tmp and an environment of env.
func tidyPrepare(t *testing.T, fsys fs.FS, cfg config.Config, us []language.Unit, f *fakeTidy, tmp string, env map[string]string) language.Session {
	t.Helper()
	s, err := Stages{}.Prepare(language.PrepareRequest{FS: fsys, Config: cfg, Units: us, Run: f.run,
		Getenv: func(k string) string { return env[k] }, TempDir: tmp})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// appendTo returns a tidy that appends line to the file name of the module.
func appendTo(name, line string) func(string) ([]byte, error) {
	return func(dir string) ([]byte, error) {
		f, err := os.OpenFile(filepath.Join(dir, name), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		if err != nil {
			return nil, err
		}
		_, err = f.WriteString(line)
		return nil, errors.Join(err, f.Close())
	}
}

func TestPinTidiesEachUnitLevelByLevelAgainstTheProxyOfTheLevelsBelow(t *testing.T) {
	fsys := tree()
	tmp := t.TempDir()
	f := &fakeTidy{}
	tidyMod := appendTo("go.mod", "// tidied\n")
	f.tidy = func(dir string) ([]byte, error) {
		if _, err := tidyMod(dir); err != nil {
			return nil, err
		}
		if filepath.Base(dir) == "b" {
			return appendTo("go.sum", "example.com/ext v1.0.0 h1:x=\n")(dir)
		}
		return nil, nil
	}
	env := map[string]string{"GOPROXY": "https://corp.example/proxy", "GONOSUMDB": "corp.example/*", "GOMODCACHE": filepath.Join(tmp, "absent")}
	changes, err := tidyPrepare(t, fsys, treeConfig(), units(), f, tmp, env).Pin(fsys)
	if err != nil {
		t.Fatal(err)
	}

	if len(f.calls) != 3 {
		t.Fatalf("go ran %d times, want once per unit", len(f.calls))
	}
	var work string
	for i, dir := range []string{"a", "b", "c"} {
		c := f.calls[i].cmd
		if !slices.Equal(c.Args, []string{"mod", "tidy"}) {
			t.Errorf("run %d: go %v, want go mod tidy", i, c.Args)
		}
		if filepath.Base(c.Dir) != dir || filepath.Dir(filepath.Dir(c.Dir)) != filepath.Dir(filepath.Dir(f.calls[0].cmd.Dir)) {
			t.Errorf("run %d: dir %s, want a copy of %s beside the others", i, c.Dir, dir)
		}
		work = filepath.Dir(filepath.Dir(c.Dir))
		if filepath.Dir(work) != tmp {
			t.Errorf("run %d: dir %s, want it under %s", i, c.Dir, tmp)
		}
		want := []string{
			"GOWORK=off",
			"GOMODCACHE=" + filepath.Join(work, "modcache"),
			"GOFLAGS=-mod=mod -modcacherw",
			"GOPROXY=" + fileURL(work) + ",https://corp.example/proxy",
			"GONOSUMDB=example.com/a,example.com/b,example.com/c,corp.example/*",
		}
		if !slices.Equal(c.Env, want) {
			t.Errorf("run %d: env %q, want %q", i, c.Env, want)
		}
		if _, ok := envValue(c.Env, "GOTOOLCHAIN"); ok {
			t.Errorf("run %d sets GOTOOLCHAIN", i)
		}
	}
	if f.calls[0].proxied != "" {
		t.Errorf("a's tidy saw a in the proxy: %q", f.calls[0].proxied)
	}
	if want := "module example.com/a\n\ngo 1.26\n// tidied\n"; f.calls[1].proxied != want {
		t.Errorf("b's tidy saw a served as %q, want a's tidied go.mod %q", f.calls[1].proxied, want)
	}
	if !strings.Contains(f.calls[1].goMod, "example.com/a v0.2.0") {
		t.Errorf("b's tidy saw go.mod %q, want its pinned require", f.calls[1].goMod)
	}
	if _, err := os.Stat(work); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("the temporary directory %s is left: %v", work, err)
	}

	var files []string
	for _, c := range changes {
		files = append(files, c.File)
	}
	if got, want := strings.Join(files, " "), "b/go.mod c/go.mod a/go.mod b/go.sum"; got != want {
		t.Fatalf("changes = %s, want %s", got, want)
	}
	if got := changes[0]; string(got.Before) != string(fsys["b/go.mod"].Data) ||
		string(got.After) != "module example.com/b\n\ngo 1.26\n\nrequire example.com/a v0.2.0\n// tidied\n" {
		t.Errorf("b/go.mod change = %q -> %q", got.Before, got.After)
	}
	if got := changes[2]; string(got.Before) != string(fsys["a/go.mod"].Data) || !strings.HasSuffix(string(got.After), "// tidied\n") {
		t.Errorf("a/go.mod change = %q -> %q", got.Before, got.After)
	}
	if got := changes[3]; got.Before != nil || string(got.After) != "example.com/ext v1.0.0 h1:x=\n" {
		t.Errorf("b/go.sum change = %q -> %q", got.Before, got.After)
	}
}

func TestPinUsesTheDefaultGOPROXYAndGOPRIVATEWhenTheEnvironmentSetsNoOther(t *testing.T) {
	fsys := tree()
	f := &fakeTidy{}
	if _, err := tidyPrepare(t, fsys, treeConfig(), units()[:1], f, t.TempDir(), map[string]string{"GOPRIVATE": "corp.example"}).Pin(fsys); err != nil {
		t.Fatal(err)
	}
	proxy, _ := envValue(f.calls[0].cmd.Env, "GOPROXY")
	nosumdb, _ := envValue(f.calls[0].cmd.Env, "GONOSUMDB")
	if !strings.HasSuffix(proxy, ","+DefaultGOPROXY) || nosumdb != "example.com/a,corp.example" {
		t.Errorf("GOPROXY = %q, GONOSUMDB = %q", proxy, nosumdb)
	}
	noProxy, _ := envValue(f.calls[0].cmd.Env, "GONOPROXY")
	private, ok := envValue(f.calls[0].cmd.Env, "GOPRIVATE")
	if noProxy != "corp.example" || private != "" || !ok {
		t.Errorf("GONOPROXY = %q, GOPRIVATE = %q (set %v), want GOPRIVATE's patterns in GONOPROXY and GOPRIVATE emptied", noProxy, private, ok)
	}
}

func TestPinRefusesAGOPRIVATEThatMatchesAReleasingModule(t *testing.T) {
	fsys := tree()
	f := &fakeTidy{}
	_, err := tidyPrepare(t, fsys, treeConfig(), units()[:1], f, t.TempDir(), map[string]string{"GOPRIVATE": "example.com/*"}).Pin(fsys)
	var oe *output.Error
	if !errors.As(err, &oe) || oe.Code != language.CodeUsage ||
		!strings.Contains(oe.Message, "example.com/*") || !strings.Contains(oe.Message, "example.com/a") {
		t.Fatalf("err = %v, want a usage error naming example.com/* and example.com/a", err)
	}
	if len(f.calls) != 0 {
		t.Errorf("go ran %d times, want none", len(f.calls))
	}
}

func TestPinKeepsAGoSumTidyLeavesAsItWas(t *testing.T) {
	fsys := tree()
	fsys["b/go.sum"] = &fstest.MapFile{Data: []byte("example.com/ext v1.0.0 h1:x=\n")}
	f := &fakeTidy{}
	changes, err := tidyPrepare(t, fsys, treeConfig(), units(), f, t.TempDir(), nil).Pin(fsys)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range changes {
		if c.File != "b/go.mod" && c.File != "c/go.mod" {
			t.Errorf("change of %s, which tidy left as it was", c.File)
		}
	}
}

func TestPinRemovesItsTemporaryDirectoryWhenTheModuleCacheHoldsAReadOnlyDirectory(t *testing.T) {
	fsys := tree()
	tmp := t.TempDir()
	f := &fakeTidy{}
	f.tidy = func(dir string) ([]byte, error) {
		// The cache sits beside the tree of the copied modules.
		ro := filepath.Join(dir, "..", "..", tidyCache, "toolchain")
		if err := os.MkdirAll(ro, 0o700); err != nil {
			return nil, err
		}
		if err := os.WriteFile(filepath.Join(ro, "file"), []byte("x"), 0o600); err != nil {
			return nil, err
		}
		return nil, os.Chmod(ro, 0o500)
	}
	if _, err := tidyPrepare(t, fsys, treeConfig(), units(), f, tmp, nil).Pin(fsys); err != nil {
		t.Fatal(err)
	}
	if left, _ := os.ReadDir(tmp); len(left) != 0 {
		t.Errorf("temporary directory left behind: %v", left)
	}
}

func TestPinCopiesOnlyTheModulesOwnRegularFiles(t *testing.T) {
	fsys := tree()
	fsys["a/a.go"] = &fstest.MapFile{Data: []byte("package a\n")}
	fsys["a/sub/go.mod"] = &fstest.MapFile{Data: []byte("module example.com/a/sub\n")}
	fsys["a/sub/sub.go"] = &fstest.MapFile{Data: []byte("package sub\n")}
	fsys["a/.git/HEAD"] = &fstest.MapFile{Data: []byte("ref: refs/heads/main\n")}
	fsys["a/link"] = &fstest.MapFile{Data: []byte("a.go"), Mode: fs.ModeSymlink}
	var copied []string
	f := &fakeTidy{tidy: func(dir string) ([]byte, error) {
		return nil, filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if !d.IsDir() {
				rel, _ := filepath.Rel(dir, p)
				copied = append(copied, filepath.ToSlash(rel))
			}
			return err
		})
	}}
	if _, err := tidyPrepare(t, fsys, treeConfig(), units()[:1], f, t.TempDir(), nil).Pin(fsys); err != nil {
		t.Fatal(err)
	}
	if want := []string{"a.go", "go.mod"}; !slices.Equal(copied, want) {
		t.Errorf("copied %v, want %v", copied, want)
	}
}

func TestPinDoesNotTidyAModuleDistributedAsAssets(t *testing.T) {
	fsys := tree()
	fsys["d/go.mod"] = &fstest.MapFile{Data: []byte("module example.com/d\n\ngo 1.26\n")}
	cfg := treeConfig()
	cfg.Modules[0].Distribution = config.DistributionAssets
	cfg.Modules = append(cfg.Modules, config.Module{Path: "d", Language: config.LanguageGo, Distribution: config.DistributionRegistry, TagPrefix: "d/"})
	us := []language.Unit{units()[0], {Dir: "d", Name: "example.com/d", Version: "v0.1.0", Language: config.LanguageGo}}
	us[0].Distribution = config.DistributionAssets
	f := &fakeTidy{}
	if _, err := tidyPrepare(t, fsys, cfg, us, f, t.TempDir(), nil).Pin(fsys); err != nil {
		t.Fatal(err)
	}
	if len(f.calls) != 1 || filepath.Base(f.calls[0].cmd.Dir) != "d" {
		t.Errorf("go ran in %+v, want d alone", f.calls)
	}

	f = &fakeTidy{}
	if changes, err := tidyPrepare(t, fsys, cfg, us[:1], f, t.TempDir(), nil).Pin(fsys); err != nil || len(changes) != 0 || len(f.calls) != 0 {
		t.Errorf("Pin of a module distributed as assets = %+v, %v, go ran %d times", changes, err, len(f.calls))
	}
}

func TestPinRefusesAReleasingModuleThatRequiresAModuleDistributedAsAssets(t *testing.T) {
	fsys := tree()
	cfg := treeConfig()
	cfg.Modules[0].Distribution = config.DistributionAssets
	us := units()
	us[0].Distribution = config.DistributionAssets
	f := &fakeTidy{}
	_, err := tidyPrepare(t, fsys, cfg, us, f, t.TempDir(), nil).Pin(fsys)
	var oe *output.Error
	if !errors.As(err, &oe) || oe.Code != CodeTidy || !strings.Contains(oe.Message, "b (example.com/b) requires example.com/a") {
		t.Errorf("err = %v, want a tidy error naming b and a", err)
	}
	if len(f.calls) != 0 {
		t.Errorf("go ran %d times", len(f.calls))
	}
}

func TestPinLeavesAModuleWithAReplaceDirectiveUntidied(t *testing.T) {
	fsys := tree()
	fsys["b/go.mod"] = &fstest.MapFile{Data: append(fsys["b/go.mod"].Data, "\nreplace example.com/c => ../c\n"...)}
	f := &fakeTidy{}
	changes, err := tidyPrepare(t, fsys, treeConfig(), units(), f, t.TempDir(), nil).Pin(fsys)
	if err != nil || len(f.calls) != 0 {
		t.Errorf("Pin = %v, go ran %d times, want no error and no run", err, len(f.calls))
	}
	if len(changes) == 0 {
		t.Error("Pin returned no pinned changes")
	}
}

func TestPinFailsWithATidyErrorNamingTheUnitAndGosOutput(t *testing.T) {
	for _, stdout := range []string{"", "go: finding module for package example.com/ext\n"} {
		fsys := tree()
		tmp := t.TempDir()
		f := &fakeTidy{tidy: func(string) ([]byte, error) {
			return []byte(stdout), errors.New("exit status 1: go: example.com/ext: no such host")
		}}
		_, err := tidyPrepare(t, fsys, treeConfig(), units(), f, tmp, nil).Pin(fsys)
		var oe *output.Error
		if !errors.As(err, &oe) || oe.Code != CodeTidy || !strings.Contains(oe.Message, "go mod tidy in a failed") ||
			!strings.Contains(oe.Message, "no such host") || !strings.Contains(oe.Message, strings.TrimSpace(stdout)) {
			t.Errorf("err = %v, want a tidy error naming a with go's output", err)
		}
		if stdout == "" && strings.HasSuffix(oe.Message, "\n") {
			t.Errorf("message %q ends with an empty line", oe.Message)
		}
		if left, _ := os.ReadDir(tmp); len(left) != 0 {
			t.Errorf("left %v in the temporary directory", left)
		}
		if len(fsys) != len(tree()) || string(fsys["b/go.mod"].Data) != string(tree()["b/go.mod"].Data) {
			t.Errorf("the staged tree changed: %v", fsys)
		}
	}
}

// readDirFailure is a tree whose directory fail cannot be listed.
type readDirFailure struct {
	fstest.MapFS
	fail string
}

func (r readDirFailure) ReadDir(name string) ([]fs.DirEntry, error) {
	if name == r.fail {
		return nil, errors.New("disk failure")
	}
	return r.MapFS.ReadDir(name)
}

func TestPinTidyFailures(t *testing.T) {
	removeGoMod := func(dir string) ([]byte, error) { return nil, os.Remove(filepath.Join(dir, "go.mod")) }
	goSumDir := func(dir string) ([]byte, error) { return nil, os.Mkdir(filepath.Join(dir, "go.sum"), 0o750) }
	commaDir := filepath.Join(t.TempDir(), "a,b")
	if err := os.Mkdir(commaDir, 0o750); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name  string
		fsys  func() fs.FS
		us    func() []language.Unit
		tmp   string
		tidy  func(string) ([]byte, error)
		want  string
		usage bool
	}{
		{name: "a unit outside the workspace", us: func() []language.Unit {
			return []language.Unit{{Dir: "z", Name: "example.com/z", Version: "v0.1.0"}}
		}, want: "tidy z: not a workspace module"},
		{name: "no temporary directory", tmp: filepath.Join(t.TempDir(), "missing"), want: "tidy:"},
		{name: "a temporary directory GOPROXY cannot name", tmp: commaDir, want: "a comma or a pipe", usage: true},
		{name: "a directory cannot be listed", fsys: func() fs.FS { return readDirFailure{MapFS: tree(), fail: "a"} }, want: "tidy a: disk failure"},
		{name: "a file cannot be read", fsys: func() fs.FS {
			m := tree()
			m["a/a.go"] = &fstest.MapFile{Data: []byte("package a\n")}
			return &failingRead{MapFS: m, name: "a/a.go"}
		}, want: "tidy a: disk failure"},
		{name: "a directory cannot be copied", fsys: func() fs.FS {
			m := tree()
			m["a/bad\x00/x.go"] = &fstest.MapFile{Data: []byte("package x\n")}
			return m
		}, want: "tidy a:"},
		{name: "a file cannot be copied", fsys: func() fs.FS {
			m := tree()
			m["a/bad\x00.go"] = &fstest.MapFile{Data: []byte("package a\n")}
			return m
		}, want: "tidy a:"},
		{name: "tidy leaves no go.mod", tidy: removeGoMod, want: "tidy a:"},
		{name: "go.sum cannot be read", tidy: goSumDir, want: "tidy a:"},
		{name: "a planned version cannot be served", us: func() []language.Unit {
			us := units()
			us[0].Name = "example.com/A B"
			return us
		}, want: "seed proxy with example.com/A B@v0.2.0"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var fsys fs.FS = tree()
			if tt.fsys != nil {
				fsys = tt.fsys()
			}
			us := units()
			if tt.us != nil {
				us = tt.us()
			}
			tmp := tt.tmp
			if tmp == "" {
				tmp = t.TempDir()
			}
			_, err := tidyPrepare(t, fsys, treeConfig(), us, &fakeTidy{tidy: tt.tidy}, tmp, nil).Pin(fsys)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want it to contain %q", err, tt.want)
			}
			var oe *output.Error
			if tt.usage && (!errors.As(err, &oe) || oe.Code != language.CodeUsage) {
				t.Errorf("err = %v, want a usage error", err)
			}
		})
	}
}

func TestPinTidiesTheUnitsOfOneLevelWithoutServingEachOther(t *testing.T) {
	fsys := tree()
	fsys["d/go.mod"] = &fstest.MapFile{Data: []byte("module example.com/d\n\ngo 1.26\n")}
	cfg := treeConfig()
	cfg.Modules = append(cfg.Modules, config.Module{Path: "d", Language: config.LanguageGo, Distribution: config.DistributionRegistry, TagPrefix: "d/"})
	us := []language.Unit{units()[0], {Dir: "d", Name: "example.com/d", Version: "v0.1.0", Language: config.LanguageGo}}
	f := &fakeTidy{}
	if _, err := tidyPrepare(t, fsys, cfg, us, f, t.TempDir(), nil).Pin(fsys); err != nil {
		t.Fatal(err)
	}
	if len(f.calls) != 2 || filepath.Base(f.calls[1].cmd.Dir) != "d" || f.calls[1].proxied != "" {
		t.Errorf("calls = %+v, want d tidied after a with a not yet served", f.calls)
	}
}

func TestPinAcceptsOnlyTheGoSumLinesOfReleasingModulesThatTidyAddsAtTheirPlannedVersions(t *testing.T) {
	base := "example.com/a v0.1.0/go.mod h1:base=\n"
	for _, tt := range []struct {
		name, added, refused string
	}{
		{name: "planned versions and third-party modules", added: "example.com/a v0.2.0 h1:z=\nexample.com/a v0.2.0/go.mod h1:m=\nexample.com/ext v1.0.0 h1:x=\nnot-a-line\n"},
		{name: "an unplanned version", added: "example.com/a v0.1.1/go.mod h1:m=\n", refused: `"example.com/a v0.1.1/go.mod h1:m="`},
		{name: "an unplanned module zip", added: "example.com/a v0.1.0 h1:z=\n", refused: `"example.com/a v0.1.0 h1:z="`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			fsys := tree()
			fsys["b/go.sum"] = &fstest.MapFile{Data: []byte(base)}
			f := &fakeTidy{tidy: func(dir string) ([]byte, error) {
				if filepath.Base(dir) != "b" {
					return nil, nil
				}
				return appendTo("go.sum", tt.added)(dir)
			}}
			changes, err := tidyPrepare(t, fsys, treeConfig(), units(), f, t.TempDir(), nil).Pin(fsys)
			if tt.refused == "" {
				if err != nil {
					t.Fatal(err)
				}
				if got := changes[len(changes)-1]; got.File != "b/go.sum" || string(got.After) != base+tt.added {
					t.Errorf("last change = %s %q, want b/go.sum with the added lines", got.File, got.After)
				}
				return
			}
			var oe *output.Error
			if !errors.As(err, &oe) || oe.Code != CodeTidy || !strings.Contains(oe.Message, "go mod tidy in b adds "+tt.refused) ||
				!strings.Contains(oe.Message, "releasing module example.com/a other than its planned v0.2.0") {
				t.Errorf("Pin = %+v, %v, want a tidy error naming b, the line and example.com/a", changes, err)
			}
		})
	}
}

func TestPinTidiesOnlyTheFilesTheReleaseCommitHolds(t *testing.T) {
	fsys := tree()
	fsys["a/a.go"] = &fstest.MapFile{Data: []byte("package a\n")}
	fsys["a/ignored.go"] = &fstest.MapFile{Data: []byte("package a\n\nimport _ \"example.com/ext\"\n")}
	fsys["a/nested/go.mod"] = &fstest.MapFile{Data: []byte("module example.com/a/nested\n")}
	fsys["a/nested/n.go"] = &fstest.MapFile{Data: []byte("package nested\n")}
	var seen []string
	f := &fakeTidy{tidy: func(dir string) ([]byte, error) {
		return nil, filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				rel, _ := filepath.Rel(dir, p)
				seen = append(seen, filepath.ToSlash(rel))
			}
			return err
		})
	}}
	var asked []string
	s, err := Stages{}.Prepare(language.PrepareRequest{FS: fsys, Config: treeConfig(), Units: units()[:1], Run: f.run,
		Getenv: noEnv, TempDir: t.TempDir(), Files: func(dir string) ([]string, error) {
			asked = append(asked, dir)
			// The untracked nested go.mod does not hide the tracked file under it.
			return []string{"a/a.go", "a/go.mod", "a/nested/n.go"}, nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pin(fsys); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(asked, []string{"a"}) {
		t.Errorf("files listed for %q, want a", asked)
	}
	slices.Sort(seen)
	if want := []string{"a.go", "go.mod", "nested/n.go"}; !slices.Equal(seen, want) {
		t.Errorf("tidy saw %q, want %q, the listed files only", seen, want)
	}
}

func TestPinFailsWhenTheReleaseFilesCannotBeListed(t *testing.T) {
	fsys := tree()
	boom := errors.New("ls-tree failed")
	s, err := Stages{}.Prepare(language.PrepareRequest{FS: fsys, Config: treeConfig(), Units: units()[:1], Run: (&fakeTidy{}).run,
		Getenv: noEnv, TempDir: t.TempDir(), Files: func(string) ([]string, error) { return nil, boom }})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pin(fsys); !errors.Is(err, boom) {
		t.Fatalf("Pin = %v, want %v", err, boom)
	}
}

func TestPinTidiesAFileAChangeWritesThoughTheBaseCommitHasNone(t *testing.T) {
	fsys := tree()
	f := &fakeTidy{}
	s, err := Stages{}.Prepare(language.PrepareRequest{FS: fsys, Config: treeConfig(), Units: units()[:2], Run: f.run,
		Getenv: noEnv, TempDir: t.TempDir(), Files: func(dir string) ([]string, error) {
			if dir == "a" {
				return []string{"a/go.mod"}, nil
			}
			return nil, nil
		}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pin(fsys); err != nil {
		t.Fatal(err)
	}
	if len(f.calls) != 2 || !strings.Contains(f.calls[1].goMod, "example.com/a v0.2.0") {
		t.Errorf("b's tidy saw go.mod %q, want the pinned one its change writes", f.calls[len(f.calls)-1].goMod)
	}
}

func TestPinReadsTheUserModuleCacheAsAProxyAfterTheSeededOne(t *testing.T) {
	cache := t.TempDir()
	if err := os.MkdirAll(filepath.Join(cache, "cache", "download"), 0o750); err != nil {
		t.Fatal(err)
	}
	fsys := tree()
	f := &fakeTidy{}
	env := map[string]string{"GOPROXY": "https://corp.example/proxy", "GOMODCACHE": cache}
	if _, err := tidyPrepare(t, fsys, treeConfig(), units()[:1], f, t.TempDir(), env).Pin(fsys); err != nil {
		t.Fatal(err)
	}
	proxy, _ := envValue(f.calls[0].cmd.Env, "GOPROXY")
	work := filepath.Dir(filepath.Dir(f.calls[0].cmd.Dir))
	if want := fileURL(work) + "," + fileURL(filepath.Join(cache, "cache", "download")) + ",https://corp.example/proxy"; proxy != want {
		t.Errorf("GOPROXY = %q, want %q", proxy, want)
	}
	if got, _ := envValue(f.calls[0].cmd.Env, "GOMODCACHE"); got != filepath.Join(work, "modcache") {
		t.Errorf("GOMODCACHE = %q, want the private cache", got)
	}
}

func TestUserCacheProxyFindsTheCacheOfTheEnvironment(t *testing.T) {
	root := t.TempDir()
	download := func(mod string) string {
		d := filepath.Join(mod, "cache", "download")
		if err := os.MkdirAll(d, 0o750); err != nil {
			t.Fatal(err)
		}
		return d
	}
	gopath, home := filepath.Join(root, "gopath"), filepath.Join(root, "home")
	want := map[string]string{
		"gopath": download(filepath.Join(gopath, "pkg", "mod")),
		"home":   download(filepath.Join(home, "go", "pkg", "mod")),
	}
	t.Setenv("HOME", home)
	get := func(env map[string]string) func(string) string { return func(k string) string { return env[k] } }

	if got := userCacheProxy(get(map[string]string{"GOPATH": gopath + string(filepath.ListSeparator) + "/other"})); got != want["gopath"] {
		t.Errorf("GOPATH: got %q, want %q", got, want["gopath"])
	}
	if got := userCacheProxy(get(nil)); got != want["home"] {
		t.Errorf("home: got %q, want %q", got, want["home"])
	}
	if got := userCacheProxy(get(map[string]string{"GOMODCACHE": filepath.Join(root, "a,b")})); got != "" {
		t.Errorf("missing cache: got %q, want none", got)
	}
	comma := download(filepath.Join(root, "c,d"))
	if got := userCacheProxy(get(map[string]string{"GOMODCACHE": filepath.Join(root, "c,d")})); got != "" {
		t.Errorf("comma in %q: got %q, want none", comma, got)
	}
	t.Setenv("HOME", "")
	if got := userCacheProxy(get(nil)); got != "" {
		t.Errorf("no home: got %q, want none", got)
	}
	file := filepath.Join(root, "file")
	if err := os.MkdirAll(filepath.Join(file, "cache"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(file, "cache", "download"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := userCacheProxy(get(map[string]string{"GOMODCACHE": file})); got != "" {
		t.Errorf("file: got %q, want none", got)
	}
}
