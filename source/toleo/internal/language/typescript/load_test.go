package typescript

import (
	"reflect"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/language"
	"github.com/pedromvgomes/toleo/internal/language/languagetest"
)

func TestLoaderHoldsTheContractOnEveryManager(t *testing.T) {
	for _, m := range managers {
		t.Run(m.dir, func(t *testing.T) {
			languagetest.Run(t, languagetest.Fixture{
				Loader:   Loader{},
				FS:       fixture(t, m.dir+"/before"),
				Module:   config.Module{Path: "packages/b", Language: config.LanguageTypeScript, Distribution: config.DistributionRegistry},
				Requires: []string{"@acme/a"},
			})
		})
	}
}

func TestStagesHoldTheContract(t *testing.T) {
	languagetest.RunStages(t, languagetest.StagesFixture{
		Stages:   Stages{},
		FS:       fixture(t, "npm/before"),
		Config:   config.Config{Modules: []config.Module{{Path: "packages/a", Language: config.LanguageTypeScript}}},
		Units:    releaseUnits(),
		Unserved: language.Unit{Dir: "packages/a", Name: "@acme/a", Version: "v1.3.0", Distribution: "zip"},
	})
}

func TestLoadReadsTheManifest(t *testing.T) {
	for _, m := range managers {
		t.Run(m.dir, func(t *testing.T) {
			fsys := fixture(t, m.dir+"/before")
			got, err := Loader{}.Load(fsys, config.Module{Path: "packages/b", Language: config.LanguageTypeScript})
			if err != nil {
				t.Fatal(err)
			}
			want := language.Loaded{
				Name: "@acme/b", Root: ".", Version: "1.0.0", ManifestPath: "packages/b/package.json",
				Distribution: config.DistributionRegistry,
				Requires:     []language.Require{{Name: "@acme/a", Version: "^1.2.0"}},
			}
			if !reflect.DeepEqual(got, want) {
				t.Errorf("Load = %+v, want %+v", got, want)
			}
			if mgr, err := managerOf(fsys, "."); err != nil || mgr != m.manager {
				t.Errorf("managerOf = %q, %v, want %q", mgr, err, m.manager)
			}
		})
	}
}

func TestLoadNormalisesABareVersionToTagFormAndKeepsEverySpecifierElse(t *testing.T) {
	fsys := fixture(t, "npm/before")
	fsys["packages/c/package.json"] = &fstest.MapFile{Data: []byte(`{
  "name": "@acme/c",
  "devDependencies": {"@acme/a": "1.2.0", "left-pad": "^1.0.0"},
  "dependencies": {"@acme/b": "workspace:^", "@acme/c": "1.0.0"},
  "optionalDependencies": {"@acme/a": "~1.2.0-rc.1"},
  "peerDependencies": {"@acme/a": 7}
}`)}
	got, err := Loader{}.Load(fsys, config.Module{Path: "packages/c", Language: config.LanguageTypeScript})
	if err != nil {
		t.Fatal(err)
	}
	want := []language.Require{
		{Name: "@acme/b", Version: "workspace:^"},
		{Name: "@acme/a", Version: "v1.2.0", Exact: true},
		{Name: "@acme/a", Version: "~1.2.0-rc.1"},
	}
	if !reflect.DeepEqual(got.Requires, want) {
		t.Errorf("Requires = %+v, want %+v", got.Requires, want)
	}
}

func TestDistributionDefaultsFromPrivate(t *testing.T) {
	fsys := fixture(t, "npm/before")
	tests := []struct {
		dir      string
		declared string
		want     string
	}{
		{"packages/a", "", config.DistributionRegistry},
		{"packages/c", "", config.DistributionTag},
		{"packages/c", config.DistributionTag, config.DistributionTag},
		{"packages/c", config.DistributionAssets, config.DistributionTag},
		{"packages/a", config.DistributionRegistry, config.DistributionRegistry},
	}
	for _, tt := range tests {
		m := config.Module{Path: tt.dir, Language: config.LanguageTypeScript, Distribution: tt.declared, DistributionDeclared: tt.declared != ""}
		got, err := Loader{}.Load(fsys, m)
		if err != nil || got.Distribution != tt.want {
			t.Errorf("Load(%s, %q) = %q, %v, want %q", tt.dir, tt.declared, got.Distribution, err, tt.want)
		}
	}
}

