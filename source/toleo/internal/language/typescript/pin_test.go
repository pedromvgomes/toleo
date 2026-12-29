package typescript

import (
	"maps"
	"path"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/language"
)

func TestPinSpecifierKeepsTheFormOfTheSpecifier(t *testing.T) {
	tests := []struct{ spec, want string }{
		{"^1.2.0", "^1.3.0"},
		{"~1.2.0", "~1.3.0"},
		{"=1.2.0", "=1.3.0"},
		{"1.2.0", "1.3.0"},
		{"^1.2.0-rc.1", "^1.3.0"},
		{"1.2.0+build.5", "1.3.0"},
		{"workspace:^", "workspace:^"},
		{"workspace:*", "workspace:*"},
		{"workspace:^1.2.0", "workspace:^1.3.0"},
		{"file:../a", "file:../a"},
		{"link:../a", "link:../a"},
		{"*", "*"},
		{"latest", "latest"},
		{">=1.2.0 <2", ">=1.2.0 <2"},
		{"1.x", "1.x"},
		{"", ""},
	}
	for _, tt := range tests {
		if got := pinSpecifier(tt.spec, "1.3.0"); got != tt.want {
			t.Errorf("pinSpecifier(%q) = %q, want %q", tt.spec, got, tt.want)
		}
	}
}

func TestPinEditsOnlyTheValuesItMoves(t *testing.T) {
	const before = "{\r\n\t\"name\" : \"@acme/b\",\r\n\t\"version\":\t\"1.0.0\" ,\r\n\t\"scripts\": {\"build\": \"echo \\\"{\\\"\"},\r\n" +
		"\t\"dependencies\": {\"left-pad\": \"^1.0.0\", \"@acme/a\" :\"^1.2.0\", \"@acme/c\": \"workspace:^\"},\r\n" +
		"\t\"devDependencies\": {\"@acme/a\": \"1.2.0\"},\r\n\t\"peerDependencies\": {\"@acme/a\": \"*\"}\r\n}\r\n"
	const want = "{\r\n\t\"name\" : \"@acme/b\",\r\n\t\"version\":\t\"2.0.0\" ,\r\n\t\"scripts\": {\"build\": \"echo \\\"{\\\"\"},\r\n" +
		"\t\"dependencies\": {\"left-pad\": \"^1.0.0\", \"@acme/a\" :\"^1.3.0\", \"@acme/c\": \"workspace:^\"},\r\n" +
		"\t\"devDependencies\": {\"@acme/a\": \"1.3.0\"},\r\n\t\"peerDependencies\": {\"@acme/a\": \"*\"}\r\n}\r\n"
	fsys := fstest.MapFS{
		"package.json":      {Data: []byte(`{"workspaces":["a","b"]}`)},
		"package-lock.json": {Data: []byte(`{}`)},
		"b/package.json":    {Data: []byte(before)},
		"a/package.json":    {Data: []byte(`{"name":"@acme/a","version":"1.3.0"}`)},
	}
	units := []language.Unit{
		{Dir: "a", Name: "@acme/a", Version: "v1.3.0", Distribution: "registry"},
		{Dir: "b", Name: "@acme/b", Version: "v2.0.0", Distribution: "registry"},
	}
	s, _ := Stages{}.Prepare(language.PrepareRequest{FS: fsys, Units: units})
	changes, err := s.Pin(fsys)
	if err != nil {
		t.Fatal(err)
	}
	if len(changes) != 1 || changes[0].File != "b/package.json" || string(changes[0].After) != want || string(changes[0].Before) != before {
		t.Errorf("Pin = %+v, want one change of b/package.json to\n%q", changes, want)
	}
}

