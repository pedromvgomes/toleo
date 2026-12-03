package major

import (
	"bytes"
	"errors"
	"io/fs"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/toleomoja/toleomoja/internal/config"
	"github.com/toleomoja/toleomoja/internal/output"
	"github.com/toleomoja/toleomoja/internal/workspace"
)

const (
	modA = "// Module a.\nmodule example.com/a // trailing\n\ngo 1.22\n"
	modB = `module example.com/b

go 1.22

require (
	example.com/a v0.1.0 // the library
	example.com/other v1.0.0 // indirect
)
`
	modBWant = `module example.com/b

go 1.22

require (
	example.com/a/v2 v0.1.0 // the library
	example.com/other v1.0.0 // indirect
)
`
	modC     = "module example.com/c\n\ngo 1.22\n\nrequire example.com/a v0.1.0 // indirect\n"
	modCWant = "module example.com/c\n\ngo 1.22\n\nrequire example.com/a/v2 v0.1.0 // indirect\n"
	modD     = "module example.com/d\n\ngo 1.22\n\nrequire \"example.com/a\" v0.1.0\n"
	modDWant = "module example.com/d\n\ngo 1.22\n\nrequire example.com/a/v2 v0.1.0\n"
	modE     = "module example.com/e\n\ngo 1.22\n"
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

func TestMigrate(t *testing.T) {
	tests := []struct {
		name   string
		files  map[string]string
		dirs   []string
		module string
		to     int
		want   map[string]string // file -> After, in order given by order
		order  []string
	}{
		{
			name:   "unsuffixed path gains suffix and dependents follow",
			files:  map[string]string{"a/go.mod": modA, "b/go.mod": modB, "c/go.mod": modC, "d/go.mod": modD, "e/go.mod": modE},
			dirs:   []string{"e", "d", "c", "b", "a"},
			module: "a", to: 2,
			order: []string{"a/go.mod", "b/go.mod", "c/go.mod", "d/go.mod"},
			want: map[string]string{
				"a/go.mod": "// Module a.\nmodule example.com/a/v2 // trailing\n\ngo 1.22\n",
				"b/go.mod": modBWant, "c/go.mod": modCWant, "d/go.mod": modDWant,
			},
		},
		{
			name:   "suffix is replaced",
			files:  map[string]string{"a/go.mod": "module example.com/a/v2\n\ngo 1.22\n"},
			dirs:   []string{"a"},
			module: "a", to: 3,
			order: []string{"a/go.mod"},
			want:  map[string]string{"a/go.mod": "module example.com/a/v3\n\ngo 1.22\n"},
		},
		{
			name:   "gopkg.in suffix is replaced",
			files:  map[string]string{"a/go.mod": "module gopkg.in/a.v2\n\ngo 1.22\n"},
			dirs:   []string{"a"},
			module: "a", to: 3,
			order: []string{"a/go.mod"},
			want:  map[string]string{"a/go.mod": "module gopkg.in/a.v3\n\ngo 1.22\n"},
		},
		{
			name:   "nested module directory",
			files:  map[string]string{"libs/a/go.mod": modA},
			dirs:   []string{"libs/a"},
			module: "libs/a", to: 2,
			order: []string{"libs/a/go.mod"},
			want:  map[string]string{"libs/a/go.mod": "// Module a.\nmodule example.com/a/v2 // trailing\n\ngo 1.22\n"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fsys := files(tt.files)
			ws := load(t, fsys, tt.dirs...)
			got, err := Migrate(fsys, ws, tt.module, tt.to)
			if err != nil {
				t.Fatal(err)
			}
			var order []string
			for _, c := range got {
				order = append(order, c.File)
				if string(c.After) != tt.want[c.File] || string(c.Before) != tt.files[c.File] {
					t.Errorf("%s:\n%s", c.File, c.After)
				}
			}
			if !reflect.DeepEqual(order, tt.order) {
				t.Fatalf("order = %v, want %v", order, tt.order)
			}
		})
	}
}

func TestMigrateRefuses(t *testing.T) {
	tests := []struct {
		name   string
		files  map[string]string
		module string
		to     int
		want   string
	}{
		{"unknown module", map[string]string{"a/go.mod": modA}, "x", 2, "not in the workspace"},
		{"below two", map[string]string{"a/go.mod": modA}, "a", 1, "at least 2"},
		{"current major", map[string]string{"a/go.mod": "module example.com/a/v2\n"}, "a", 2, "already at major version 2"},
		{"no valid suffix", map[string]string{"a/go.mod": "module gopkg.in/a\n"}, "a", 2, "no valid major version suffix"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fsys := files(tt.files)
			ws := load(t, fsys, "a")
			if _, err := Migrate(fsys, ws, tt.module, tt.to); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want %q", err, tt.want)
			}
		})
	}
}

