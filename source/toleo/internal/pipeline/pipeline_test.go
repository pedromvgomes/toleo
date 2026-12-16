package pipeline

import (
	"reflect"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/language/generic"
	"github.com/pedromvgomes/toleo/internal/language/gomod"
	"github.com/pedromvgomes/toleo/internal/language/languagetest"
	"github.com/pedromvgomes/toleo/internal/workspace"
)

func gomodFile(path string, requires ...string) *fstest.MapFile {
	var b strings.Builder
	b.WriteString("module " + path + "\n\ngo 1.24\n")
	for _, r := range requires {
		b.WriteString("\nrequire " + r + " v1.0.0\n")
	}
	return &fstest.MapFile{Data: []byte(b.String())}
}

func load(t *testing.T, cfg config.Config, files fstest.MapFS, dirs ...string) *workspace.Workspace {
	t.Helper()
	languagetest.Use(t, gomod.Loader{})
	for _, d := range dirs {
		cfg.Modules = append(cfg.Modules, config.Module{Path: d})
	}
	ws, err := workspace.Load(files, cfg)
	if err != nil {
		t.Fatal(err)
	}
	return ws
}

func requires(m Model) map[string][]string {
	out := map[string][]string{}
	for _, mod := range m.Modules {
		out[mod.ID] = mod.Requires
	}
	return out
}

func TestFromWorkspaceChainsRequirementsTransitively(t *testing.T) {
	ws := load(t, config.Config{}, fstest.MapFS{
		"a/go.mod": gomodFile("example.com/a"),
		"b/go.mod": gomodFile("example.com/b", "example.com/a"),
		"c/go.mod": gomodFile("example.com/c", "example.com/b"),
	}, "c", "a", "b")
	m, err := FromWorkspace(config.Config{}, ws)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]string{"a": {}, "b": {"a"}, "c": {"a", "b"}}
	if got := requires(m); !reflect.DeepEqual(got, want) {
		t.Errorf("requires = %v, want %v", got, want)
	}
	if got := []string{m.Modules[0].Path, m.Modules[1].Path, m.Modules[2].Path}; !reflect.DeepEqual(got, []string{"a", "b", "c"}) {
		t.Errorf("modules are not ordered by path: %v", got)
	}
}

func TestFromWorkspaceKeepsADiamondsEveryRequirementOnce(t *testing.T) {
	ws := load(t, config.Config{}, fstest.MapFS{
		"a/go.mod": gomodFile("example.com/a"),
		"b/go.mod": gomodFile("example.com/b", "example.com/a"),
		"c/go.mod": gomodFile("example.com/c", "example.com/a"),
		"d/go.mod": gomodFile("example.com/d", "example.com/b", "example.com/c"),
	}, "a", "b", "c", "d")
	m, err := FromWorkspace(config.Config{}, ws)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := requires(m)["d"], []string{"a", "b", "c"}; !reflect.DeepEqual(got, want) {
		t.Errorf("d requires %v, want %v", got, want)
	}
}

func TestFromWorkspaceLeavesIndependentModulesUnordered(t *testing.T) {
	ws := load(t, config.Config{}, fstest.MapFS{
		"x/go.mod": gomodFile("example.com/x"),
		"y/go.mod": gomodFile("example.com/y"),
	}, "x", "y")
	m, err := FromWorkspace(config.Config{}, ws)
	if err != nil {
		t.Fatal(err)
	}
	for id, r := range requires(m) {
		if len(r) != 0 {
			t.Errorf("%s requires %v, want nothing", id, r)
		}
	}
}

func TestFromWorkspaceCarriesBranchAndPermissions(t *testing.T) {
	cfg := config.Config{Pipeline: config.Pipeline{
		DefaultBranch: "trunk",
		Ship:          config.Stage{Permissions: map[string]string{"contents": "write"}},
	}}
	ws := load(t, cfg, fstest.MapFS{"a/go.mod": gomodFile("example.com/a")}, "a")
	m, err := FromWorkspace(cfg, ws)
	if err != nil {
		t.Fatal(err)
	}
	if m.DefaultBranch != "trunk" {
		t.Errorf("DefaultBranch = %q", m.DefaultBranch)
	}
	if want := map[string]string{"contents": "read"}; !reflect.DeepEqual(m.Build, want) {
		t.Errorf("Build = %v, want %v", m.Build, want)
	}
	if want := map[string]string{"contents": "write"}; !reflect.DeepEqual(m.Ship, want) {
		t.Errorf("Ship = %v, want %v", m.Ship, want)
	}
}