func TestPinLeavesAManifestWithoutAStringVersionAndSelfRequirementsAlone(t *testing.T) {
	fsys := fstest.MapFS{
		"package.json":      {Data: []byte(`{"workspaces":["a","b"]}`)},
		"package-lock.json": {Data: []byte(`{}`)},
		"a/package.json":    {Data: []byte(`{"name":"a","dependencies":{"a":"^1.0.0"}}`)},
		"b/package.json":    {Data: []byte(`{"name":"b","version":2}`)},
	}
	units := []language.Unit{
		{Dir: "a", Name: "a", Version: "v1.3.0"},
		{Dir: "b", Name: "b", Version: "v2.0.0"},
	}
	s, _ := Stages{}.Prepare(language.PrepareRequest{FS: fsys, Units: units})
	if changes, err := s.Pin(fsys); err != nil || len(changes) != 0 {
		t.Errorf("Pin = %+v, %v, want nothing", changes, err)
	}
}

func TestPinFailsOnAnUnreadableManifest(t *testing.T) {
	units := []language.Unit{{Dir: "a", Name: "a", Version: "v1.0.0"}}
	for name, fsys := range map[string]fstest.MapFS{
		"missing":   {},
		"malformed": {"a/package.json": {Data: []byte(`{`)}},
	} {
		s, _ := Stages{}.Prepare(language.PrepareRequest{FS: fsys, Units: units})
		if _, err := s.Pin(fsys); err == nil && name != "malformed lockfile" {
			t.Errorf("%s: Pin succeeded", name)
		}
	}
}

func TestPinOfAPinnedTreeChangesNothing(t *testing.T) {
	fsys := fixture(t, "npm/before")
	units := releaseUnits()
	s, _ := Stages{}.Prepare(language.PrepareRequest{FS: fsys, Units: units})
	changes, err := s.Pin(fsys)
	if err != nil || len(changes) != 3 {
		t.Fatalf("Pin = %d changes, %v, want 3", len(changes), err)
	}
	stage(fsys, changes)
	if again, err := s.Pin(fsys); err != nil || len(again) != 0 {
		t.Errorf("second Pin = %+v, %v, want nothing", again, err)
	}
}

func TestPinLeavesPackagesOfUnsupportedDistributionsOut(t *testing.T) {
	fsys := fixture(t, "npm/before")
	units := releaseUnits()
	for i := range units {
		units[i].Distribution = "zip"
	}
	s, _ := Stages{}.Prepare(language.PrepareRequest{FS: fsys, Units: units})
	if changes, err := s.Pin(fsys); err != nil || len(changes) != 0 {
		t.Errorf("Pin = %+v, %v, want nothing", changes, err)
	}
}

