package golang

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/git"
	"github.com/pedromvgomes/toleo/internal/git/gittest"
	"github.com/pedromvgomes/toleo/internal/language"
	"github.com/pedromvgomes/toleo/internal/output"
	"github.com/pedromvgomes/toleo/internal/platform/githubactions"
)

// resolveRepo is a repository whose module libs/a is planned at v0.2.0.
func resolveRepo(t *testing.T) *gittest.Repo {
	t.Helper()
	r := gittest.NewRepo(t)
	r.Write("libs/a/go.mod", "module example.com/a\n\ngo 1.22\n")
	r.Write("libs/a/a.go", "package a\n")
	r.Commit("feat: a", ".")
	return r
}

func plannedA() []language.Unit {
	return []language.Unit{{Dir: "libs/a", Name: "example.com/a", Version: "v0.2.0", Language: config.LanguageGo, Distribution: config.DistributionRegistry}}
}

// resolveDeps are the process boundaries of the operating system, with temporary
// directories under a directory of the test's own.
func resolveDeps(t *testing.T, run git.Runner) language.ResolveDeps {
	t.Helper()
	base := t.TempDir()
	return language.ResolveDeps{
		Run:      run,
		MkdirAll: os.MkdirAll,
		MkdirTemp: func(_, pattern string) (string, error) {
			return os.MkdirTemp(base, pattern)
		},
		TempDir: func() string { return base },
		Abs:     filepath.Abs,
	}
}

type seen struct {
	Name, Version, Dir string
	Files              []string
	In                 string
}

func runResolve(t *testing.T, r *gittest.Repo, d language.ResolveDeps, env map[string]string, dir string, fx output.Effects, units []language.Unit) ([]language.EnvVar, []seen, error) {
	t.Helper()
	var got []seen
	vars, err := Stages{}.Resolve(language.ResolveRequest{
		Config: config.Config{}, Units: units, Root: r.Path(), Dir: dir, Effects: fx, Deps: d,
		Getenv:  func(k string) string { return env[k] },
		TempDir: env[githubactions.TempDirVar],
		Serve: func(s language.Served, in string) {
			got = append(got, seen{s.Name, s.Version, s.Dir, s.Files, in})
		},
	})
	return vars, got, err
}

func TestResolveSeedsTheProxyAndSetsTheEnvironment(t *testing.T) {
	r := resolveRepo(t)
	d := resolveDeps(t, r.Runner())
	proxy := filepath.Join(t.TempDir(), "proxy")
	vars, got, err := runResolve(t, r, d, map[string]string{"GOPROXY": "https://corp.example,direct"}, proxy, output.Real{}, plannedA())
	if err != nil {
		t.Fatal(err)
	}
	want := []language.EnvVar{
		{Key: "GOWORK", Value: "off"},
		{Key: "GOFLAGS", Value: "-mod=mod"},
		{Key: "GOPROXY", Value: "file://" + filepath.ToSlash(proxy) + ",https://corp.example,direct"},
		{Key: "GONOSUMDB", Value: "example.com/a"},
	}
	if !reflect.DeepEqual(vars, want) {
		t.Errorf("env = %+v, want %+v", vars, want)
	}
	files := []string{
		"example.com/a/@v/v0.2.0.info", "example.com/a/@v/v0.2.0.mod", "example.com/a/@v/v0.2.0.zip", "example.com/a/@v/list",
	}
	if len(got) != 1 || !reflect.DeepEqual(got[0], seen{"example.com/a", "v0.2.0", "libs/a", files, proxy}) {
		t.Errorf("served = %+v", got)
	}
	for _, f := range files {
		if _, err := os.Stat(filepath.Join(proxy, filepath.FromSlash(f))); err != nil {
			t.Error(err)
		}
	}
}

func TestResolveServesNothingWhenNothingResolvesFromARegistry(t *testing.T) {
	r := resolveRepo(t)
	asset := plannedA()
	asset[0].Distribution = config.DistributionAssets
	for _, us := range [][]language.Unit{nil, asset} {
		vars, got, err := runResolve(t, r, resolveDeps(t, r.Runner()), nil, "", output.Real{}, us)
		if err != nil || len(got) != 0 || !reflect.DeepEqual(vars, []language.EnvVar{{Key: "GOWORK", Value: "off"}}) {
			t.Errorf("vars = %+v, served = %+v, err = %v; want GOWORK=off alone", vars, got, err)
		}
	}
}