func TestLoadRefusesWhatItCannotRead(t *testing.T) {
	root := `{"name":"root","workspaces":["p/*"]}`
	tests := []struct {
		name string
		fsys fstest.MapFS
		want string
		dist string
	}{
		{"no package.json", fstest.MapFS{}, "module p/x:", ""},
		{"malformed package.json", fstest.MapFS{"p/x/package.json": {Data: []byte(`{"name"`)}}, "malformed JSON", ""},
		{"no name", fstest.MapFS{"p/x/package.json": {Data: []byte(`{"version":"1.0.0"}`)}}, "has no name", ""},
		{"empty name", fstest.MapFS{"p/x/package.json": {Data: []byte(`{"name":""}`)}}, "has no name", ""},
		{"no workspace root", fstest.MapFS{"p/x/package.json": {Data: []byte(`{"name":"x"}`)}}, "no workspace root", ""},
		{"malformed ancestor", fstest.MapFS{
			"p/x/package.json": {Data: []byte(`{"name":"x"}`)},
			"package.json":     {Data: []byte(`{`)},
		}, "package.json: malformed JSON", ""},
		{"no lockfile", fstest.MapFS{
			"p/x/package.json": {Data: []byte(`{"name":"x"}`)},
			"package.json":     {Data: []byte(root)},
		}, "no lockfile", ""},
		{"two lockfiles", fstest.MapFS{
			"p/x/package.json":  {Data: []byte(`{"name":"x"}`)},
			"package.json":      {Data: []byte(root)},
			"package-lock.json": {Data: []byte(`{}`)},
			"pnpm-lock.yaml":    {Data: []byte(``)},
		}, "more than one lockfile in .: package-lock.json, pnpm-lock.yaml", ""},
		{"unrecognised lockfile", fstest.MapFS{
			"p/x/package.json": {Data: []byte(`{"name":"x"}`)},
			"package.json":     {Data: []byte(root)},
			"bun.lock":         {Data: []byte(``)},
		}, "unrecognised lockfile bun.lock", ""},
		{"unrecognised yarn.lock", fstest.MapFS{
			"p/x/package.json": {Data: []byte(`{"name":"x"}`)},
			"package.json":     {Data: []byte(root)},
			"yarn.lock":        {Data: []byte("# something else\n")},
		}, "unrecognised yarn.lock", ""},
		{"unreadable yarn.lock", fstest.MapFS{
			"p/x/package.json": {Data: []byte(`{"name":"x"}`)},
			"package.json":     {Data: []byte(root)},
			"yarn.lock":        {Mode: 1 << 31},
		}, "yarn.lock", ""},
		{"registry on a private package", fstest.MapFS{
			"p/x/package.json":  {Data: []byte(`{"name":"x","private":true}`)},
			"package.json":      {Data: []byte(root)},
			"package-lock.json": {Data: []byte(`{}`)},
		}, "distribution registry is not possible for a private package", config.DistributionRegistry},
		{"malformed sibling", fstest.MapFS{
			"p/x/package.json":  {Data: []byte(`{"name":"x","dependencies":{"y":"1.0.0"}}`)},
			"p/y/package.json":  {Data: []byte(`{`)},
			"package.json":      {Data: []byte(root)},
			"package-lock.json": {Data: []byte(`{}`)},
		}, "p/y/package.json: malformed JSON", ""},
		{"malformed pnpm workspace", fstest.MapFS{
			"p/x/package.json":    {Data: []byte(`{"name":"x","dependencies":{"y":"1.0.0"}}`)},
			"pnpm-workspace.yaml": {Data: []byte("packages: [\n")},
			"pnpm-lock.yaml":      {Data: []byte(``)},
		}, "pnpm-workspace.yaml", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := config.Module{Path: "p/x", Language: config.LanguageTypeScript, Distribution: tt.dist, DistributionDeclared: tt.dist != ""}
			_, err := Loader{}.Load(tt.fsys, m)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("Load error = %v, want it to contain %q", err, tt.want)
			}
		})
	}
}