func TestMoveSpecifierHoldsTheVersionItMovesTo(t *testing.T) {
	const stable, pre = "1.3.0", "1.3.0-beta.1"
	tests := []struct{ spec, version, want string }{
		{"^1.2.0", pre, "^1.3.0-beta.1"},
		{"workspace:~1.2.0", stable, "workspace:~1.3.0"},
		{">=1.0.0", pre, ">=1.0.0 || ^1.3.0-beta.1"},
		{">=1.0.0", stable, ">=1.0.0"},
		{"<1.2  ||  1.2.x", stable, "<1.2  ||  1.2.x || ^1.3.0"},
		{"workspace:>=1.0.0 <1.2.0", stable, "workspace:>=1.0.0 <1.2.0 || ^1.3.0"},
		{">=1.0.0 || ^1.2.0-beta.1", pre, ">=1.0.0 || ^1.3.0-beta.1"},
		{">=1.0.0 ||^1.3.0-alpha.1", pre, ">=1.0.0 ||^1.3.0-alpha.1"},
		{">=1.0.0 || ^1.3.0-alpha.1", stable, ">=1.0.0"},
		{"<1.0.0 ||  ^1.3.0-alpha.1", stable, "<1.0.0 ||  ^1.3.0"},
		{"workspace:>=1.0.0 || ^1.3.0-rc.1", stable, "workspace:>=1.0.0"},
		{">=1.0.0 || ^1.0.0-rc.1 || ^1.2.0-rc.1", stable, ">=1.0.0"},
		{"^1.1.0 || ^1.2.0-beta.1", stable, "^1.3.0"},
		{">=1.3.0-alpha.1 <2.0.0", stable, ">=1.3.0-alpha.1 <2.0.0 || ^1.3.0"},
		{"workspace:>=1.2.0-beta.1 <2.0.0", stable, "workspace:>=1.2.0-beta.1 <2.0.0 || ^1.3.0"},
		{">=1.3.0-alpha.1 <2.0.0", pre, ">=1.3.0-alpha.1 <2.0.0"},
		{">=1.3.0-alpha.1 <2.0.0 || ^1.3.0-alpha.1", stable, ">=1.3.0-alpha.1 <2.0.0 || ^1.3.0"},
		{" || ^1.2.0-beta.1", stable, "*"},
		{"|| ^1.2.0-beta.1", stable, "*"},
		{"* || ^1.2.0-beta.1", stable, "*"},
		{">=0.0.0", pre, "*"},
		{"workspace:x", pre, "workspace:*"},
		{"* || ^1.0.0", pre, "*"},
		{">=0.0.0", stable, ">=0.0.0"},
		{"1.x", stable, "1.x"},
		{"1.2.x", stable, "1.2.x || ^1.3.0"},
		{"v1.2.0", stable, "v1.2.0 || ^1.3.0"},
		{"", pre, ""},
		{"*", pre, "*"},
		{"workspace:*", pre, "workspace:*"},
		{"workspace:^", pre, "workspace:^"},
		{"workspace:~", pre, "workspace:~"},
		{"file:../a", pre, "file:../a"},
		{"link:../a", pre, "link:../a"},
		{"npm:other@^1.0.0", pre, "npm:other@^1.0.0"},
		{"git+https://example.com/a.git", pre, "git+https://example.com/a.git"},
		{"latest", pre, "latest"},
	}
	for _, tt := range tests {
		if got := moveSpecifier(tt.spec, tt.version, managerNPM); got != tt.want {
			t.Errorf("moveSpecifier(%q, %q) = %q, want %q", tt.spec, tt.version, got, tt.want)
		}
	}
	versions := []string{"0.0.0", "0.0.1-rc.1", "1.0.0", "1.2.0-beta.1", "1.2.0", stable, pre, "2.0.0", "2.0.0-rc.1"}
	for _, manager := range []string{managerNPM, managerYarn1, managerYarnBerry} {
		for _, tt := range tests {
			for _, v := range versions {
				got := moveSpecifier(tt.spec, v, manager)
				if !specifierAdmits(got, v, manager) {
					t.Errorf("%s: moveSpecifier(%q, %q) = %q, which excludes the version", manager, tt.spec, v, got)
				}
				if again := moveSpecifier(got, v, manager); again != got {
					t.Errorf("%s: moveSpecifier(%q, %q) = %q, then %q", manager, tt.spec, v, got, again)
				}
			}
		}
	}
}

func TestYarnMovesARangeThatBoundsNothingToTheNamedPreRelease(t *testing.T) {
	const stable, pre = "1.3.0", "1.3.0-beta.1"
	for _, tt := range []struct{ spec, version, want string }{
		{"", pre, "^1.3.0-beta.1"},
		{"*", pre, "^1.3.0-beta.1"},
		{">=0.0.0", pre, "^1.3.0-beta.1"},
		{"x", pre, "^1.3.0-beta.1"},
		{"* || ^1.0.0", pre, "^1.3.0-beta.1"},
		{"", stable, ""},
		{"*", stable, "*"},
		{"* || ^1.2.0-beta.1", stable, "*"},
		{"workspace:*", pre, "workspace:*"},
		{"workspace:^", pre, "workspace:^"},
		{"workspace:~", pre, "workspace:~"},
		{"workspace:>=0.0.0", pre, "workspace:*"},
	} {
		for _, manager := range []string{managerYarn1, managerYarnBerry} {
			if got := moveSpecifier(tt.spec, tt.version, manager); got != tt.want {
				t.Errorf("%s: moveSpecifier(%q, %q) = %q, want %q", manager, tt.spec, tt.version, got, tt.want)
			}
		}
	}
}

