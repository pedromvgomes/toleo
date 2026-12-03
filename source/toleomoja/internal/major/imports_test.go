package major

import (
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/toleomoja/toleomoja/internal/config"
	"github.com/toleomoja/toleomoja/internal/output"
	"github.com/toleomoja/toleomoja/internal/workspace"
)

const (
	subGo = "// Package sub keeps its layout.\npackage sub\n\nimport (\n" +
		"\t// the root package\n" +
		"\t\"example.com/libs/a\"   // trailing\n" +
		"\n" +
		"\talias   \"example.com/libs/a/x\"\n" +
		"\t_ `example.com/libs/a/y/z`\n" +
		"\t. \"example.com/libs/a/dot\"\n" +
		"\t\"example.com/libs/ab\"\n" +
		"\t\"example.com/libs/a/nested\"\n" +
		"\t\"example.com/libs/a/nested/deep\"\n" +
		"\t\"fmt\"\n" +
		")\n" +
		"import /* inline */ \"example.com/libs/a/second\"\n" +
		"\n" +
		"const s = \"example.com/libs/a\"\n"
	subGoWant = "// Package sub keeps its layout.\npackage sub\n\nimport (\n" +
		"\t// the root package\n" +
		"\t\"example.com/libs/a/v2\"   // trailing\n" +
		"\n" +
		"\talias   \"example.com/libs/a/v2/x\"\n" +
		"\t_ `example.com/libs/a/v2/y/z`\n" +
		"\t. \"example.com/libs/a/v2/dot\"\n" +
		"\t\"example.com/libs/ab\"\n" +
		"\t\"example.com/libs/a/nested\"\n" +
		"\t\"example.com/libs/a/nested/deep\"\n" +
		"\t\"fmt\"\n" +
		")\n" +
		"import /* inline */ \"example.com/libs/a/v2/second\"\n" +
		"\n" +
		"const s = \"example.com/libs/a\"\n"
	importsRoot = "package x\n\nimport \"example.com/libs/a\"\n"
	importsSub  = "package x\n\nimport \"example.com/libs/a/sub\"\n"
	importsFmt  = "package x\n\nimport \"fmt\"\n"
	libsA       = "module example.com/libs/a\n\ngo 1.22\n"
	libsB       = "module example.com/libs/b\n\ngo 1.22\n\nrequire example.com/libs/a v0.0.0\n"
)

func TestMigrateRewritesImports(t *testing.T) {
	in := map[string]string{
		"libs/a/go.mod":                 libsA,
		"libs/a/a.go":                   importsSub,
		"libs/a/a_test.go":              importsFmt,
		"libs/a/README.md":              "example.com/libs/a\n",
		"libs/a/sub/sub.go":             subGo,
		"libs/a/vendor/v/v.go":          importsRoot,
		"libs/a/testdata/broken.go":     "not go",
		"libs/a/.hidden/h.go":           importsRoot,
		"libs/a/_ignored/i.go":          importsRoot,
		"libs/a/inner/go.mod":           "module example.com/inner\n",
		"libs/a/inner/i.go":             importsRoot,
		"libs/a/nested/go.mod":          "module example.com/libs/a/nested\n",
		"libs/a/nested/n.go":            importsRoot,
		"libs/ab/go.mod":                "module example.com/libs/ab\n",
		"libs/ab/ab.go":                 importsRoot,
		"libs/b/go.mod":                 libsB,
		"libs/b/b.go":                   importsRoot,
		"libs/b/b_test.go":              importsSub,
		"libs/b/internal/plain/p.go":    importsFmt,
		"libs/b/internal/deep/d/d.go":   importsRoot,
		"libs/b/internal/deep/d.go.txt": importsRoot,
	}
	fsys := files(in)
	ws := load(t, fsys, "libs/b", "libs/ab", "libs/a/nested", "libs/a")
	got, err := Migrate(fsys, ws, "libs/a", 2)
	if err != nil {
		t.Fatal(err)
	}
	rootWant := "package x\n\nimport \"example.com/libs/a/v2\"\n"
	subWant := "package x\n\nimport \"example.com/libs/a/v2/sub\"\n"
	want := []struct{ file, after string }{
		{"libs/a/go.mod", "module example.com/libs/a/v2\n\ngo 1.22\n"},
		{"libs/a/a.go", subWant},
		{"libs/a/sub/sub.go", subGoWant},
		{"libs/b/go.mod", "module example.com/libs/b\n\ngo 1.22\n\nrequire example.com/libs/a/v2 v0.0.0\n"},
		{"libs/b/b.go", rootWant},
		{"libs/b/b_test.go", subWant},
		{"libs/b/internal/deep/d/d.go", rootWant},
	}
	if len(got) != len(want) {
		var names []string
		for _, c := range got {
			names = append(names, c.File)
		}
		t.Fatalf("changes = %v", names)
	}
	for i, w := range want {
		c := got[i]
		if c.File != w.file || string(c.After) != w.after || string(c.Before) != in[c.File] {
			t.Errorf("change %d = %s:\n%s\nwant %s:\n%s", i, c.File, c.After, w.file, w.after)
		}
	}
}

func TestMigrateRewritesImportsOfSuffixedRootModule(t *testing.T) {
	in := map[string]string{
		"go.mod":       "module example.com/a/v2\n\ngo 1.22\n",
		"main.go":      "package main\n\nimport \"example.com/a/v2/sub\"\n",
		"sub/sub.go":   "package sub\n\nimport \"example.com/a/v22\"\n",
		".git/hook.go": "package hook\n\nimport \"example.com/a/v2\"\n",
	}
	fsys := files(in)
	ws := load(t, fsys, ".")
	got, err := Migrate(fsys, ws, ".", 3)
	if err != nil {
		t.Fatal(err)
	}
	want := []Change{
		{File: "go.mod", Before: []byte(in["go.mod"]), After: []byte("module example.com/a/v3\n\ngo 1.22\n")},
		{File: "main.go", Before: []byte(in["main.go"]), After: []byte("package main\n\nimport \"example.com/a/v3/sub\"\n")},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("changes = %+v", got)
	}
}