func TestMigrateReportsReadErrors(t *testing.T) {
	for _, gone := range []string{"a/go.mod", "b/go.mod"} {
		fsys := files(map[string]string{"a/go.mod": modA, "b/go.mod": modB})
		ws := load(t, fsys, "a", "b")
		delete(fsys, gone)
		if _, err := Migrate(fsys, ws, "a", 2); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("%s: err = %v", gone, err)
		}
	}
}

func TestMigrateReportsParseErrors(t *testing.T) {
	for _, bad := range []string{"a/go.mod", "b/go.mod"} {
		fsys := files(map[string]string{"a/go.mod": modA, "b/go.mod": modB})
		ws := load(t, fsys, "a", "b")
		fsys[bad] = &fstest.MapFile{Data: []byte("module example.com/x\nrequire (\n")}
		if _, err := Migrate(fsys, ws, "a", 2); err == nil || !strings.Contains(err.Error(), "module example.com/") {
			t.Fatalf("%s: err = %v", bad, err)
		}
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
	{File: "a/go.mod", Before: []byte("x"), After: []byte("y")},
	{File: "b/go.mod", Before: []byte("x"), After: []byte("z")},
}

func TestApplyWritesEveryChange(t *testing.T) {
	w := &memFS{}
	if err := Apply(w, output.Real{}, twoChanges); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(w.written["a/go.mod"], []byte("y")) || !bytes.Equal(w.written["b/go.mod"], []byte("z")) {
		t.Fatalf("written = %v", w.written)
	}
}

func TestApplyDryRunWritesNothingAndReportsFiles(t *testing.T) {
	w := &memFS{}
	var out bytes.Buffer
	dry := output.NewDryRun(&out)
	if err := Apply(w, dry, twoChanges); err != nil {
		t.Fatal(err)
	}
	if len(w.written) != 0 {
		t.Fatalf("dry run wrote %v", w.written)
	}
	want := []string{"rewrite a/go.mod", "rewrite b/go.mod"}
	if got := dry.Descriptions(); !reflect.DeepEqual(got, want) {
		t.Fatalf("descriptions = %v, want %v", got, want)
	}
}

func TestApplyStopsAtWriteError(t *testing.T) {
	boom := errors.New("disk full")
	if err := Apply(&memFS{err: boom}, output.Real{}, twoChanges); !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
}

func TestPathAtMajor(t *testing.T) {
	tests := []struct{ in, want string }{
		{"example.com/a", "example.com/a/v3"},
		{"example.com/a/v2", "example.com/a/v3"},
		{"gopkg.in/a.v1", "gopkg.in/a.v3"},
	}
	for _, tt := range tests {
		if err := checkMajorSuffix(tt.in); err != nil {
			t.Errorf("checkMajorSuffix(%q) = %v", tt.in, err)
		}
		if got := pathAtMajor(tt.in, 3); got != tt.want {
			t.Errorf("pathAtMajor(%q, 3) = %q, want %q", tt.in, got, tt.want)
		}
	}
	if err := checkMajorSuffix("gopkg.in/a"); err == nil {
		t.Error("checkMajorSuffix(gopkg.in/a) = nil, want an error")
	}
}
