package workspace

import (
	"errors"
	"io/fs"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/language"
	"github.com/pedromvgomes/toleo/internal/language/languagetest"
	"github.com/pedromvgomes/toleo/internal/language/typescript"
)

func gomod(modulePath string, requires ...string) *fstest.MapFile {
	var b strings.Builder
	b.WriteString("module " + modulePath + "\n\ngo 1.27.4\n")
	for _, r := range requires {
		version := "v1.0.0"
		if strings.HasSuffix(r, "/v2") {
			version = "v2.0.0"
		}
		b.WriteString("\nrequire " + r + " " + version + "\n")
	}
	return &fstest.MapFile{Data: []byte(b.String())}
}

func cfgOf(dirs ...string) config.Config {
	var cfg config.Config
	for _, d := range dirs {
		cfg.Modules = append(cfg.Modules, config.Module{Path: d})
	}
	return cfg
}

func dirs(ms []*Module) []string {
	out := []string{}
	for _, m := range ms {
		out = append(out, m.Dir)
	}
	return out
}

// diamond is libs/a <- libs/b <- services/c, with services/c also requiring libs/a.
func diamond() fstest.MapFS {
	return fstest.MapFS{
		"libs/a/go.mod":     gomod("example.com/r/libs/a"),
		"libs/b/go.mod":     gomod("example.com/r/libs/b", "example.com/r/libs/a"),
		"services/c/go.mod": gomod("example.com/r/services/c", "example.com/r/libs/a", "example.com/r/libs/b"),
	}
}

func mustLoad(t *testing.T, fsys fs.FS, cfg config.Config) *Workspace {
	t.Helper()
	w, err := Load(fsys, cfg)
	if err != nil {
		t.Fatal(err)
	}
	return w
}

func TestLoadReadsModuleFields(t *testing.T) {
	fsys := fstest.MapFS{
		"libs/a/go.mod": {Data: []byte(`module example.com/r/libs/a

go 1.27.4

require (
	example.com/other v1.2.3
	example.com/ind v0.1.0 // indirect
)

replace example.com/other => ../other

replace example.com/ind v0.1.0 => example.com/fork v0.2.0
`)},
	}
	cfg := config.Config{Modules: []config.Module{{Path: "libs/a", TagPrefix: "libs/a/", FloatMajor: true}}}
	w := mustLoad(t, fsys, cfg)
	want := &Module{
		Dir:          "libs/a",
		Name:         "example.com/r/libs/a",
		PinnedMajor:  1,
		ManifestPath: "libs/a/go.mod",
		GoVersion:    "1.27.4",
		Toolchain:    &language.Toolchain{Name: "go", Version: "1.27.4"},
		Requires: []Require{
			{Path: "example.com/other", Version: "v1.2.3", Exact: true},
			{Path: "example.com/ind", Version: "v0.1.0", Indirect: true, Exact: true},
		},
		Replaces: []Replace{
			{OldPath: "example.com/other", NewPath: "../other"},
			{OldPath: "example.com/ind", OldVersion: "v0.1.0", NewPath: "example.com/fork", NewVersion: "v0.2.0"},
		},
		Config: cfg.Modules[0],
	}
	if len(w.Modules) != 1 || !reflect.DeepEqual(w.Modules[0], want) {
		t.Errorf("modules mismatch : got %#v, want %#v", w.Modules, want)
	}
	if w.Module("libs/a") != w.Modules[0] || w.Module("nope") != nil {
		t.Error("Module does not look modules up by directory")
	}
}

func TestLoadWithoutGoDirectiveLeavesGoVersionEmpty(t *testing.T) {
	fsys := fstest.MapFS{"go.mod": {Data: []byte("module example.com/r\n")}}
	w := mustLoad(t, fsys, cfgOf("."))
	if w.Modules[0].GoVersion != "" || w.Modules[0].Dir != "." {
		t.Errorf("got %#v", w.Modules[0])
	}
}