// anyTree is a workspace of one lockfile in which b, and the package app that
// is no module, require a by an empty specifier and *.
func anyTree(lock string) fstest.MapFS {
	file := func(s string) *fstest.MapFile { return &fstest.MapFile{Data: []byte(s)} }
	return fstest.MapFS{
		"package.json":     file(`{"name":"root","workspaces":["p/*"]}`),
		"yarn.lock":        file(lock),
		"p/a/package.json": file(`{"name":"a","version":"1.0.0"}`),
		"p/b/package.json": file(`{"name":"b","version":"1.0.0","dependencies":{"a":""},"peerDependencies":{"a":""}}`),
		"p/c/package.json": file(`{"name":"app","dependencies":{"a":"*"},"peerDependencies":{"a":"*"}}`),
	}
}

func TestPinAndSealMoveEmptyAndStarSpecifiersInABerryWorkspace(t *testing.T) {
	// The forms yarn writes: an empty specifier is "npm:" among the
	// dependencies and in the key.
	const before = `# yarn berry

__metadata:
  version: 10

"a@npm:, a@npm:*, a@workspace:p/a":
  version: 0.0.0-use.local
  resolution: "a@workspace:p/a"

"app@workspace:p/c":
  version: 0.0.0-use.local
  resolution: "app@workspace:p/c"
  dependencies:
    a: "npm:*"
  peerDependencies:
    a: "*"

"b@workspace:p/b":
  version: 0.0.0-use.local
  resolution: "b@workspace:p/b"
  dependencies:
    a: "npm:"
  peerDependencies:
    a: ""
`
	const want = `# yarn berry

__metadata:
  version: 10

"a@npm:^1.1.0-beta.1, a@workspace:p/a":
  version: 0.0.0-use.local
  resolution: "a@workspace:p/a"

"app@workspace:p/c":
  version: 0.0.0-use.local
  resolution: "app@workspace:p/c"
  dependencies:
    a: "npm:^1.1.0-beta.1"
  peerDependencies:
    a: ^1.1.0-beta.1

"b@workspace:p/b":
  version: 0.0.0-use.local
  resolution: "b@workspace:p/b"
  dependencies:
    a: "npm:^1.1.0-beta.1"
  peerDependencies:
    a: ^1.1.0-beta.1
`
	fsys := anyTree(before)
	units := []language.Unit{{Dir: "p/a", Name: "a", Version: "v1.1.0-beta.1"}, {Dir: "p/b", Name: "b", Version: "v1.0.1-beta.1"}}
	s, _ := Stages{}.Prepare(language.PrepareRequest{FS: fsys, Units: units, Tracked: allTracked})
	changes, err := s.Pin(fsys)
	if err != nil {
		t.Fatal(err)
	}
	stage(fsys, changes)
	for file, want := range map[string]string{
		"p/b/package.json": `{"name":"b","version":"1.0.1-beta.1","dependencies":{"a":"^1.1.0-beta.1"},"peerDependencies":{"a":"^1.1.0-beta.1"}}`,
		"p/c/package.json": `{"name":"app","dependencies":{"a":"^1.1.0-beta.1"},"peerDependencies":{"a":"^1.1.0-beta.1"}}`,
	} {
		if got := string(fsys[file].Data); got != want {
			t.Errorf("%s = %s, want %s", file, got, want)
		}
	}
	locks, err := s.Seal(units[:1], noTree{})
	if err != nil || len(locks) != 1 || string(locks[0].After) != want {
		t.Errorf("Seal = %v, want\n%s\ngot %+v", err, want, locks)
	}
}

// allTracked reports every file as tracked.
func allTracked(string) bool { return true }