func TestFromWorkspaceCarriesTheBot(t *testing.T) {
	ws := func(cfg config.Config) Model {
		w := load(t, cfg, fstest.MapFS{"a/go.mod": gomodFile("example.com/a")}, "a")
		m, err := FromWorkspace(cfg, w)
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	if m := ws(config.Config{}); m.Bot != nil {
		t.Errorf("Bot = %+v, want nil", m.Bot)
	}
	cfg := config.Config{Pipeline: config.Pipeline{Bot: &config.Bot{Environment: "env", IDVariable: "ID", KeySecret: "KEY"}}}
	want := &Bot{Environment: "env", IDVariable: "ID", KeySecret: "KEY"}
	if m := ws(cfg); !reflect.DeepEqual(m.Bot, want) {
		t.Errorf("Bot = %+v, want %+v", m.Bot, want)
	}
}

func TestFromWorkspaceNamesTheToolchainOfEachModule(t *testing.T) {
	languagetest.Use(t, gomod.Loader{}, generic.Loader{})
	cfg := config.Config{}
	cfg.Modules = []config.Module{{Path: "a"}, {Path: "docs", Language: config.LanguageGeneric}}
	ws, err := workspace.Load(fstest.MapFS{"a/go.mod": gomodFile("example.com/a")}, cfg)
	if err != nil {
		t.Fatal(err)
	}
	m, err := FromWorkspace(cfg, ws)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, mod := range m.Modules {
		got[mod.ID] = mod.Toolchain
	}
	if want := map[string]string{"a": "go", "docs": ""}; !reflect.DeepEqual(got, want) {
		t.Errorf("toolchains = %v, want %v", got, want)
	}
}

func TestFromWorkspaceRejectsTwoPathsWithOneID(t *testing.T) {
	ws := load(t, config.Config{}, fstest.MapFS{
		"a/b/go.mod": gomodFile("example.com/ab1"),
		"a-b/go.mod": gomodFile("example.com/ab2"),
	}, "a/b", "a-b")
	_, err := FromWorkspace(config.Config{}, ws)
	if err == nil || !strings.Contains(err.Error(), `"a-b"`) || !strings.Contains(err.Error(), "a/b") {
		t.Errorf("err = %v, want a collision naming both paths and the id", err)
	}
}

func TestSlug(t *testing.T) {
	for path, want := range map[string]string{
		"source/toleo":  "source-toleo",
		"libs/A_b.c":    "libs-a-b-c",
		"//x//":         "x",
		".":             "root",
		"services/api2": "services-api2",
		"é":             "root",
		"-a--b-":        "a-b",
		"a z/0 9":       "a-z-0-9",
		"az09":          "az09",
	} {
		if got := Slug(path); got != want {
			t.Errorf("Slug(%q) = %q, want %q", path, got, want)
		}
	}
}

func TestFromWorkspaceChainsModulesByModulePathWhenItDiffersFromTheDirectory(t *testing.T) {
	languagetest.Use(t, gomod.Loader{})
	cfg := config.Config{Modules: []config.Module{
		{Path: "go"},
		{Path: "runner"},
	}}
	ws, err := workspace.Load(fstest.MapFS{
		"go/go.mod":     gomodFile("go.example.dev/hatua"),
		"runner/go.mod": gomodFile("go.example.dev/hatua/runner", "go.example.dev/hatua"),
	}, cfg)
	if err != nil {
		t.Fatal(err)
	}
	m, err := FromWorkspace(cfg, ws)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]string{"go": {}, "runner": {"go"}}
	if got := requires(m); !reflect.DeepEqual(got, want) {
		t.Errorf("requires = %v, want %v", got, want)
	}
}
