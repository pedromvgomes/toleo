package modrewrite

import (
	"bytes"
	"errors"
	"io/fs"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/language/languagetest"
	"github.com/pedromvgomes/toleo/internal/output"
	"github.com/pedromvgomes/toleo/internal/workspace"
)

const (
	modA = "module example.com/a\n\ngo 1.22\n"
	modB = `// Module b depends on a.
module example.com/b

go 1.22

require (
	example.com/a v0.1.0 // the library
	golang.org/x/mod v0.20.0
	example.com/other v1.0.0 // indirect
)

replace example.com/a => ../a
`
	modBWant = `// Module b depends on a.
module example.com/b

go 1.22

require (
	example.com/a v0.2.0 // the library
	golang.org/x/mod v0.20.0
	example.com/other v1.0.0 // indirect
)

replace example.com/a => ../a
`
	modC     = "module example.com/c\n\ngo 1.22\n\nrequire example.com/a v0.1.0\n"
	modPseud = "module example.com/p\n\ngo 1.22\n\nrequire example.com/a v0.1.1-0.20240101000000-abcdef123456 // indirect\n"
	modPWant = "module example.com/p\n\ngo 1.22\n\nrequire example.com/a v0.2.0 // indirect\n"
)

func load(t *testing.T, fsys fs.FS, dirs ...string) *workspace.Workspace {
	t.Helper()
	var cfg config.Config
	for _, d := range dirs {
		cfg.Modules = append(cfg.Modules, config.Module{Path: d})
	}
	ws, err := workspace.Load(fsys, cfg)
	if err != nil {
		t.Fatal(err)
	}
	return ws
}

func files(m map[string]string) fstest.MapFS {
	fsys := fstest.MapFS{}
	for name, data := range m {
		fsys[name] = &fstest.MapFile{Data: []byte(data)}
	}
	return fsys
}