// outsiderTree is two npm workspaces, in web and in api, each with a released
// package x, and packages of web that are no modules.
func outsiderTree() fstest.MapFS {
	file := func(s string) *fstest.MapFile { return &fstest.MapFile{Data: []byte(s)} }
	return fstest.MapFS{
		"web/package.json":        file(`{"name":"web","workspaces":["p/*"],"devDependencies":{"x":">=1.0.0 <2"}}`),
		"web/package-lock.json":   file(`{"packages":{"":{"devDependencies":{"x":">=1.0.0 <2"}},"p/app":{"dependencies":{"x":"^1.0.0"},"peerDependencies":{"x":"^1.0.0"}}}}`),
		"web/p/x/package.json":    file(`{"name":"x","version":"1.0.0"}`),
		"web/p/app/package.json":  file(`{"name":"app","version":"0.1.0","dependencies":{"x":"^1.0.0"},"peerDependencies":{"x":"^1.0.0"}}`),
		"web/p/ok/package.json":   file(`{"name":"ok","dependencies":{"x":">=1.0.0"}}`),
		"web/p/kept/package.json": file(`{"name":"kept","dependencies":{"x":"^1.0.0"}}`),
		"api/package.json":        file(`{"name":"api","workspaces":["p/*"]}`),
		"api/package-lock.json":   file(`{}`),
		"api/p/x/package.json":    file(`{"name":"x","version":"1.0.0"}`),
		"api/p/y/package.json":    file(`{"name":"y","dependencies":{"x":"^1.0.0"}}`),
	}
}

func outsiderModules() []config.Module {
	var out []config.Module
	for _, dir := range []string{"web/p/x", "web/p/kept", "api/p/x"} {
		out = append(out, config.Module{Path: dir, Language: config.LanguageTypeScript})
	}
	return append(out, config.Module{Path: "tools", Language: config.LanguageGo})
}

func TestPinAndTheReportMoveOnlyTheExcludingRequirementsOfPackagesThatAreNoModules(t *testing.T) {
	fsys := outsiderTree()
	got, err := Loader{}.ExcludedRequires(fsys, outsiderModules(), map[string]string{"web/p/x": "v2.0.0", "tools": "v2.0.0"}, allTracked)
	want := []language.ExcludedRequire{
		{Dir: "web", Requires: "web/p/x", Version: ">=1.0.0 <2"},
		{Dir: "web/p/app", Requires: "web/p/x", Version: "^1.0.0"},
	}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("ExcludedRequires = %+v, %v, want %+v", got, err, want)
	}
	s, _ := Stages{}.Prepare(language.PrepareRequest{
		FS: fsys, Config: config.Config{Modules: outsiderModules()}, Tracked: allTracked,
		Units: []language.Unit{{Dir: "web/p/x", Name: "x", Version: "v2.0.0"}},
	})
	changes, err := s.Pin(fsys)
	if err != nil {
		t.Fatal(err)
	}
	var files []string
	for _, c := range changes {
		files = append(files, c.File)
	}
	if want := []string{"web/p/x/package.json", "web/package.json", "web/p/app/package.json"}; !slices.Equal(files, want) {
		t.Fatalf("Pin changed %v, want %v", files, want)
	}
	stage(fsys, changes)
	if got := string(fsys["web/p/app/package.json"].Data); got != `{"name":"app","version":"0.1.0","dependencies":{"x":"^2.0.0"},"peerDependencies":{"x":"^2.0.0"}}` {
		t.Errorf("app = %s", got)
	}
	if again, err := s.Pin(fsys); err != nil || len(again) != 0 {
		t.Errorf("second Pin = %+v, %v, want nothing", again, err)
	}
	locks, err := s.Seal([]language.Unit{{Dir: "web/p/x"}}, noTree{})
	const lock = `{"packages":{"":{"devDependencies":{"x":">=1.0.0 <2 || ^2.0.0"}},"p/app":{"dependencies":{"x":"^2.0.0"},"peerDependencies":{"x":"^2.0.0"}}}}`
	if err != nil || len(locks) != 1 || string(locks[0].After) != lock {
		t.Errorf("Seal = %+v, %v, want %s", locks, err, lock)
	}
}