func TestLoadFindsTheRootThroughAPnpmWorkspaceFileAndSkipsSiblingsWithoutAName(t *testing.T) {
	fsys := fstest.MapFS{
		"pnpm-workspace.yaml": {Data: []byte("packages:\n  - 'p/*'\n")},
		"pnpm-lock.yaml":      {Data: []byte("")},
		"p/x/package.json":    {Data: []byte(`{"name":"x","dependencies":{"y":"1.0.0","z":"1.0.0"}}`)},
		"p/y/package.json":    {Data: []byte(`{"name":"y"}`)},
		"p/z/package.json":    {Data: []byte(`{}`)},
	}
	got, err := Loader{}.Load(fsys, config.Module{Path: "p/x", Language: config.LanguageTypeScript})
	if err != nil {
		t.Fatal(err)
	}
	if want := []language.Require{{Name: "y", Version: "v1.0.0", Exact: true}}; !reflect.DeepEqual(got.Requires, want) {
		t.Errorf("Requires = %+v, want %+v", got.Requires, want)
	}
}

func TestLoadReportsTheWorkspaceRootOfAPackageWithoutDependencies(t *testing.T) {
	fsys := fstest.MapFS{
		"web/package.json":      {Data: []byte(`{"workspaces":["p/*"]}`)},
		"web/package-lock.json": {Data: []byte(`{}`)},
		"web/p/x/package.json":  {Data: []byte(`{"name":"x"}`)},
	}
	got, err := Loader{}.Load(fsys, config.Module{Path: "web/p/x", Language: config.LanguageTypeScript})
	if err != nil || got.Root != "web" {
		t.Errorf("Root = %q, %v, want web", got.Root, err)
	}
}

func TestScopedLoaderReadsTheWorkspaceMembersOnce(t *testing.T) {
	fsys := fstest.MapFS{
		"package.json":      {Data: []byte(`{"workspaces":["p/*"]}`)},
		"package-lock.json": {Data: []byte(`{}`)},
		"p/x/package.json":  {Data: []byte(`{"name":"x","dependencies":{"y":"1.0.0"}}`)},
		"p/y/package.json":  {Data: []byte(`{"name":"y","dependencies":{"x":"1.0.0"}}`)},
	}
	l := Loader{}.Scope(fsys)
	x, err := l.Load(fsys, config.Module{Path: "p/x", Language: config.LanguageTypeScript})
	if err != nil || len(x.Requires) != 1 {
		t.Fatalf("Load x = %+v, %v", x, err)
	}
	// The members were read for x; a tree that no longer lists them still
	// serves y from what was read.
	delete(fsys, "p/x/package.json")
	y, err := l.Load(fsys, config.Module{Path: "p/y", Language: config.LanguageTypeScript})
	if err != nil || len(y.Requires) != 1 || y.Requires[0].Name != "x" {
		t.Errorf("Load y = %+v, %v, want its requirement on x", y, err)
	}
}

func TestScopedLoaderDoesNotRememberAFailure(t *testing.T) {
	fsys := fstest.MapFS{
		"package.json":      {Data: []byte(`{"workspaces":["p/*"]}`)},
		"package-lock.json": {Data: []byte(`{}`)},
		"p/x/package.json":  {Data: []byte(`{"name":"x","dependencies":{"y":"1.0.0"}}`)},
		"p/y/package.json":  {Data: []byte(`{`)},
	}
	l := Loader{}.Scope(fsys)
	m := config.Module{Path: "p/x", Language: config.LanguageTypeScript}
	if _, err := l.Load(fsys, m); err == nil {
		t.Fatal("Load read a malformed sibling")
	}
	fsys["p/y/package.json"] = &fstest.MapFile{Data: []byte(`{"name":"y"}`)}
	if got, err := l.Load(fsys, m); err != nil || len(got.Requires) != 1 {
		t.Errorf("Load after the repair = %+v, %v", got, err)
	}
}

func TestSpecifierAdmits(t *testing.T) {
	for _, c := range []struct {
		spec, version string
		want          bool
	}{
		{"*", "v2.0.0-rc.1", true},
		{"", "v2.0.0-rc.1", true},
		{"workspace:*", "v2.0.0-rc.1", true},
		{"workspace:^", "v2.0.0-rc.1", true},
		{"workspace:~", "v2.0.0-rc.1", true},
		{"workspace:../a", "v2.0.0", true},
		{"file:../a", "v2.0.0", true},
		{"link:../a", "v2.0.0", true},
		{"npm:@acme/other@^1.0.0", "v2.0.0", true},
		{"git+https://example.com/a.git", "v2.0.0", true},
		{"https://example.com/a.tgz", "v2.0.0", true},
		{"latest", "v2.0.0", true},
		{"^1.1.0", "v1.2.0", true},
		{"^1.1.0", "1.2.0", true},
		{"^1.1.0", "v2.0.0", false},
		{"^1.1.0", "v1.2.0-beta.1", false},
		{"workspace:^1.1.0", "v1.2.0", true},
		{"workspace:^1.1.0", "v2.0.0", false},
		{">=1.0.0 || ^1.2.0-beta.1", "v1.2.0-beta.1", true},
		{"v1.1.0", "v1.1.0", true},
		{"v1.1.0", "v1.1.1", false},
	} {
		if got := specifierAdmits(c.spec, c.version, managerNPM); got != c.want {
			t.Errorf("specifierAdmits(%q, %q) = %v, want %v", c.spec, c.version, got, c.want)
		}
	}
}

