package golang

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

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
	deadline       time.Time
}

// fakeTidy records each run of go mod tidy and lets tidy rewrite the module.
type fakeTidy struct {
	calls []tidyCall
	tidy  func(dir string) ([]byte, error)
	// sumdb answers go env GOSUMDB, which calls does not record.
	sumdb func() ([]byte, error)
}

func (f *fakeTidy) run(ctx context.Context, c language.Cmd) ([]byte, error) {
	if slices.Equal(c.Args, []string{"env", "GOSUMDB"}) {
		if f.sumdb == nil {
			return nil, nil
		}
		return f.sumdb()
	}
	goMod, _ := os.ReadFile(filepath.Join(c.Dir, "go.mod"))
	call := tidyCall{cmd: c, goMod: string(goMod)}
	call.deadline, _ = ctx.Deadline()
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
	env := map[string]string{"GOPROXY": "https://corp.example/proxy", "GONOSUMDB": "corp.example/*"}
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
			"GOSUMDB=sum.golang.org",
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

func TestPinGivesEveryTidyRunOfAReleaseTheSameDeadline(t *testing.T) {
	fsys := tree()
	f := &fakeTidy{}
	if _, err := tidyPrepare(t, fsys, treeConfig(), units(), f, t.TempDir(), nil).Pin(fsys); err != nil {
		t.Fatal(err)
	}
	if len(f.calls) < 2 {
		t.Fatalf("go ran %d times, want several", len(f.calls))
	}
	for i, c := range f.calls {
		if c.deadline.IsZero() || !c.deadline.Equal(f.calls[0].deadline) {
			t.Errorf("run %d: deadline %v, want the pass deadline %v", i, c.deadline, f.calls[0].deadline)
		}
	}
}

func TestPinGivesEveryTidyRunTheGOSUMDBOfTheEnvironment(t *testing.T) {
	fsys := tree()
	f := &fakeTidy{sumdb: func() ([]byte, error) {
		t.Error("go env ran with GOSUMDB in the environment")
		return nil, nil
	}}
	if _, err := tidyPrepare(t, fsys, treeConfig(), units(), f, t.TempDir(), map[string]string{"GOSUMDB": "sum.example+01234567+AbC/d"}).Pin(fsys); err != nil {
		t.Fatal(err)
	}
	if len(f.calls) != 3 {
		t.Fatalf("go ran %d times, want once per unit", len(f.calls))
	}
	for i, c := range f.calls {
		if got, _ := envValue(c.cmd.Env, "GOSUMDB"); got != "sum.example+01234567+AbC/d" {
			t.Errorf("run %d: GOSUMDB = %q", i, got)
		}
	}
}

func TestPinGivesEveryTidyRunTheGOSUMDBThatGoEnvReportsOrTheDefault(t *testing.T) {
	for _, tt := range []struct {
		name, out, want string
		err             error
	}{
		{name: "the value go env -w wrote", out: "off\n", want: "off"},
		{name: "go env fails", out: "off\n", err: errors.New("exit status 1"), want: "sum.golang.org"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			fsys := tree()
			f := &fakeTidy{sumdb: func() ([]byte, error) { return []byte(tt.out), tt.err }}
			if _, err := tidyPrepare(t, fsys, treeConfig(), units(), f, t.TempDir(), nil).Pin(fsys); err != nil {
				t.Fatal(err)
			}
			if len(f.calls) != 3 {
				t.Fatalf("go ran %d times, want once per unit", len(f.calls))
			}
			for i, c := range f.calls {
				if got, _ := envValue(c.cmd.Env, "GOSUMDB"); got != tt.want {
					t.Errorf("run %d: GOSUMDB = %q, want %q", i, got, tt.want)
				}
			}
		})
	}
}