func TestRewriteSetsPlannedVersionAndPreservesTheRest(t *testing.T) {
	fsys := files(map[string]string{"a/go.mod": modA, "b/go.mod": modB})
	ws := load(t, fsys, "a", "b")
	got, err := Rewrite(fsys, ws, map[string]string{"example.com/a": "v0.2.0", "example.com/b": "v1.0.0"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 {
		t.Fatalf("got %d changes, want 1", len(got))
	}
	c := got[0]
	if c.File != "b/go.mod" || string(c.Before) != modB || string(c.After) != modBWant {
		t.Fatalf("unexpected change: %+v\n%s", c, c.After)
	}
}

func TestRewriteLeavesModulesOutsideThePlan(t *testing.T) {
	fsys := files(map[string]string{"a/go.mod": modA, "c/go.mod": modC})
	ws := load(t, fsys, "a", "c")
	got, err := Rewrite(fsys, ws, map[string]string{"example.com/a": "v0.2.0"}, nil)
	if err != nil || len(got) != 0 {
		t.Fatalf("got %v, %v; want no changes", got, err)
	}
}

func TestRewriteDoesNotReadModulesOutsideThePlan(t *testing.T) {
	fsys := files(map[string]string{"a/go.mod": modA, "c/go.mod": modC})
	ws := load(t, fsys, "a", "c")
	delete(fsys, "c/go.mod")
	got, err := Rewrite(fsys, ws, map[string]string{"example.com/a": "v0.2.0"}, nil)
	if err != nil || len(got) != 0 {
		t.Fatalf("got %v, %v; want no changes", got, err)
	}
}

func TestRewriteReplacesPseudoVersionKeepingIndirectMark(t *testing.T) {
	fsys := files(map[string]string{"a/go.mod": modA, "p/go.mod": modPseud})
	ws := load(t, fsys, "a", "p")
	got, err := Rewrite(fsys, ws, map[string]string{"example.com/a": "v0.2.0", "example.com/p": "v0.1.0"}, nil)
	if err != nil || len(got) != 1 || string(got[0].After) != modPWant {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestRewriteYieldsNothingWithoutRequiresOnReleasingModules(t *testing.T) {
	fsys := files(map[string]string{"a/go.mod": modA, "b/go.mod": modB})
	ws := load(t, fsys, "a", "b")
	got, err := Rewrite(fsys, ws, map[string]string{"example.com/b": "v1.0.0"}, nil)
	if err != nil || len(got) != 0 {
		t.Fatalf("got %v, %v; want no changes", got, err)
	}
}

func TestRewriteYieldsNothingWhenVersionAlreadyPlanned(t *testing.T) {
	fsys := files(map[string]string{"a/go.mod": modA, "c/go.mod": modC})
	ws := load(t, fsys, "a", "c")
	got, err := Rewrite(fsys, ws, map[string]string{"example.com/a": "v0.1.0", "example.com/c": "v1.0.0"}, nil)
	if err != nil || len(got) != 0 {
		t.Fatalf("got %v, %v; want no changes", got, err)
	}
}

func TestRewriteOrdersChangesByWorkspaceModule(t *testing.T) {
	fsys := files(map[string]string{"a/go.mod": modA, "p/go.mod": modPseud, "b/go.mod": modB})
	ws := load(t, fsys, "a", "p", "b")
	plan := map[string]string{"example.com/a": "v0.2.0", "example.com/b": "v1.0.0", "example.com/p": "v0.1.0"}
	got, err := Rewrite(fsys, ws, plan, nil)
	if err != nil || len(got) != 2 || got[0].File != "p/go.mod" || got[1].File != "b/go.mod" {
		t.Fatalf("got %+v, %v", got, err)
	}
}

func TestRewriteReportsReadError(t *testing.T) {
	fsys := files(map[string]string{"a/go.mod": modA, "b/go.mod": modB})
	ws := load(t, fsys, "a", "b")
	delete(fsys, "b/go.mod")
	_, err := Rewrite(fsys, ws, map[string]string{"example.com/a": "v0.2.0", "example.com/b": "v1.0.0"}, nil)
	if !errors.Is(err, fs.ErrNotExist) || !strings.Contains(err.Error(), "example.com/b") {
		t.Fatalf("err = %v", err)
	}
}

func TestRewriteReportsParseError(t *testing.T) {
	fsys := files(map[string]string{"a/go.mod": modA, "b/go.mod": modB})
	ws := load(t, fsys, "a", "b")
	fsys["b/go.mod"] = &fstest.MapFile{Data: []byte("module example.com/b\nrequire (\n")}
	_, err := Rewrite(fsys, ws, map[string]string{"example.com/a": "v0.2.0", "example.com/b": "v1.0.0"}, nil)
	if err == nil || !strings.Contains(err.Error(), "example.com/b") {
		t.Fatalf("err = %v", err)
	}
}

type memFS struct {
	written map[string][]byte
	err     error
}

func (m *memFS) WriteFile(name string, data []byte) error {
	if m.err != nil {
		return m.err
	}
	if m.written == nil {
		m.written = map[string][]byte{}
	}
	m.written[name] = data
	return nil
}

var twoChanges = []Change{
	{File: "b/go.mod", Before: []byte("x"), After: []byte("y")},
	{File: "p/go.mod", Before: []byte("x"), After: []byte("z")},
}

func TestApplyWritesEveryChange(t *testing.T) {
	w := &memFS{}
	if err := Apply(w, twoChanges, output.Real{}); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(w.written["b/go.mod"], []byte("y")) || !bytes.Equal(w.written["p/go.mod"], []byte("z")) {
		t.Fatalf("written = %v", w.written)
	}
}

func TestApplyDryRunWritesNothingAndReportsFiles(t *testing.T) {
	w := &memFS{}
	var out bytes.Buffer
	dry := output.NewDryRun(&out)
	if err := Apply(w, twoChanges, dry); err != nil {
		t.Fatal(err)
	}
	if len(w.written) != 0 {
		t.Fatalf("dry run wrote %v", w.written)
	}
	want := []string{"rewrite b/go.mod", "rewrite p/go.mod"}
	if got := dry.Descriptions(); !reflect.DeepEqual(got, want) {
		t.Fatalf("descriptions = %v, want %v", got, want)
	}
}

func TestApplyStopsAtWriteError(t *testing.T) {
	boom := errors.New("disk full")
	err := Apply(&memFS{err: boom}, twoChanges, output.Real{})
	if !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
}

func TestRewriteLeavesARequireOfAnUnpinnedModule(t *testing.T) {
	fsys := files(map[string]string{"a/go.mod": modA, "b/go.mod": modB})
	ws := load(t, fsys, "a", "b")
	got, err := Rewrite(fsys, ws, map[string]string{"example.com/a": "v0.2.0", "example.com/b": "v1.0.0"}, map[string]bool{"example.com/a": true})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 0 {
		t.Errorf("Rewrite = %v, want no change", got)
	}
}

func TestRewriteLeavesModulesOfOtherLanguagesAlone(t *testing.T) {
	languagetest.Use(t, languagetest.Stub{Requires: []string{"example.com/a"}})
	fsys := files(map[string]string{"libs/a/go.mod": modA})
	cfg := config.Config{Modules: []config.Module{
		{Path: "libs/a", Language: config.LanguageGo},
		{Path: "libs/s", Language: languagetest.StubName},
	}}
	ws, err := workspace.Load(fsys, cfg)
	if err != nil {
		t.Fatal(err)
	}
	// libs/s has no go.mod, so reading one would fail.
	changes, err := Rewrite(fsys, ws, map[string]string{"example.com/a": "v0.2.0", "libs/s": "v1.0.0"}, nil)
	if err != nil || len(changes) != 0 {
		t.Errorf("changes = %+v, %v; want none", changes, err)
	}
}