func TestTheReportListsTheInstalledPackagesTheReleaseLeavesBehindOnce(t *testing.T) {
	fsys := outsiderTree()
	fsys["web/package-lock.json"] = &fstest.MapFile{Data: []byte(`{"packages":{"":{"dependencies":{"i":"1.0.0"},"devDependencies":{"x":">=1.0.0 <2"}},` +
		`"node_modules/i":{"dependencies":{"x":"^1.0.0"},"peerDependencies":{"x":"^1.0.0"}},"node_modules/x":{"resolved":"p/x","link":true},"p/x":{"version":"1.0.0"}}}`)}
	before := string(fsys["web/package-lock.json"].Data)
	got, err := Loader{}.ExcludedRequires(fsys, outsiderModules(), map[string]string{"web/p/x": "v2.0.0"}, allTracked)
	want := []language.ExcludedRequire{
		{Dir: "web", Requires: "web/p/x", Version: ">=1.0.0 <2"},
		{Dir: "web/node_modules/i", Requires: "web/p/x", Version: "^1.0.0", Installed: true},
		{Dir: "web/p/app", Requires: "web/p/x", Version: "^1.0.0"},
	}
	if err != nil || !slices.Equal(got, want) {
		t.Errorf("ExcludedRequires = %+v, %v, want %+v", got, err, want)
	}
	if after := string(fsys["web/package-lock.json"].Data); after != before {
		t.Errorf("ExcludedRequires changed the lockfile to %s", after)
	}
	// A yarn workspace that releases beside it, whose lockfile changes too, hides none of them.
	mixed := maps.Clone(fsys)
	delete(mixed, "api/package-lock.json")
	mixed["api/yarn.lock"] = &fstest.MapFile{Data: []byte("# yarn lockfile v1\n\n\nx@^1.0.0:\n  version \"1.5.0\"\n")}
	both := map[string]string{"web/p/x": "v2.0.0", "api/p/x": "v2.0.0"}
	if got, err := (Loader{}).ExcludedRequires(mixed, outsiderModules(), both, allTracked); err != nil || !slices.Contains(got, want[1]) {
		t.Errorf("ExcludedRequires beside a yarn workspace = %+v, %v, want %+v among them", got, err, want[1])
	}
	// Only an npm lockfile says which copy an installed package resolves to.
	delete(fsys, "web/package-lock.json")
	fsys["web/yarn.lock"] = &fstest.MapFile{Data: []byte("# yarn lockfile v1\n\n\nx@^1.0.0:\n  version \"1.5.0\"\n")}
	got, err = Loader{}.ExcludedRequires(fsys, outsiderModules(), map[string]string{"web/p/x": "v2.0.0"}, allTracked)
	if want := []language.ExcludedRequire{want[0], want[2]}; err != nil || !slices.Equal(got, want) {
		t.Errorf("ExcludedRequires in a yarn workspace = %+v, %v, want %+v", got, err, want)
	}
}

func TestAPnpmWorkspaceMovesNoRange(t *testing.T) {
	fsys := outsiderTree()
	delete(fsys, "web/package-lock.json")
	fsys["web/pnpm-lock.yaml"] = &fstest.MapFile{}
	fsys["web/p/kept/package.json"] = &fstest.MapFile{Data: []byte(`{"name":"kept","dependencies":{"x":">=1.0.0 <2"},"devDependencies":{"x":"workspace:^1.0.0"}}`)}
	released := map[string]string{"web/p/x": "v2.0.0"}
	if got, err := (Loader{}).ExcludedRequires(fsys, outsiderModules(), released, allTracked); err != nil || len(got) != 0 {
		t.Errorf("ExcludedRequires = %+v, %v, want none", got, err)
	}
	s, _ := Stages{}.Prepare(language.PrepareRequest{FS: fsys, Tracked: allTracked, Units: []language.Unit{
		{Dir: "web/p/x", Name: "x", Version: "v2.0.0"},
		{Dir: "web/p/kept", Name: "kept", Version: "v2.0.0"},
	}})
	changes, err := s.Pin(fsys)
	if err != nil || len(changes) != 2 || string(changes[1].After) != `{"name":"kept","dependencies":{"x":">=1.0.0 <2"},"devDependencies":{"x":"workspace:^2.0.0"}}` {
		t.Errorf("Pin = %+v, %v", changes, err)
	}
}

