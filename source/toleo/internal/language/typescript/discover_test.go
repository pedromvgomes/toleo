package typescript

import (
	"errors"
	"io/fs"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"
)

func pkgs(dirs ...string) fstest.MapFS {
	fsys := fstest.MapFS{}
	for _, d := range dirs {
		fsys[d+"/package.json"] = &fstest.MapFile{Data: []byte(`{"name":"` + d + `"}`)}
	}
	return fsys
}

func TestDiscoverExpandsTheGlobsOfEveryWorkspaceForm(t *testing.T) {
	tests := []struct {
		name  string
		root  string
		files fstest.MapFS
		want  []string
	}{
		{"array", `{"workspaces":["packages/*"]}`, pkgs("packages/b", "packages/a", "tools/t"), []string{"packages/a", "packages/b"}},
		{"object", `{"workspaces":{"packages":["packages/*"]}}`, pkgs("packages/a", "tools/t"), []string{"packages/a"}},
		{"deep", `{"workspaces":["apps/**"]}`, pkgs("apps/a", "apps/x/b", "apps/x/y/c", "libs/d"), []string{"apps/a", "apps/x/b", "apps/x/y/c"}},
		{"exact and prefixed paths", `{"workspaces":["./tools/t/","libs/d"]}`, pkgs("tools/t", "libs/d", "libs/e"), []string{"libs/d", "tools/t"}},
		{"negation", `{"workspaces":["packages/*","!packages/skip"]}`, pkgs("packages/a", "packages/skip"), []string{"packages/a"}},
		{"node_modules and hidden directories", `{"workspaces":["**"]}`, pkgs("a", "node_modules/m", ".hidden/h", "a/node_modules/n"), []string{"a"}},
		{"a directory without a manifest", `{"workspaces":["packages/*"]}`, fstest.MapFS{"packages/a/readme.md": {Data: nil}}, nil},
		{"a file where a directory is", `{"workspaces":["packages/*"]}`, fstest.MapFS{"packages/a": {Data: nil}}, nil},
		{"globs that match nothing", `{"workspaces":["**/x","a/b"]}`, pkgs("a"), nil},
		{"no workspaces", `{"name":"root"}`, pkgs("packages/a"), nil},
		{"workspaces of another type", `{"workspaces":7}`, pkgs("packages/a"), nil},
		{"empty workspaces", `{"workspaces":[]}`, pkgs("packages/a"), nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tt.files["package.json"] = &fstest.MapFile{Data: []byte(tt.root)}
			got, err := Discover(tt.files)
			if err != nil || !reflect.DeepEqual(got, tt.want) {
				t.Errorf("Discover = %v, %v, want %v", got, err, tt.want)
			}
		})
	}
}

func TestDiscoverReadsPnpmWorkspaceFileInPlaceOfPackageJSON(t *testing.T) {
	fsys := pkgs("packages/a", "other/o")
	fsys["package.json"] = &fstest.MapFile{Data: []byte(`{"workspaces":["other/*"]}`)}
	fsys["pnpm-workspace.yaml"] = &fstest.MapFile{Data: []byte("packages:\n  - packages/*\n")}
	got, err := Discover(fsys)
	if err != nil || !reflect.DeepEqual(got, []string{"packages/a"}) {
		t.Errorf("Discover = %v, %v, want packages/a", got, err)
	}
}

func TestDiscoverFindsNothingWithoutARootManifest(t *testing.T) {
	if got, err := Discover(pkgs("packages/a")); err != nil || got != nil {
		t.Errorf("Discover = %v, %v, want nothing", got, err)
	}
}

func TestDiscoverReportsAnUnreadableRoot(t *testing.T) {
	tests := []struct {
		name  string
		files fstest.MapFS
		want  string
	}{
		{"malformed package.json", fstest.MapFS{"package.json": {Data: []byte(`{`)}}, "package.json"},
		{"malformed pnpm-workspace.yaml", fstest.MapFS{"pnpm-workspace.yaml": {Data: []byte("a: [\n")}}, "pnpm-workspace.yaml"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := Discover(tt.files); err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("Discover error = %v, want it to contain %q", err, tt.want)
			}
		})
	}
}

// unreadable fails to list one directory.
type unreadable struct {
	fstest.MapFS
	dir string
}

func (u unreadable) ReadDir(name string) ([]fs.DirEntry, error) {
	if name == u.dir {
		return nil, errors.New("permission denied")
	}
	return u.MapFS.ReadDir(name)
}

func TestDiscoverReportsADirectoryItCannotList(t *testing.T) {
	fsys := pkgs("packages/a")
	fsys["package.json"] = &fstest.MapFile{Data: []byte(`{"workspaces":["packages/*"]}`)}
	if _, err := Discover(unreadable{fsys, "packages"}); err == nil || !strings.Contains(err.Error(), "permission denied") {
		t.Errorf("Discover error = %v, want permission denied", err)
	}
}
