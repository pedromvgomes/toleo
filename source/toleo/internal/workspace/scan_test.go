package workspace

import (
	"errors"
	"io/fs"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/pedromvgomes/toleo/internal/config"
)

func empty() *fstest.MapFile { return &fstest.MapFile{} }

func TestScanFindsNestedModulesSortedAndSkipsTheRest(t *testing.T) {
	fsys := fstest.MapFS{
		"go.mod":                      empty(),
		"libs/b/go.mod":               empty(),
		"libs/a/go.mod":               empty(),
		"libs/a/internal/deep/go.mod": empty(),
		"libs/a/vendor/x/go.mod":      empty(),
		"libs/a/testdata/go.mod":      empty(),
		"libs/.hidden/go.mod":         empty(),
		".git/go.mod":                 empty(),
		"tools/scratch/go.mod":        empty(),
		"tools/scratch/sub/go.mod":    empty(),
		"tools/keep/go.mod":           empty(),
		"docs/readme.md":              empty(),
	}
	got, err := Scan(fsys, []string{"tools/scratch/"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{".", "libs/a", "libs/a/internal/deep", "libs/b", "tools/keep"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Scan = %v, want %v", got, want)
	}
}

func TestScanOfATreeWithoutModulesIsEmpty(t *testing.T) {
	got, err := Scan(fstest.MapFS{"a/readme": empty()}, nil)
	if err != nil || len(got) != 0 {
		t.Errorf("Scan = %v, %v", got, err)
	}
}

func TestScanSkipsAGoModDirectoryAndKeepsOnlyFiles(t *testing.T) {
	got, err := Scan(fstest.MapFS{"a/go.mod/x": empty()}, nil)
	if err != nil || len(got) != 0 {
		t.Errorf("Scan = %v, %v", got, err)
	}
}

type walkErrFS struct{ fstest.MapFS }

func (f walkErrFS) ReadDir(name string) ([]fs.DirEntry, error) {
	if name == "sub" {
		return nil, errors.New("unreadable")
	}
	return f.MapFS.ReadDir(name)
}

func TestScanReportsAnUnreadableDirectory(t *testing.T) {
	_, err := Scan(walkErrFS{fstest.MapFS{"sub/go.mod": empty()}}, nil)
	if err == nil || !strings.Contains(err.Error(), "unreadable") {
		t.Errorf("err = %v", err)
	}
}

func withBumpOn(bump map[string]config.BumpOn, order ...string) config.Config {
	var cfg config.Config
	for _, d := range order {
		cfg.Modules = append(cfg.Modules, config.Module{Path: d, BumpOn: bump[d]})
	}
	return cfg
}

func TestBumpOnAllExpandsToDirectWorkspaceDependencies(t *testing.T) {
	cfg := withBumpOn(map[string]config.BumpOn{"services/c": {All: true}}, "libs/a", "libs/b", "services/c")
	w := mustLoad(t, diamond(), cfg)
	if got := dirs(w.BumpOn(w.Module("services/c"))); !reflect.DeepEqual(got, []string{"libs/a", "libs/b"}) {
		t.Errorf("BumpOn(c) = %v", got)
	}
	if err := w.Validate(); err != nil {
		t.Errorf("Validate = %v", err)
	}
}

func TestBumpOnListedModulesKeepTheirOrder(t *testing.T) {
	cfg := withBumpOn(map[string]config.BumpOn{
		"services/c": {Modules: []string{"libs/b", "libs/a"}},
		"libs/b":     {Modules: []string{"libs/a"}},
	}, "libs/a", "libs/b", "services/c")
	w := mustLoad(t, diamond(), cfg)
	if got := dirs(w.BumpOn(w.Module("services/c"))); !reflect.DeepEqual(got, []string{"libs/b", "libs/a"}) {
		t.Errorf("BumpOn(c) = %v", got)
	}
	if got := dirs(w.BumpOn(w.Module("libs/a"))); len(got) != 0 {
		t.Errorf("BumpOn(a) = %v, want none", got)
	}
	if err := w.Validate(); err != nil {
		t.Errorf("Validate = %v", err)
	}
}

func TestValidateRejectsBumpOnThatIsNotADirectDependency(t *testing.T) {
	fsys := diamond()
	fsys["libs/x/go.mod"] = gomod("example.com/r/libs/x")
	cfg := withBumpOn(map[string]config.BumpOn{
		"libs/b":     {Modules: []string{"libs/x"}},
		"services/c": {Modules: []string{"libs/ghost", "libs/a"}},
	}, "libs/a", "libs/b", "services/c", "libs/x")
	w := mustLoad(t, fsys, cfg)
	err := w.Validate()
	if err == nil {
		t.Fatal("Validate returned nil")
	}
	for _, want := range []string{
		"module libs/b: bump_on libs/x is not a direct dependency",
		"module services/c: bump_on libs/ghost is not a direct dependency",
	} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("err = %v, want it to contain %q", err, want)
		}
	}
	if strings.Contains(err.Error(), "libs/a is not") {
		t.Errorf("err = %v flags a valid entry", err)
	}
	if got := dirs(w.BumpOn(w.Module("services/c"))); !reflect.DeepEqual(got, []string{"libs/a"}) {
		t.Errorf("BumpOn(c) = %v, want only the valid entry", got)
	}
}

func TestValidateRejectsATransitiveDependencyInBumpOn(t *testing.T) {
	fsys := fstest.MapFS{
		"a/go.mod": gomod("example.com/a"),
		"b/go.mod": gomod("example.com/b", "example.com/a"),
		"c/go.mod": gomod("example.com/c", "example.com/b"),
	}
	cfg := withBumpOn(map[string]config.BumpOn{"c": {Modules: []string{"a"}}}, "a", "b", "c")
	w := mustLoad(t, fsys, cfg)
	if err := w.Validate(); err == nil || !strings.Contains(err.Error(), "module c: bump_on a") {
		t.Errorf("Validate = %v", err)
	}
}

func TestValidateRejectsBumpOnThatNamesAGenericModule(t *testing.T) {
	fsys := diamond()
	fsys["docs/index.md"] = &fstest.MapFile{Data: []byte("hi\n")}
	cfg := withBumpOn(map[string]config.BumpOn{"libs/b": {Modules: []string{"docs"}}},
		"libs/a", "libs/b", "services/c", "docs")
	cfg.Modules[3].Language = config.LanguageGeneric
	w := mustLoad(t, fsys, cfg)
	docs := w.Module("docs")
	if docs.Major() != 0 || len(docs.Requires) != 0 || docs.ManifestPath != "" {
		t.Errorf("docs = %+v, want major 0, no requirements and no manifest", docs)
	}
	if got := dirs(w.BumpOn(w.Module("libs/b"))); len(got) != 0 {
		t.Errorf("BumpOn(b) = %v, want none", got)
	}
	err := w.Validate()
	if err == nil || !strings.Contains(err.Error(), "module libs/b: bump_on docs is not a direct dependency") {
		t.Errorf("Validate = %v, want bump_on docs refused", err)
	}
	if got := dirs(w.Dependents(docs)); len(got) != 0 {
		t.Errorf("Dependents(docs) = %v, want none", got)
	}
}