func TestExcludedRequiresAndPinFailOnAWorkspaceTheyCannotRead(t *testing.T) {
	released := map[string]string{"web/p/x": "v2.0.0"}
	for name, edit := range map[string]func(fstest.MapFS){
		"no lockfile":        func(f fstest.MapFS) { delete(f, "web/package-lock.json") },
		"released manifest":  func(f fstest.MapFS) { delete(f, "web/p/x/package.json") },
		"no workspace root":  func(f fstest.MapFS) { delete(f, "web/package.json") },
		"malformed lockfile": func(f fstest.MapFS) { f["web/package-lock.json"] = &fstest.MapFile{Data: []byte("{")} },
		"member manifest":    func(f fstest.MapFS) { f["web/p/app/package.json"] = &fstest.MapFile{Data: []byte("{")} },
		"workspace packages": func(f fstest.MapFS) { f["web/pnpm-workspace.yaml"] = &fstest.MapFile{Data: []byte("a: [\n")} },
	} {
		fsys := outsiderTree()
		edit(fsys)
		if _, err := (Loader{}).ExcludedRequires(fsys, outsiderModules(), released, allTracked); err == nil {
			t.Errorf("%s: ExcludedRequires succeeded", name)
		}
		s, _ := Stages{}.Prepare(language.PrepareRequest{FS: fsys, Tracked: allTracked, Units: []language.Unit{{Dir: "web/p/x", Name: "x", Version: "v2.0.0"}}})
		if _, err := s.Pin(fsys); err == nil && name != "malformed lockfile" {
			t.Errorf("%s: Pin succeeded", name)
		}
	}
}

func TestAPackageThatGitDoesNotTrackIsNeitherChangedNorListed(t *testing.T) {
	fsys := outsiderTree()
	fsys["web/p/ignored/package.json"] = &fstest.MapFile{Data: []byte(`{"name":"ignored","dependencies":{"x":"^1.0.0"}}`)}
	// An ignored manifest is not read, so one that does not parse fails nothing.
	fsys["web/p/broken/package.json"] = &fstest.MapFile{Data: []byte("{")}
	released := map[string]string{"web/p/x": "v2.0.0"}
	units := []language.Unit{{Dir: "web/p/x", Name: "x", Version: "v2.0.0"}}
	some := func(p string) bool { return p != "web/p/ignored/package.json" && p != "web/p/broken/package.json" }
	for name, tt := range map[string]struct {
		tracked func(string) bool
		dirs    []string
	}{
		"some ignored": {some, []string{"web", "web/p/app"}},
		"none tracked": {nil, nil},
	} {
		got, err := Loader{}.ExcludedRequires(fsys, outsiderModules(), released, tt.tracked)
		var dirs []string
		for _, e := range got {
			dirs = append(dirs, e.Dir)
		}
		if err != nil || !slices.Equal(dirs, tt.dirs) {
			t.Errorf("%s: ExcludedRequires = %v, %v, want %v", name, dirs, err, tt.dirs)
		}
		s, _ := Stages{}.Prepare(language.PrepareRequest{
			FS: fsys, Config: config.Config{Modules: outsiderModules()}, Units: units, Tracked: tt.tracked,
		})
		changes, err := s.Pin(fsys)
		if err != nil {
			t.Fatal(err)
		}
		var files []string
		for _, c := range changes {
			files = append(files, c.File)
		}
		want := []string{"web/p/x/package.json"}
		for _, dir := range tt.dirs {
			want = append(want, path.Join(dir, manifestName))
		}
		if !slices.Equal(files, want) {
			t.Errorf("%s: Pin changed %v, want %v", name, files, want)
		}
	}
}