func TestMigrateReportsGoFileParseErrors(t *testing.T) {
	for _, bad := range []string{"libs/a/bad.go", "libs/b/bad.go"} {
		fsys := files(map[string]string{"libs/a/go.mod": libsA, "libs/b/go.mod": libsB, bad: "package x\n\nimport (\n"})
		ws := load(t, fsys, "libs/a", "libs/b")
		if _, err := Migrate(fsys, ws, "libs/a", 2); err == nil || !strings.Contains(err.Error(), bad) {
			t.Fatalf("%s: err = %v", bad, err)
		}
	}
}

// failFS serves files from fsys except name, whose Open fails.
type failFS struct {
	fsys fstest.MapFS
	name string
}

var errOpen = errors.New("open refused")

func (f failFS) Open(name string) (fs.File, error) {
	if name == f.name {
		return nil, errOpen
	}
	return f.fsys.Open(name)
}

func TestMigrateReportsWalkErrors(t *testing.T) {
	for _, bad := range []string{"libs/a/sub", "libs/a/a.go"} {
		fsys := files(map[string]string{"libs/a/go.mod": libsA, "libs/a/a.go": importsFmt, "libs/a/sub/s.go": importsFmt})
		ws := load(t, fsys, "libs/a")
		if _, err := Migrate(failFS{fsys, bad}, ws, "libs/a", 2); !errors.Is(err, errOpen) {
			t.Fatalf("%s: err = %v", bad, err)
		}
	}
}

// dirFS writes files under a directory on disk.
type dirFS string

func (d dirFS) WriteFile(name string, data []byte) error {
	return os.WriteFile(filepath.Join(string(d), filepath.FromSlash(name)), data, 0o644)
}

func TestMigratedWorkspaceBuilds(t *testing.T) {
	// The go command matches the directory it runs in against go.work's
	// entries by path, so a symlink in the temporary directory must be
	// resolved for the two to agree.
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	tree := map[string]string{
		"go.work":           "go 1.22\n\nuse (\n\t./libs/a\n\t./libs/b\n)\n",
		"libs/a/go.mod":     libsA,
		"libs/a/a.go":       "package a\n\nimport \"example.com/libs/a/sub\"\n\nconst A = sub.S + 1\n",
		"libs/a/sub/sub.go": "package sub\n\nconst S = 1\n",
		"libs/b/go.mod":     libsB,
		"libs/b/b.go": "package b\n\nimport (\n\t\"example.com/libs/a\"\n\tsub2 \"example.com/libs/a/sub\"\n)\n\n" +
			"const B = a.A + sub2.S\n",
	}
	for name, data := range tree {
		file := filepath.Join(dir, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	build := func() {
		t.Helper()
		for _, m := range []string{"libs/a", "libs/b"} {
			cmd := exec.Command("go", "build", "./...")
			cmd.Dir = filepath.Join(dir, filepath.FromSlash(m))
			cmd.Env = append(os.Environ(),
				"GOWORK="+filepath.Join(dir, "go.work"),
				"GOFLAGS=", "GOPROXY=off", "GOTOOLCHAIN=local")
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("go build in %s: %v\n%s", m, err, out)
			}
		}
	}
	build()

	fsys := os.DirFS(dir)
	ws, err := workspace.Load(fsys, config.Config{Modules: []config.Module{{Path: "libs/a"}, {Path: "libs/b"}}})
	if err != nil {
		t.Fatal(err)
	}
	changes, err := Migrate(fsys, ws, "libs/a", 2)
	if err != nil {
		t.Fatal(err)
	}
	if err := Apply(dirFS(dir), output.Real{}, changes); err != nil {
		t.Fatal(err)
	}
	// Migrate keeps the required version and the release flow sets it; a /v2
	// path admits only v2 versions, so the build needs one.
	gomod := filepath.Join(dir, "libs", "b", "go.mod")
	data, err := os.ReadFile(gomod)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(gomod, []byte(strings.Replace(string(data), "v0.0.0", "v2.0.0", 1)), 0o644); err != nil {
		t.Fatal(err)
	}
	build()
}

func TestImportRewriterRewrite(t *testing.T) {
	r := importRewriter{oldPath: "example.com/a", newPath: "example.com/a/v2", keep: []string{"example.com/a/n"}}
	tests := []struct{ in, want string }{
		{"example.com/a", "example.com/a/v2"},
		{"example.com/a/x", "example.com/a/v2/x"},
		{"example.com/ab", ""},
		{"example.com/a/n/deep", ""},
		{"fmt", ""},
	}
	for _, tt := range tests {
		if got := r.rewrite(tt.in); got != tt.want {
			t.Errorf("rewrite(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestRewriteFileLeavesUnrelatedFilesZero(t *testing.T) {
	fsys := fstest.MapFS{"f.go": {Data: []byte("package f\n\nimport \"fmt\"\n")}}
	r := importRewriter{oldPath: "example.com/a", newPath: "example.com/a/v2"}
	c, err := rewriteFile(fsys, "f.go", r)
	if err != nil || !reflect.DeepEqual(c, Change{}) {
		t.Fatalf("rewriteFile = %+v, %v; want the zero Change", c, err)
	}
	if _, err := rewriteFile(fsys, "gone.go", r); err == nil {
		t.Fatal("missing file: err = nil")
	}
}