func TestPinRefusesAnUnescapedGOSUMDBURLThatGoEnvReports(t *testing.T) {
	fsys := tree()
	f := &fakeTidy{sumdb: func() ([]byte, error) {
		return []byte("sum.example+01234567+AbC/d https://ci:12/cd@sum.example\n"), nil
	}}
	_, err := tidyPrepare(t, fsys, treeConfig(), units(), f, t.TempDir(), nil).Pin(fsys)
	var oe *output.Error
	if !errors.As(err, &oe) || oe.Code != language.CodeUsage || !strings.HasPrefix(oe.Message, "the URL in GOSUMDB") {
		t.Errorf("err = %v, want the GOSUMDB usage error", err)
	}
	if len(f.calls) != 0 {
		t.Errorf("go mod tidy ran %d times, want none", len(f.calls))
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

// assetsRelease is tree and treeConfig with a module at dir distributed as
// assets and requiring a and b, and the units releasing a, b and it, in level
// order.
func assetsRelease(dir, name string) (fstest.MapFS, config.Config, []language.Unit) {
	fsys := tree()
	fsys[path.Join(dir, "go.mod")] = &fstest.MapFile{Data: []byte("module " + name + "\n\ngo 1.26\n\nrequire (\n\texample.com/a v0.1.0\n\texample.com/b v0.1.0\n)\n")}
	cfg := treeConfig()
	cfg.Modules = append(cfg.Modules, config.Module{Path: dir, Language: config.LanguageGo, Distribution: config.DistributionAssets, TagPrefix: "x/"})
	all := units()
	d := language.Unit{Dir: dir, Name: name, Version: "v0.2.0", Level: 2, Language: config.LanguageGo, Distribution: config.DistributionAssets}
	return fsys, cfg, []language.Unit{all[0], all[1], d}
}

func TestPinTidiesAModuleDistributedAsAssetsWithoutServingOrExemptingIt(t *testing.T) {
	const sums = "example.com/a v0.2.0 h1:z=\nexample.com/ext v1.0.0 h1:x=\n"
	for _, tt := range []struct{ name, dir, module, private string }{
		{name: "a path GOPRIVATE covers", dir: "d", module: "example.com/d", private: "example.com/d"},
		{name: "the repository root", dir: ".", module: "example.com"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			fsys, cfg, us := assetsRelease(tt.dir, tt.module)
			var served []string
			f := &fakeTidy{}
			f.tidy = func(dir string) ([]byte, error) {
				call := f.calls[len(f.calls)-1]
				if nosumdb, _ := envValue(call.cmd.Env, "GONOSUMDB"); nosumdb != strings.TrimSuffix("example.com/a,example.com/b,"+tt.private, ",") {
					t.Errorf("GONOSUMDB = %q", nosumdb)
				}
				proxy, _ := envValue(call.cmd.Env, "GOPROXY")
				root := strings.TrimPrefix(strings.Split(proxy, ",")[0], "file://")
				found, err := filepath.Glob(filepath.Join(root, "example.com", "*", "@v", "*.mod"))
				if err != nil {
					return nil, err
				}
				atRoot, err := filepath.Glob(filepath.Join(root, "example.com", "@v", "*.mod"))
				if err != nil {
					return nil, err
				}
				for _, p := range append(found, atRoot...) {
					rel, _ := filepath.Rel(root, p)
					served = append(served, filepath.ToSlash(rel))
				}
				if strings.Contains(call.goMod, "module "+tt.module+"\n") {
					return appendTo("go.sum", sums)(dir)
				}
				return nil, nil
			}
			changes, err := tidyPrepare(t, fsys, cfg, us, f, t.TempDir(), map[string]string{"GOPRIVATE": tt.private}).Pin(fsys)
			if err != nil {
				t.Fatal(err)
			}
			if len(f.calls) != 3 || !strings.Contains(f.calls[2].goMod, "module "+tt.module+"\n") {
				t.Fatalf("calls = %+v, want a, b and the assets module", f.calls)
			}
			// b's tidy sees a served, and the assets module's sees a and b.
			if want := []string{"example.com/a/@v/v0.2.0.mod", "example.com/a/@v/v0.2.0.mod", "example.com/b/@v/v0.2.0.mod"}; !slices.Equal(served, want) {
				t.Errorf("served %q, want %q", served, want)
			}
			got := changes[len(changes)-1]
			if got.File != path.Join(tt.dir, "go.sum") || string(got.After) != sums {
				t.Errorf("last change = %s %q, want the go.sum of the assets module", got.File, got.After)
			}
		})
	}
}

func TestPinTidiesAReleaseOfOnlyAModuleDistributedAsAssetsWithNothingServed(t *testing.T) {
	fsys, cfg, us := assetsRelease(".", "example.com")
	f := &fakeTidy{}
	if _, err := tidyPrepare(t, fsys, cfg, us[2:], f, t.TempDir(), nil).Pin(fsys); err != nil {
		t.Fatal(err)
	}
	if len(f.calls) != 1 {
		t.Fatalf("go ran %d times, want once", len(f.calls))
	}
	if nosumdb, _ := envValue(f.calls[0].cmd.Env, "GONOSUMDB"); nosumdb != "" || f.calls[0].proxied != "" {
		t.Errorf("GONOSUMDB = %q, proxied = %q, want neither", nosumdb, f.calls[0].proxied)
	}
}

func TestPinRefusesAnUnplannedGoSumLineOfAReleasingModuleInAModuleDistributedAsAssets(t *testing.T) {
	for _, line := range []string{"example.com/a/tools v0.3.0 h1:t=", "example.com/a v0.1.1 h1:z="} {
		fsys, cfg, us := assetsRelease("d", "example.com/d")
		f := &fakeTidy{}
		f.tidy = func(dir string) ([]byte, error) {
			if filepath.Base(dir) != "d" {
				return nil, nil
			}
			return appendTo("go.sum", line+"\n")(dir)
		}
		_, err := tidyPrepare(t, fsys, cfg, us, f, t.TempDir(), nil).Pin(fsys)
		var oe *output.Error
		if !errors.As(err, &oe) || oe.Code != CodeTidy || !strings.Contains(oe.Message, `go mod tidy in d adds "`+line+`"`) {
			t.Errorf("err = %v, want a tidy error naming d and %q", err, line)
		}
	}
}

func TestPinRefusesAModuleDistributedAsAssetsThatRequiresAnother(t *testing.T) {
	fsys := tree()
	cfg := treeConfig()
	cfg.Modules[0].Distribution = config.DistributionAssets
	cfg.Modules[1].Distribution = config.DistributionAssets
	all := units()[:2]
	all[0].Distribution = config.DistributionAssets
	all[1].Distribution = config.DistributionAssets
	for name, us := range map[string][]language.Unit{"a releasing sibling": all, "a sibling not releasing": all[1:]} {
		f := &fakeTidy{}
		_, err := tidyPrepare(t, fsys, cfg, us, f, t.TempDir(), nil).Pin(fsys)
		var oe *output.Error
		if !errors.As(err, &oe) || oe.Code != CodeTidy || !strings.Contains(oe.Message, "b (example.com/b) requires example.com/a") {
			t.Errorf("%s: err = %v, want a tidy error naming b and a", name, err)
		}
		if len(f.calls) != 0 {
			t.Errorf("%s: go ran %d times", name, len(f.calls))
		}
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

func TestPinRefusesARequireOfAModuleDistributedAsAssetsThatTidyAdds(t *testing.T) {
	fsys := tree()
	cfg := treeConfig()
	cfg.Modules[0].Distribution = config.DistributionAssets
	cfg.Modules[2].Distribution = config.DistributionAssets
	us := units()[:1]
	us[0].Distribution = config.DistributionAssets
	f := &fakeTidy{tidy: appendTo("go.mod", "\nrequire example.com/c v0.1.0\n")}
	_, err := tidyPrepare(t, fsys, cfg, us, f, t.TempDir(), nil).Pin(fsys)
	var oe *output.Error
	if !errors.As(err, &oe) || oe.Code != CodeTidy || !strings.Contains(oe.Message, "a (example.com/a) requires example.com/c") {
		t.Errorf("err = %v, want a tidy error naming a and c", err)
	}
}

func TestPinFailsOnAGoModTidyLeavesUnparsable(t *testing.T) {
	fsys := tree()
	f := &fakeTidy{tidy: appendTo("go.mod", "require (\n")}
	_, err := tidyPrepare(t, fsys, treeConfig(), units()[:1], f, t.TempDir(), nil).Pin(fsys)
	if err == nil || !strings.HasPrefix(err.Error(), "tidy a: ") {
		t.Errorf("err = %v, want a parse failure of a", err)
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

func TestPinRedactsAURLInGosDiagnosticsToItsSchemeAndHost(t *testing.T) {
	for _, tt := range []struct{ name, diag, want string }{
		{"userinfo", "reading https://s3cr3t@proxy.example/x/@v/list: 500 Internal Server Error", "reading https://proxy.example/[redacted]: 500 Internal Server Error"},
		{"userinfo holding an @", "reading https://user@s3cr3t:s3cr3t@proxy.example/x: 404 Not Found", "reading https://proxy.example/[redacted]: 404 Not Found"},
		{"path token", "reading https://proxy.example:8080/s3cr3t/x/@v/list: 404 Not Found", "reading https://proxy.example:8080/[redacted]: 404 Not Found"},
		{"query token", "(https://proxy.example?token=s3cr3t@s3cr3t), then", "(https://proxy.example/[redacted]), then"},
		{"quoted", `Get "https://proxy.example/s3cr3t/x": EOF`, `Get "https://proxy.example/[redacted]": EOF`},
		{"no path", "reading https://proxy.example: 404 Not Found", "reading https://proxy.example/[redacted]: 404 Not Found"},
		{"no host", "reading file:///tmp/proxy/x/@v/list: no such file", "reading file:///tmp/proxy/x/@v/list: no such file"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			fsys := tree()
			f := &fakeTidy{tidy: func(string) ([]byte, error) { return []byte(tt.diag), errors.New(tt.diag) }}
			_, err := tidyPrepare(t, fsys, treeConfig(), units()[:1], f, t.TempDir(), nil).Pin(fsys)
			var oe *output.Error
			if !errors.As(err, &oe) || oe.Code != CodeTidy || strings.Contains(oe.Message, "s3cr3t") ||
				strings.Count(oe.Message, tt.want) != 2 {
				t.Errorf("err = %v, want a tidy error holding %q twice", err, tt.want)
			}
		})
	}
}

func TestPinRefusesAGOPROXYEntryWhoseCredentialsAreNotEscaped(t *testing.T) {
	for _, tt := range []struct{ goproxy, index string }{
		{"https://user:pa/ss@proxy.example", "1"},
		{"https://user:12/34@proxy.example", "1"},
		{"https://ok.example/path, https://user:12/34@proxy.example|direct", "2"},
		{"off||https://user:12?34@proxy.example", "3"},
		{"user:12://34@proxy.example", "1"},
		// Nothing precedes the delimiter, so the @ is past an empty host.
		{"file:///srv/pa@ss", "1"},
		// No scheme or no host, so nothing marks where credentials would end.
		{"/srv/tok123", "1"},
		{"https:/tok123", "1"},
		{"https:///tok123", "1"},
		{"tok123", "1"},
	} {
		fsys := tree()
		f := &fakeTidy{}
		_, err := tidyPrepare(t, fsys, treeConfig(), units(), f, t.TempDir(), map[string]string{"GOPROXY": tt.goproxy}).Pin(fsys)
		var oe *output.Error
		// The whole message is compared, so it holds nothing of the entry.
		want := "GOPROXY entry " + tt.index + " is not a valid URL with a scheme and a host: percent-encode any / ? # or @ in its credentials or path"
		if !errors.As(err, &oe) || oe.Code != language.CodeUsage || oe.Message != want || err.Error() != want {
			t.Errorf("GOPROXY %q: err = %v, want the usage error %q", tt.goproxy, err, want)
		}
		if len(f.calls) != 0 {
			t.Errorf("GOPROXY %q: go ran %d times, want none", tt.goproxy, len(f.calls))
		}
	}
}

func TestPinAcceptsAGOPROXYEntryWhoseCredentialsAreEscaped(t *testing.T) {
	fsys := tree()
	f := &fakeTidy{}
	env := map[string]string{"GOPROXY": "https://user:pa%2Fss@proxy.example/go|proxy.example,direct"}
	if _, err := tidyPrepare(t, fsys, treeConfig(), units()[:1], f, t.TempDir(), env).Pin(fsys); err != nil {
		t.Fatal(err)
	}
}

func TestPinAcceptsAGOPROXYEntryThatIsAFileURLOrAnHTTPSURLWithoutItsScheme(t *testing.T) {
	for _, goproxy := range []string{"file:///srv/proxy", "proxy.example", "localhost:8080", "localhost/go"} {
		fsys := tree()
		if _, err := tidyPrepare(t, fsys, treeConfig(), units()[:1], &fakeTidy{}, t.TempDir(), map[string]string{"GOPROXY": goproxy}).Pin(fsys); err != nil {
			t.Errorf("GOPROXY %q: %v", goproxy, err)
		}
	}
}

func TestPinRefusesAGOSUMDBURLWhoseCredentialsAreNotEscaped(t *testing.T) {
	for _, url := range []string{
		"https://ci:ab/cd@sum.example",
		"https://ci:12/cd@sum.example",
		"sum.example/tok123",
		"//sum.example/tok123",
		"https:///tok123",
	} {
		gosumdb := "sum.example+01234567+AbC/d " + url
		fsys := tree()
		f := &fakeTidy{}
		_, err := tidyPrepare(t, fsys, treeConfig(), units(), f, t.TempDir(), map[string]string{"GOSUMDB": gosumdb}).Pin(fsys)
		var oe *output.Error
		// The whole message is compared, so it holds nothing of the value.
		want := "the URL in GOSUMDB is not a valid URL with a scheme and a host: percent-encode any / ? # or @ in its credentials or path"
		if !errors.As(err, &oe) || oe.Code != language.CodeUsage || oe.Message != want || err.Error() != want {
			t.Errorf("GOSUMDB %q: err = %v, want the usage error %q", gosumdb, err, want)
		}
		if len(f.calls) != 0 {
			t.Errorf("GOSUMDB %q: go ran %d times, want none", gosumdb, len(f.calls))
		}
	}
}

func TestPinAcceptsAGOSUMDBWithNoURLOrOneWhoseCredentialsAreEscaped(t *testing.T) {
	for _, gosumdb := range []string{
		"sum.golang.org",
		"off",
		"sum.example+01234567+AbC/d",
		"sum.example+01234567+AbC/d https://ci:ab%2Fcd@sum.example/db",
	} {
		fsys := tree()
		if _, err := tidyPrepare(t, fsys, treeConfig(), units()[:1], &fakeTidy{}, t.TempDir(), map[string]string{"GOSUMDB": gosumdb}).Pin(fsys); err != nil {
			t.Errorf("GOSUMDB %q: %v", gosumdb, err)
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

	const line = "example.com/a v0.2.0 h1:x="
	f = &fakeTidy{tidy: func(dir string) ([]byte, error) {
		if filepath.Base(dir) != "d" {
			return nil, nil
		}
		return appendTo("go.sum", line+"\n")(dir)
	}}
	_, err := tidyPrepare(t, fsys, cfg, us, f, t.TempDir(), nil).Pin(fsys)
	var oe *output.Error
	if !errors.As(err, &oe) || oe.Code != CodeTidy || !strings.Contains(oe.Message, `go mod tidy in d adds "`+line+`"`) ||
		!strings.Contains(oe.Message, "d imports the releasing module example.com/a, which its go.mod did not require") {
		t.Errorf("err = %v, want a tidy error naming d, the line and the unrequired a", err)
	}
}

func TestPinAcceptsOnlyTheGoSumLinesOfReleasingModulesThatTidyAddsAtTheirPlannedVersions(t *testing.T) {
	const unplanned = "releasing module example.com/a other than its planned v0.2.0"
	base := "example.com/a v0.1.0/go.mod h1:base=\n"
	for _, tt := range []struct {
		name, added, refused, why string
	}{
		{name: "planned versions and third-party modules", added: "example.com/a v0.2.0 h1:z=\nexample.com/a v0.2.0/go.mod h1:m=\nexample.com/ext v1.0.0 h1:x=\nnot-a-line\n"},
		{name: "an unplanned version", added: "example.com/a v0.1.1/go.mod h1:m=\n", refused: `"example.com/a v0.1.1/go.mod h1:m="`, why: unplanned},
		{name: "an unplanned version without a hash", added: "example.com/a v0.1.1\n", refused: `"example.com/a v0.1.1"`, why: unplanned},
		{name: "an unplanned module zip", added: "example.com/a v0.1.0 h1:z=\n", refused: `"example.com/a v0.1.0 h1:z="`, why: unplanned},
		{name: "a module under a releasing module's path", added: "example.com/a/tools v0.3.0 h1:t=\n", refused: `"example.com/a/tools v0.3.0 h1:t="`,
			why: "sits under the path of a releasing module, so the checksum database is not consulted for it"},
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
				!strings.Contains(oe.Message, tt.why) {
				t.Errorf("Pin = %+v, %v, want a tidy error naming b, the line and %q", changes, err, tt.why)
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

func TestPinDoesNotReadADirectoryThatHoldsNoFileOfTheRelease(t *testing.T) {
	m := tree()
	m["a/node_modules/x/x.go"] = &fstest.MapFile{Data: []byte("package x\n")}
	m["a/pkg/sub/s.go"] = &fstest.MapFile{Data: []byte("package sub\n")}
	fsys := readDirFailure{MapFS: m, fail: "a/node_modules"}
	f := &fakeTidy{tidy: func(dir string) ([]byte, error) {
		_, err := os.Stat(filepath.Join(dir, "pkg", "sub", "s.go"))
		return nil, err
	}}
	s, err := Stages{}.Prepare(language.PrepareRequest{FS: fsys, Config: treeConfig(), Units: units()[:1], Run: f.run,
		Getenv: noEnv, TempDir: t.TempDir(), Files: func(string) ([]string, error) { return []string{"a/go.mod", "a/pkg/sub/s.go"}, nil }})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Pin(fsys); err != nil {
		t.Errorf("Pin = %v, want the unlisted directory skipped and the listed file copied", err)
	}
}

func TestPinKeepsForSealOnlyTheGoSumsWithALineOfAPlannedVersion(t *testing.T) {
	const ext = "example.com/ext v1.0.0 h1:x=\n"
	const planned = "example.com/a v0.2.0/go.mod h1:m=\n"
	fsys := tree()
	fsys["b/go.sum"] = &fstest.MapFile{Data: []byte(ext)}
	f := &fakeTidy{tidy: func(dir string) ([]byte, error) {
		if filepath.Base(dir) != "c" {
			return nil, nil
		}
		return appendTo("go.sum", ext+planned)(dir)
	}}
	s := tidyPrepare(t, fsys, treeConfig(), units(), f, t.TempDir(), nil)
	if _, err := s.Pin(fsys); err != nil {
		t.Fatal(err)
	}
	if sums := s.(*session).sums; len(sums) != 1 || string(sums["c"]) != ext+planned {
		t.Errorf("sums = %q, want c's alone", sums)
	}
}

func TestPinHidesTheGoSumLinesOfPlannedVersionsFromTidy(t *testing.T) {
	const kept = "example.com/a v0.1.0/go.mod h1:old=\nexample.com/ext v1.0.0 h1:x=\n"
	// A line naming a planned version is hidden even when it holds no hash.
	const base = "example.com/a v0.2.0 h1:z=\nexample.com/a v0.2.0/go.mod h1:m=\nexample.com/a v0.2.0\n" + kept
	fsys := tree()
	fsys["b/go.sum"] = &fstest.MapFile{Data: []byte(base)}
	var seen string
	f := &fakeTidy{tidy: func(dir string) ([]byte, error) {
		if filepath.Base(dir) != "b" {
			return nil, nil
		}
		data, err := os.ReadFile(filepath.Join(dir, "go.sum"))
		seen = string(data)
		return nil, err
	}}
	changes, err := tidyPrepare(t, fsys, treeConfig(), units(), f, t.TempDir(), nil).Pin(fsys)
	if err != nil {
		t.Fatal(err)
	}
	if seen != kept {
		t.Errorf("tidy saw go.sum %q, want %q", seen, kept)
	}
	if got := changes[len(changes)-1]; got.File != "b/go.sum" || string(got.Before) != base || string(got.After) != kept {
		t.Errorf("last change = %s %q -> %q, want b/go.sum from its base content", got.File, got.Before, got.After)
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

func TestPinSuggestsForcingOnlyForAMismatchWithTheChecksumDatabase(t *testing.T) {
	for _, tc := range []struct {
		name, out string
		hint      bool
	}{
		{"database", "verifying module: checksum mismatch\n\tSECURITY ERROR\nThis download does NOT match the one reported by the checksum database.\n", true},
		{"go.sum", "verifying module: checksum mismatch\n\tSECURITY ERROR\nThis download does NOT match an earlier download recorded in go.sum.\n", false},
	} {
		fsys := tree()
		f := &fakeTidy{tidy: func(string) ([]byte, error) { return []byte(tc.out), errors.New("exit status 1") }}
		_, err := tidyPrepare(t, fsys, treeConfig(), units(), f, t.TempDir(), nil).Pin(fsys)
		var oe *output.Error
		if !errors.As(err, &oe) || oe.Code != CodeTidy || strings.Contains(oe.Message, "--force") != tc.hint {
			t.Errorf("%s: err = %v, want a tidy error whose --force hint is %v", tc.name, err, tc.hint)
		}
	}
}