func TestAPackageInTheDirectoryOfAModuleOfAnotherLanguageHasItsRangeMovedAndListed(t *testing.T) {
	for _, lang := range []string{config.LanguageGo, config.LanguageGeneric} {
		fsys := fstest.MapFS{
			"package.json":      {Data: []byte(`{"workspaces":["a"],"devDependencies":{"a":"^1.0.0"}}`)},
			"package-lock.json": {Data: []byte(`{}`)},
			"a/package.json":    {Data: []byte(`{"name":"a","version":"1.0.0"}`)},
		}
		modules := []config.Module{{Path: ".", Language: lang}, {Path: "a", Language: config.LanguageTypeScript}}
		got, err := Loader{}.ExcludedRequires(fsys, modules, map[string]string{".": "v2.0.0", "a": "v2.0.0"}, allTracked)
		if want := []language.ExcludedRequire{{Dir: ".", Requires: "a", Version: "^1.0.0"}}; err != nil || !slices.Equal(got, want) {
			t.Errorf("%s: ExcludedRequires = %+v, %v, want %+v", lang, got, err, want)
		}
		s, _ := Stages{}.Prepare(language.PrepareRequest{
			FS: fsys, Config: config.Config{Modules: modules}, Tracked: allTracked,
			Units: []language.Unit{{Dir: "a", Name: "a", Version: "v2.0.0"}},
		})
		changes, err := s.Pin(fsys)
		if err != nil || len(changes) != 2 || changes[1].File != "package.json" ||
			string(changes[1].After) != `{"workspaces":["a"],"devDependencies":{"a":"^2.0.0"}}` {
			t.Errorf("%s: Pin = %+v, %v", lang, changes, err)
		}
	}
}

// A lockfile cannot record a version that the registry does not hold yet, so
// the requirement of ui/x on lib/a stays while that of lib/b moves.
func TestReleaseLeavesARequirementOnAPackageOfAnotherWorkspaceAlone(t *testing.T) {
	const (
		workspace = "packages: [\"*\"]\n"
		envLock   = "---\nlockfileVersion: '9.0'\n\nimporters:\n\n  .:\n    configDependencies: {}\n\n---\n"
		libLock   = envLock + "importers:\n\n  a: {}\n\n  b:\n    dependencies:\n      a:\n        specifier: ^1.2.0\n        version: link:../a\n"
		uiLock    = envLock + "importers:\n\n  x:\n    devDependencies:\n      a:\n        specifier: ^1.2.0\n        version: 1.2.0\n"
	)
	fsys := fstest.MapFS{
		"lib/pnpm-workspace.yaml": {Data: []byte(workspace)},
		"lib/pnpm-lock.yaml":      {Data: []byte(libLock)},
		"lib/a/package.json":      {Data: []byte(`{"name":"a","version":"1.2.0"}`)},
		"lib/b/package.json":      {Data: []byte(`{"name":"b","version":"1.2.0","dependencies":{"a":"^1.2.0"}}`)},
		"ui/pnpm-workspace.yaml":  {Data: []byte(workspace)},
		"ui/pnpm-lock.yaml":       {Data: []byte(uiLock)},
		"ui/x/package.json":       {Data: []byte(`{"name":"x","version":"1.2.0","peerDependencies":{"a":"^1.2.0"},"devDependencies":{"a":"^1.2.0"}}`)},
	}
	units := []language.Unit{
		{Dir: "lib/a", Name: "a", Version: "v1.3.0", Distribution: "registry"},
		{Dir: "ui/x", Name: "x", Version: "v1.3.0", Distribution: "registry"},
		{Dir: "lib/b", Name: "b", Version: "v1.3.0", Level: 1, Distribution: "registry"},
	}
	s, _ := Stages{}.Prepare(language.PrepareRequest{FS: fsys, Units: units})
	changes, err := s.Pin(fsys)
	if err != nil {
		t.Fatal(err)
	}
	stage(fsys, changes)
	changes, err = s.Seal(units, noTree{})
	if err != nil {
		t.Fatal(err)
	}
	stage(fsys, changes)
	for file, want := range map[string]string{
		"lib/a/package.json": `{"name":"a","version":"1.3.0"}`,
		"lib/b/package.json": `{"name":"b","version":"1.3.0","dependencies":{"a":"^1.3.0"}}`,
		"ui/x/package.json":  `{"name":"x","version":"1.3.0","peerDependencies":{"a":"^1.2.0"},"devDependencies":{"a":"^1.2.0"}}`,
		"lib/pnpm-lock.yaml": strings.Replace(libLock, "^1.2.0", "^1.3.0", 1),
		"ui/pnpm-lock.yaml":  uiLock,
	} {
		if got := string(fsys[file].Data); got != want {
			t.Errorf("%s =\n%s\nwant\n%s", file, got, want)
		}
	}
}