func TestResolveChoosesTheProxyDirectory(t *testing.T) {
	r := resolveRepo(t)
	runnerTemp := t.TempDir()
	tests := []struct {
		name      string
		env       map[string]string
		flag      string
		wantDir   func(d language.ResolveDeps) string
		wantProxy bool
	}{
		{"runner temp", map[string]string{githubactions.TempDirVar: runnerTemp}, "", func(language.ResolveDeps) string { return filepath.Join(runnerTemp, "toleo-proxy") }, true},
		{"relative flag", nil, "rel-proxy", func(language.ResolveDeps) string { return filepath.Join(r.Path(), "rel-proxy") }, true},
		{"new temporary directory", nil, "", nil, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d := resolveDeps(t, r.Runner())
			// The relative flag is resolved against the repository root.
			d.Abs = func(name string) (string, error) {
				if !filepath.IsAbs(name) {
					name = filepath.Join(r.Path(), strings.TrimPrefix(name, r.Path()))
				}
				return name, nil
			}
			vars, got, err := runResolve(t, r, d, tt.env, tt.flag, output.Real{}, plannedA())
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != 1 {
				t.Fatalf("served = %+v", got)
			}
			if tt.wantDir != nil {
				if got[0].In != tt.wantDir(d) {
					t.Errorf("dir = %s, want %s", got[0].In, tt.wantDir(d))
				}
			} else if filepath.Dir(got[0].In) != d.TempDir() || !strings.HasPrefix(filepath.Base(got[0].In), "toleo-proxy-") {
				t.Errorf("dir = %s, want a toleo-proxy- directory in %s", got[0].In, d.TempDir())
			}
			if !slices.ContainsFunc(vars, func(v language.EnvVar) bool {
				return v.Key == "GOPROXY" && strings.HasSuffix(v.Value, ","+DefaultGOPROXY)
			}) {
				t.Errorf("vars = %+v, want GOPROXY in front of the default", vars)
			}
		})
	}
}

func TestResolveInADryRunCreatesNothingAndSetsNoProxyForATemporaryDirectory(t *testing.T) {
	r := resolveRepo(t)
	d := resolveDeps(t, r.Runner())
	fx := output.NewDryRun(io.Discard)
	vars, got, err := runResolve(t, r, d, nil, "", fx, plannedA())
	if err != nil {
		t.Fatal(err)
	}
	if entries, _ := os.ReadDir(d.TempDir()); len(entries) != 0 {
		t.Errorf("a dry run created %v", entries)
	}
	if slices.ContainsFunc(vars, func(v language.EnvVar) bool { return v.Key == "GOPROXY" }) {
		t.Errorf("vars = %+v, want no GOPROXY: the proxy directory does not exist", vars)
	}
	if len(got) != 1 || !strings.HasSuffix(got[0].In, "toleo-proxy-*") {
		t.Errorf("served = %+v, want the pattern of the temporary directory", got)
	}
	if want := 2; len(fx.Descriptions()) != want {
		t.Errorf("steps = %v, want %d", fx.Descriptions(), want)
	}
}

// failOn returns run, failing the git command that has the argument arg.
func failOn(run git.Runner, arg string) git.Runner {
	return func(dir string, args ...string) ([]byte, error) {
		if slices.Contains(args, arg) {
			return nil, errors.New("boom")
		}
		return run(dir, args...)
	}
}

