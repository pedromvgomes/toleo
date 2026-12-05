package gomod

import (
	"strings"
	"testing"
	"testing/fstest"

	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/language"
	"github.com/pedromvgomes/toleo/internal/language/languagetest"
)

const sample = `module example.com/r/libs/a/v2

go 1.27.4

require (
	example.com/other v1.2.3
	example.com/ind v0.1.0 // indirect
)

replace example.com/other => ../other

replace example.com/ind v0.1.0 => example.com/fork v0.2.0
`

func TestLoaderHonoursTheLanguageContract(t *testing.T) {
	languagetest.Run(t, languagetest.Fixture{
		Loader:    Loader{},
		FS:        fstest.MapFS{"libs/a/go.mod": {Data: []byte(sample)}},
		Module:    config.Module{Path: "libs/a"},
		Requires:  []string{"example.com/other", "example.com/ind"},
		Toolchain: &language.Toolchain{Name: "go", Version: "1.27.4"},
	})
}

func TestLoadReadsTheManifest(t *testing.T) {
	fsys := fstest.MapFS{"libs/a/go.mod": {Data: []byte(sample)}}
	got, err := Loader{}.Load(fsys, config.Module{Path: "libs/a"})
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != "example.com/r/libs/a/v2" || got.Major != 2 || got.ManifestPath != "libs/a/go.mod" ||
		got.Version != "" || got.GoVersion != "1.27.4" || got.Distribution != config.DistributionRegistry {
		t.Errorf("got %+v", got)
	}
	wantRequires := []language.Require{
		{Name: "example.com/other", Version: "v1.2.3", Exact: true},
		{Name: "example.com/ind", Version: "v0.1.0", Exact: true, Indirect: true},
	}
	if len(got.Requires) != 2 || got.Requires[0] != wantRequires[0] || got.Requires[1] != wantRequires[1] {
		t.Errorf("requires = %+v", got.Requires)
	}
	wantReplace := language.Replace{OldPath: "example.com/ind", OldVersion: "v0.1.0", NewPath: "example.com/fork", NewVersion: "v0.2.0"}
	if len(got.Replaces) != 2 || got.Replaces[1] != wantReplace {
		t.Errorf("replaces = %+v", got.Replaces)
	}
}

func TestLoadWithoutGoDirectiveLeavesGoVersionEmpty(t *testing.T) {
	fsys := fstest.MapFS{"go.mod": {Data: []byte("module example.com/r\n")}}
	got, err := Loader{}.Load(fsys, config.Module{Path: "."})
	if err != nil || got.GoVersion != "" || got.Toolchain != nil {
		t.Errorf("got %+v, %v", got, err)
	}
}

func TestLoadFailures(t *testing.T) {
	tests := []struct {
		name string
		fs   fstest.MapFS
		want string
	}{
		{"missing", fstest.MapFS{}, "m: m/go.mod not found"},
		{"unparsable", fstest.MapFS{"m/go.mod": {Data: []byte("module")}}, "module m:"},
		{"no module directive", fstest.MapFS{"m/go.mod": {Data: []byte("go 1.27.4\n")}}, "m/go.mod has no module directive"},
		{"unreadable", fstest.MapFS{"m/go.mod": {Mode: 1 << 31}}, "module m:"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Loader{}.Load(tt.fs, config.Module{Path: "m"})
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("err = %v, want it to contain %q", err, tt.want)
			}
		})
	}
}

func TestMajorReadsTheModulePathSuffix(t *testing.T) {
	tests := []struct {
		path  string
		major int
	}{
		{"example.com/r/libs/a", 1},
		{"example.com/r/libs/a/v2", 2},
		{"example.com/r/libs/a/v12", 12},
		{"example.com/r/libs/a/v1", 1},
		{"example.com/r/libs/a/v02", 1},
		{"example.com/r/libs/a/v2.1", 1},
		{"example.com/r/libs/a/v99999999999999999999", 1},
		{"gopkg.in/yaml.v3", 3},
		{"gopkg.in/yaml.v0", 1},
		{"gopkg.in/yaml", 1},
		{"", 1},
	}
	for _, tt := range tests {
		if got := Major(tt.path); got != tt.major {
			t.Errorf("Major(%q) = %d, want %d", tt.path, got, tt.major)
		}
	}
}