func TestOnlyYarnReadsAnEmptySpecifierAndStarAsRanges(t *testing.T) {
	for _, m := range managers {
		fsys := fixture(t, m.dir+"/before")
		for spec, always := range map[string]bool{"": false, "*": false, "workspace:*": true} {
			got, err := Loader{}.Admits(fsys, "packages/b", language.Require{Version: spec}, "v2.0.0-rc.1")
			if want := always || !isYarn(m.manager); err != nil || got != want {
				t.Errorf("%s: Admits(%q) = %v, %v, want %v", m.dir, spec, got, err, want)
			}
		}
	}
}

func TestAdmitsEverythingOnlyInAPnpmWorkspace(t *testing.T) {
	r := language.Require{Name: "@acme/a", Version: "v1.2.0", Exact: true}
	for _, m := range managers {
		got, err := Loader{}.Admits(fixture(t, m.dir+"/before"), "packages/b", r, "v2.0.0")
		if err != nil || got != (m.manager == managerPNPM) {
			t.Errorf("%s: Admits = %v, %v", m.dir, got, err)
		}
	}
}

func TestRequiresPrereleaseJudgesTheSpecifierPinLeaves(t *testing.T) {
	for _, m := range managers {
		fsys := fixture(t, m.dir+"/before")
		for _, c := range []struct {
			r    language.Require
			want bool
		}{
			{language.Require{Version: "v1.1.0", Exact: true}, true},
			{language.Require{Version: "^1.1.0"}, true},
			{language.Require{Version: "^1.2.0-beta.1"}, true},
			{language.Require{Version: "workspace:^"}, true},
			{language.Require{Version: "workspace:^1.1.0"}, true},
			{language.Require{Version: "^1.1.0 || ^1.2.0-beta.1"}, false},
			{language.Require{Version: ">=1.0.0"}, false},
			{language.Require{Version: "file:../a"}, false},
			// Only yarn reads * as a range, which Pin moves to the pre-release.
			{language.Require{Version: "*"}, isYarn(m.manager)},
			{language.Require{Version: ">=0.0.0"}, isYarn(m.manager)},
		} {
			for _, version := range []string{"v1.2.0-beta.2", "1.2.0-beta.2"} {
				got, err := Loader{}.RequiresPrerelease(fsys, "packages/b", c.r, version)
				if err != nil || got != c.want {
					t.Errorf("%s: RequiresPrerelease(%q, %q) = %v, %v, want %v", m.dir, c.r.Version, version, got, err, c.want)
				}
			}
		}
	}
}

func TestAdmitsNeedsAWorkspaceAndItsManager(t *testing.T) {
	for want, fsys := range map[string]fstest.MapFS{
		"no workspace root": {},
		"no lockfile":       {"package.json": {Data: []byte(`{"workspaces":["packages/*"]}`)}},
	} {
		admits, err := Loader{}.Admits(fsys, "packages/b", language.Require{}, "v1.0.0")
		if admits || err == nil || !strings.Contains(err.Error(), "module packages/b: "+want) {
			t.Errorf("Admits = %v, %v, want an error with %q for the module", admits, err, want)
		}
		needs, err := Loader{}.RequiresPrerelease(fsys, "packages/b", language.Require{}, "v1.0.0-beta.1")
		if needs || err == nil || !strings.Contains(err.Error(), "module packages/b: "+want) {
			t.Errorf("RequiresPrerelease = %v, %v, want an error with %q for the module", needs, err, want)
		}
		if manager, err := managerFor(fsys, "packages/b"); manager != "" || err == nil {
			t.Errorf("managerFor = %q, %v, want an empty manager and an error", manager, err)
		}
	}
}