func TestResolveFailures(t *testing.T) {
	r := resolveRepo(t)
	boom := errors.New("boom")
	tests := []struct {
		name  string
		deps  func(t *testing.T) language.ResolveDeps
		units []language.Unit
		dir   string
		want  string
	}{
		{"HEAD does not resolve", func(t *testing.T) language.ResolveDeps {
			return resolveDeps(t, func(string, ...string) ([]byte, error) { return nil, boom })
		}, plannedA(), "", "boom"},
		{"commit time cannot be read", func(t *testing.T) language.ResolveDeps {
			return resolveDeps(t, failOn(r.Runner(), "--format=%ct"))
		}, plannedA(), "", "commit time of"},
		{"commit time is not a number", func(t *testing.T) language.ResolveDeps {
			return resolveDeps(t, func(dir string, args ...string) ([]byte, error) {
				if slices.Contains(args, "--format=%ct") {
					return []byte("yesterday\n"), nil
				}
				return r.Runner()(dir, args...)
			})
		}, plannedA(), "", "commit time of"},
		{"go.mod is not at HEAD", func(t *testing.T) language.ResolveDeps { return resolveDeps(t, r.Runner()) },
			[]language.Unit{{Dir: "libs/z", Name: "example.com/z", Version: "v0.1.0"}}, "", "libs/z/go.mod"},
		{"module path cannot be escaped", func(t *testing.T) language.ResolveDeps { return resolveDeps(t, r.Runner()) },
			[]language.Unit{{Dir: "libs/a", Name: "example.com/a b", Version: "v0.1.0"}}, "", "proxy files of"},
		{"directory cannot be made absolute", func(t *testing.T) language.ResolveDeps {
			d := resolveDeps(t, r.Runner())
			d.Abs = func(string) (string, error) { return "", boom }
			return d
		}, plannedA(), "relative", "proxy directory relative"},
		{"directory holds a comma", func(t *testing.T) language.ResolveDeps { return resolveDeps(t, r.Runner()) },
			plannedA(), "/tmp/a,b", "comma or a pipe"},
		{"directory cannot be created", func(t *testing.T) language.ResolveDeps {
			d := resolveDeps(t, r.Runner())
			d.MkdirAll = func(string, os.FileMode) error { return boom }
			return d
		}, plannedA(), "/tmp/never-created", "create proxy directory"},
		{"tree cannot be archived", func(t *testing.T) language.ResolveDeps {
			return resolveDeps(t, failOn(r.Runner(), "archive"))
		}, plannedA(), "", "git"},
		{"proxy cannot be seeded", func(t *testing.T) language.ResolveDeps {
			d := resolveDeps(t, r.Runner())
			d.MkdirAll = func(string, os.FileMode) error { return nil }
			return d
		}, plannedA(), filepath.Join(t.TempDir(), "missing"), "seed proxy"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, _, err := runResolve(t, r, tt.deps(t), nil, tt.dir, output.Real{}, tt.units)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %v, want it to contain %q", err, tt.want)
			}
		})
	}
}

func TestResolveFailsWhenTheCommandLineAndTheStepFail(t *testing.T) {
	r := resolveRepo(t)
	fx := failingEffects{}
	_, _, err := runResolve(t, r, resolveDeps(t, r.Runner()), nil, filepath.Join(t.TempDir(), "p"), fx, plannedA())
	if err == nil || !strings.Contains(err.Error(), "create proxy directory") {
		t.Errorf("err = %v", err)
	}
}

// failingEffects fails every step it is asked to do.
type failingEffects struct{}

func (failingEffects) Do(string, func() error) error { return errors.New("refused") }

func TestProxyFilesEscapePathAndVersion(t *testing.T) {
	got, err := proxyFiles("example.com/Upper", "v1.0.0-RC")
	want := []string{
		"example.com/!upper/@v/v1.0.0-!r!c.info",
		"example.com/!upper/@v/v1.0.0-!r!c.mod",
		"example.com/!upper/@v/v1.0.0-!r!c.zip",
		"example.com/!upper/@v/list",
	}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("proxyFiles = %v, %v", got, err)
	}
	if _, err := proxyFiles("example.com/a b", "v1.0.0"); err == nil {
		t.Error("invalid path: no error")
	}
	if _, err := proxyFiles("example.com/a", "v1.0.0+!"); err == nil {
		t.Error("invalid version: no error")
	}
}

func TestFileURLRootsEveryPath(t *testing.T) {
	for in, want := range map[string]string{"/tmp/proxy": "file:///tmp/proxy", "C:/proxy": "file:///C:/proxy"} {
		if got := fileURL(in); got != want {
			t.Errorf("fileURL(%q) = %q, want %q", in, got, want)
		}
	}
}