func TestLoadBuildsEdgesBetweenWorkspaceModulesOnly(t *testing.T) {
	fsys := diamond()
	fsys["libs/a/go.mod"] = gomod("example.com/r/libs/a", "github.com/external/lib")
	w := mustLoad(t, fsys, cfgOf("services/c", "libs/b", "libs/a"))

	var got [][2]string
	for _, e := range w.Edges {
		got = append(got, [2]string{e.Dependent.Dir, e.Dependency.Dir})
	}
	want := [][2]string{
		{"libs/b", "libs/a"},
		{"services/c", "libs/a"},
		{"services/c", "libs/b"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("edges mismatch : got %v, want %v", got, want)
	}
	a, b, c := w.Module("libs/a"), w.Module("libs/b"), w.Module("services/c")
	if g := dirs(w.Dependencies(a)); len(g) != 0 {
		t.Errorf("libs/a has dependencies %v, want none", g)
	}
	if g := dirs(w.Dependencies(c)); !reflect.DeepEqual(g, []string{"libs/a", "libs/b"}) {
		t.Errorf("Dependencies(c) = %v", g)
	}
	if g := dirs(w.DirectDependents(a)); !reflect.DeepEqual(g, []string{"libs/b", "services/c"}) {
		t.Errorf("DirectDependents(a) = %v", g)
	}
	if g := dirs(w.DirectDependents(b)); !reflect.DeepEqual(g, []string{"services/c"}) {
		t.Errorf("DirectDependents(b) = %v", g)
	}
}

func TestLoadMatchesModulePathsIncludingMajorSuffix(t *testing.T) {
	fsys := fstest.MapFS{
		"libs/a/go.mod": gomod("example.com/r/libs/a/v2"),
		"libs/b/go.mod": gomod("example.com/r/libs/b", "example.com/r/libs/a"),
		"libs/c/go.mod": gomod("example.com/r/libs/c", "example.com/r/libs/a/v2"),
	}
	w := mustLoad(t, fsys, cfgOf("libs/a", "libs/b", "libs/c"))
	if len(w.Edges) != 1 || w.Edges[0].Dependent.Dir != "libs/c" || w.Edges[0].Dependency.Dir != "libs/a" {
		t.Errorf("edges = %#v, want only libs/c -> libs/a", w.Edges)
	}
}

func TestLoadRecordsEachModulesMajor(t *testing.T) {
	fsys := fstest.MapFS{
		"libs/a/go.mod": gomod("example.com/r/libs/a/v2"),
		"libs/b/go.mod": gomod("example.com/r/libs/b"),
	}
	w := mustLoad(t, fsys, cfgOf("libs/a", "libs/b"))
	if a, b := w.Module("libs/a").Major(), w.Module("libs/b").Major(); a != 2 || b != 1 {
		t.Errorf("majors = %d, %d, want 2, 1", a, b)
	}
}

func TestLoadIgnoresSelfRequiresAndCountsRepeatedRequiresOnce(t *testing.T) {
	fsys := fstest.MapFS{
		"a/go.mod": gomod("example.com/a"),
		"b/go.mod": {Data: []byte("module example.com/b\n\nrequire example.com/b v1.0.0\n\nrequire example.com/a v1.0.0\n\nrequire example.com/a v1.1.0\n")},
	}
	w := mustLoad(t, fsys, cfgOf("a", "b"))
	if len(w.Edges) != 1 {
		t.Errorf("edges = %#v, want a single edge b -> a", w.Edges)
	}
}

func TestLoadNamesAListedModuleWithoutGoMod(t *testing.T) {
	fsys := diamond()
	_, err := Load(fsys, cfgOf("libs/a", "libs/missing"))
	if err == nil || !strings.Contains(err.Error(), "libs/missing") || !strings.Contains(err.Error(), "libs/missing/go.mod not found") {
		t.Errorf("err = %v, want it to name libs/missing", err)
	}
}

type failingFS struct{ fstest.MapFS }

func (failingFS) ReadFile(name string) ([]byte, error) { return nil, errors.New("disk on fire") }

func TestLoadReportsReadFailures(t *testing.T) {
	_, err := Load(failingFS{}, cfgOf("libs/a"))
	if err == nil || !strings.Contains(err.Error(), "module libs/a: ") || !strings.Contains(err.Error(), "disk on fire") {
		t.Errorf("err = %v", err)
	}
}

func TestLoadReportsAnUnparsableGoMod(t *testing.T) {
	fsys := fstest.MapFS{"a/go.mod": {Data: []byte("module\n")}}
	_, err := Load(fsys, cfgOf("a"))
	if err == nil || !strings.Contains(err.Error(), "module a: ") || !strings.Contains(err.Error(), "a/go.mod") {
		t.Errorf("err = %v", err)
	}
}

func TestLoadReportsAGoModWithoutModuleDirective(t *testing.T) {
	fsys := fstest.MapFS{"a/go.mod": {Data: []byte("go 1.27.4\n")}}
	_, err := Load(fsys, cfgOf("a"))
	if err == nil || !strings.Contains(err.Error(), "module a: a/go.mod has no module directive") {
		t.Errorf("err = %v", err)
	}
}

func TestLoadRejectsTwoModulesWithTheSamePath(t *testing.T) {
	fsys := fstest.MapFS{
		"a/go.mod": gomod("example.com/same"),
		"b/go.mod": gomod("example.com/same"),
	}
	_, err := Load(fsys, cfgOf("a", "b"))
	if err == nil || !strings.Contains(err.Error(), "a and b both declare the module path example.com/same") {
		t.Errorf("err = %v", err)
	}
}

func TestLoadReportsEveryProblemTogether(t *testing.T) {
	_, err := Load(fstest.MapFS{}, cfgOf("x", "y"))
	if err == nil || !strings.Contains(err.Error(), "module x:") || !strings.Contains(err.Error(), "module y:") {
		t.Errorf("err = %v, want both modules named", err)
	}
}

func TestDependentsAreTransitiveAndDirectOnesAreNot(t *testing.T) {
	w := mustLoad(t, diamond(), cfgOf("libs/a", "libs/b", "services/c"))
	a := w.Module("libs/a")
	if g := dirs(w.Dependents(a)); !reflect.DeepEqual(g, []string{"libs/b", "services/c"}) {
		t.Errorf("Dependents(a) = %v", g)
	}
	if g := dirs(w.Dependents(w.Module("services/c"))); len(g) != 0 {
		t.Errorf("Dependents(c) = %v, want none", g)
	}
	// libs/a <- libs/b <- libs/d is a chain, so libs/d reaches libs/a only transitively.
	fsys := diamond()
	fsys["libs/d/go.mod"] = gomod("example.com/r/libs/d", "example.com/r/services/c")
	w = mustLoad(t, fsys, cfgOf("libs/a", "libs/b", "services/c", "libs/d"))
	if g := dirs(w.Dependents(w.Module("libs/a"))); !reflect.DeepEqual(g, []string{"libs/b", "libs/d", "services/c"}) {
		t.Errorf("Dependents(a) = %v", g)
	}
	if g := dirs(w.DirectDependents(w.Module("libs/a"))); !reflect.DeepEqual(g, []string{"libs/b", "services/c"}) {
		t.Errorf("DirectDependents(a) = %v", g)
	}
}

func TestDependentsExcludeTheModuleOnACycle(t *testing.T) {
	fsys := fstest.MapFS{
		"a/go.mod": gomod("example.com/a", "example.com/b"),
		"b/go.mod": gomod("example.com/b", "example.com/a"),
	}
	w := mustLoad(t, fsys, cfgOf("a", "b"))
	if g := dirs(w.Dependents(w.Module("a"))); !reflect.DeepEqual(g, []string{"b"}) {
		t.Errorf("Dependents(a) = %v, want [b]", g)
	}
}

func TestDependenciesAreOrderedByDirectoryNotByRequireOrder(t *testing.T) {
	fsys := fstest.MapFS{
		"a/go.mod": gomod("example.com/r/a"),
		"b/go.mod": gomod("example.com/r/b"),
		"c/go.mod": gomod("example.com/r/c"),
		"z/go.mod": gomod("example.com/r/z", "example.com/r/c", "example.com/r/a", "example.com/r/b"),
	}
	w := mustLoad(t, fsys, cfgOf("z", "c", "b", "a"))
	if got, want := dirs(w.Dependencies(w.Module("z"))), []string{"a", "b", "c"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("Dependencies(z) = %v, want %v", got, want)
	}
	if got, want := dirs(w.DirectDependents(w.Module("a"))), []string{"z"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("DirectDependents(a) = %v, want %v", got, want)
	}
}

func TestLoadFailsForALanguageWithoutALoader(t *testing.T) {
	cfg := config.Config{Modules: []config.Module{{Path: "a", Language: "nolang"}}}
	_, err := Load(fstest.MapFS{}, cfg)
	if err == nil || !strings.Contains(err.Error(), `module a: no loader for language "nolang"`) {
		t.Errorf("err = %v, want the missing loader named", err)
	}
}

func TestLoadLinksRequirementsWithinOneLanguageOnly(t *testing.T) {
	languagetest.Use(t, languagetest.Stub{Requires: []string{"example.com/r/go"}}, languagetest.Stub{})
	fsys := fstest.MapFS{"go/go.mod": gomod("example.com/r/go", "stub/lib")}
	cfg := config.Config{Modules: []config.Module{
		{Path: "go"},
		{Path: "stub/lib", Language: languagetest.StubName},
	}}
	w := mustLoad(t, fsys, cfg)
	if len(w.Edges) != 0 {
		t.Errorf("edges = %#v, want none across languages", w.Edges)
	}
}

func TestLoadLinksStubModulesAndPinsNoMajor(t *testing.T) {
	languagetest.Use(t, languagetest.Stub{Requires: []string{"b"}})
	cfg := config.Config{Modules: []config.Module{
		{Path: "a", Language: languagetest.StubName},
		{Path: "b", Language: languagetest.StubName},
	}}
	w := mustLoad(t, fstest.MapFS{}, cfg)
	if len(w.Edges) != 1 || w.Edges[0].Dependent.Dir != "a" || w.Edges[0].Dependency.Dir != "b" {
		t.Fatalf("edges = %#v, want a -> b", w.Edges)
	}
	a := w.Module("a")
	if a.Major() != 0 || a.ManifestPath != "" || a.Name != "a" {
		t.Errorf("stub module = %#v, want name a, major 0 and no manifest", a)
	}
}

func TestLoadRejectsANameTwoLanguagesShare(t *testing.T) {
	languagetest.Use(t, languagetest.Stub{})
	fsys := fstest.MapFS{"x/go.mod": gomod("shared")}
	cfg := config.Config{Modules: []config.Module{
		{Path: "x"},
		{Path: "shared", Language: languagetest.StubName},
	}}
	_, err := Load(fsys, cfg)
	if err == nil || !strings.Contains(err.Error(), "both declare") {
		t.Errorf("err = %v, want a name collision", err)
	}
}

func TestLoadLinksRequirementsWithinOneRootOnly(t *testing.T) {
	languagetest.Use(t, typescript.Loader{})
	// api/p/x is listed; web has a package of the same name that is not.
	fsys := fstest.MapFS{}
	for name, content := range map[string]string{
		"api/package.json":      `{"workspaces":["p/*"]}`,
		"api/package-lock.json": `{}`,
		"api/p/x/package.json":  `{"name":"x"}`,
		"api/p/y/package.json":  `{"name":"y","dependencies":{"x":"^1.0.0"}}`,
		"web/package.json":      `{"workspaces":["p/*"]}`,
		"web/package-lock.json": `{}`,
		"web/p/x/package.json":  `{"name":"x"}`,
		"web/p/m/package.json":  `{"name":"m","dependencies":{"x":"^1.0.0"}}`,
	} {
		fsys[name] = &fstest.MapFile{Data: []byte(content)}
	}
	cfg := config.Config{Modules: []config.Module{
		{Path: "api/p/x", Language: config.LanguageTypeScript},
		{Path: "api/p/y", Language: config.LanguageTypeScript},
		{Path: "web/p/m", Language: config.LanguageTypeScript, BumpOn: config.BumpOn{Modules: []string{"api/p/x"}}},
	}}
	w := mustLoad(t, fsys, cfg)
	if len(w.Edges) != 1 || w.Edges[0].Dependent.Dir != "api/p/y" || w.Edges[0].Dependency.Dir != "api/p/x" {
		t.Errorf("edges = %#v, want api/p/y -> api/p/x alone", w.Edges)
	}
	err := w.Validate()
	if want := "module web/p/m: bump_on api/p/x is not a direct dependency"; err == nil || !strings.Contains(err.Error(), want) {
		t.Errorf("Validate = %v, want %q", err, want)
	}
}

func TestLoadReportsALoaderError(t *testing.T) {
	_, err := Load(fstest.MapFS{}, cfgOf("missing"))
	if err == nil || !strings.Contains(err.Error(), "missing/go.mod not found") {
		t.Errorf("err = %v", err)
	}
}

func TestModuleReportsItsLanguageAndItsUnit(t *testing.T) {
	languagetest.Use(t, languagetest.Stub{Requires: []string{"x"}})
	fsys := fstest.MapFS{"libs/a/go.mod": gomod("example.com/a")}
	cfg := config.Config{Modules: []config.Module{
		{Path: "libs/a", Language: config.LanguageGo, Distribution: config.DistributionAssets},
		{Path: "libs/s", Language: languagetest.StubName, Distribution: config.DistributionTag},
	}}
	w := mustLoad(t, fsys, cfg)
	a, s := w.Module("libs/a"), w.Module("libs/s")
	if a.Language() != config.LanguageGo || s.Language() != languagetest.StubName {
		t.Errorf("languages = %q, %q", a.Language(), s.Language())
	}
	want := language.Unit{Dir: "libs/a", Name: "example.com/a", Version: "v1.2.0", Language: config.LanguageGo, Distribution: config.DistributionAssets}
	if got := a.Unit("v1.2.0"); got != want {
		t.Errorf("unit = %+v, want %+v", got, want)
	}
	if got := s.Unit(""); got.Name != "libs/s" || got.Language != languagetest.StubName || got.Version != "" {
		t.Errorf("stub unit = %+v", got)
	}
	if !s.Requires[0].Exact {
		t.Errorf("requires = %+v, want an exact requirement", s.Requires)
	}
}

func TestRequirementsAreTransitiveAndOrderedByDirectory(t *testing.T) {
	w := mustLoad(t, diamond(), cfgOf("libs/a", "libs/b", "services/c"))
	if g := dirs(w.Requirements(w.Module("services/c"))); !reflect.DeepEqual(g, []string{"libs/a", "libs/b"}) {
		t.Errorf("Requirements(c) = %v, want [libs/a libs/b]", g)
	}
	if g := dirs(w.Requirements(w.Module("libs/b"))); !reflect.DeepEqual(g, []string{"libs/a"}) {
		t.Errorf("Requirements(b) = %v, want [libs/a]", g)
	}
	fsys := diamond()
	fsys["libs/d/go.mod"] = gomod("example.com/r/libs/d", "example.com/r/services/c")
	w = mustLoad(t, fsys, cfgOf("libs/a", "libs/b", "services/c", "libs/d"))
	if g := dirs(w.Requirements(w.Module("libs/d"))); !reflect.DeepEqual(g, []string{"libs/a", "libs/b", "services/c"}) {
		t.Errorf("Requirements(d) = %v, want a chain through c", g)
	}
}

func TestRequirementsOfAModuleWithNoneIsEmpty(t *testing.T) {
	w := mustLoad(t, diamond(), cfgOf("libs/a", "libs/b", "services/c"))
	if g := dirs(w.Requirements(w.Module("libs/a"))); len(g) != 0 {
		t.Errorf("Requirements(a) = %v, want none", g)
	}
}

func TestRequirementsExcludeTheModuleOnACycle(t *testing.T) {
	fsys := fstest.MapFS{
		"a/go.mod": gomod("example.com/a", "example.com/b"),
		"b/go.mod": gomod("example.com/b", "example.com/a"),
	}
	w := mustLoad(t, fsys, cfgOf("a", "b"))
	if g := dirs(w.Requirements(w.Module("a"))); !reflect.DeepEqual(g, []string{"b"}) {
		t.Errorf("Requirements(a) = %v, want [b]", g)
	}
}
