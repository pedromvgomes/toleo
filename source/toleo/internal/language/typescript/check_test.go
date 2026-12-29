package typescript

import (
	"reflect"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/language"
)

// checkTree is a workspace of the modules a and b and the package app, which
// is no module, where b has the given sections and a is at version. The module
// other sits in a workspace of its own.
func checkTree(version, sections string) fstest.MapFS {
	file := func(s string) *fstest.MapFile { return &fstest.MapFile{Data: []byte(s)} }
	return fstest.MapFS{
		"package.json":              file(`{"workspaces": ["packages/*"]}`),
		"packages/a/package.json":   file(`{"name": "a", "version": "` + version + `"}`),
		"packages/b/package.json":   file(`{"name": "b", "version": "1.0.0", ` + sections + `}`),
		"packages/app/package.json": file(`{"name": "app", "version": "0.0.0-dev"}`),
		"else/package.json":         file(`{"workspaces": ["*"]}`),
		"else/other/package.json":   file(`{"name": "other", "version": "1.0.0-rc.1"}`),
	}
}

func checkRequest(version, sections, planned string) language.CheckRequest {
	cfg := config.Config{Modules: []config.Module{
		{Path: "packages/a", Language: config.LanguageTypeScript},
		{Path: "packages/b", Language: config.LanguageTypeScript},
		{Path: "else/other", Language: config.LanguageTypeScript},
		{Path: "go", Language: config.LanguageGo},
	}}
	return language.CheckRequest{
		FS: checkTree(version, sections), Config: cfg,
		Units: []language.Unit{{Dir: "packages/b", Version: planned, Language: config.LanguageTypeScript}},
	}
}

func TestCheckRefusesAStableVersionThatNeedsAPreRelease(t *testing.T) {
	for name, tc := range map[string]struct {
		version, spec string
		refused       bool
	}{
		"a caret pre-release":                 {"1.2.0-beta.1", "^1.2.0-beta.1", true},
		"an exact pre-release":                {"1.2.0-beta.1", "1.2.0-beta.1", true},
		"a lower bound":                       {"1.2.0-beta.1", ">1.2.0-beta.1 <2.0.0", true},
		"a pre-release in every alternative":  {"1.2.0-beta.1", "^1.2.0-beta.1 || ~2.0.0-rc.1", true},
		"workspace with a range":              {"1.2.0-beta.1", "workspace:^1.2.0-beta.1", true},
		"workspace:* on a pre-release":        {"1.2.0-beta.1", "workspace:*", true},
		"workspace:^ on a pre-release":        {"1.2.0-beta.1", "workspace:^", true},
		"workspace:~ on a pre-release":        {"1.2.0-beta.1", "workspace:~", true},
		"workspace:* on a stable version":     {"1.2.0", "workspace:*", false},
		"a stable alternative":                {"1.2.0-beta.1", ">=1.0.0 || ^1.2.0-beta.1", false},
		"a pre-release upper bound":           {"1.2.0-beta.1", "<2.0.0-rc.1", false},
		"a pre-release inclusive upper bound": {"1.2.0-beta.1", ">=1.0.0 <=2.0.0-rc.1", false},
		"a stable range":                      {"1.2.0-beta.1", "^1.1.0", false},
		"any version":                         {"1.2.0-beta.1", "*", false},
		"a specifier that is no range":        {"1.2.0-beta.1", "file:../a", false},
	} {
		t.Run(name, func(t *testing.T) {
			got := Stages{}.Check(checkRequest(tc.version, `"dependencies": {"a": "`+tc.spec+`"}`, "v1.0.1"))
			if (len(got) == 1) != tc.refused || len(got) > 1 {
				t.Errorf("violations = %+v, refused %v", got, tc.refused)
			}
		})
	}
}

func TestPrereleaseRequiredNamesTheLowestOrNone(t *testing.T) {
	for spec, want := range map[string]string{
		"^1.2.0-beta.1 || ~2.0.0-rc.1": "v1.2.0-beta.1",
		"~2.0.0-rc.1 || ^1.2.0-beta.1": "v1.2.0-beta.1",
		"^1.2.0-beta.1 || >=1.0.0":     "",
		"file:../a":                    "",
	} {
		if got, needs := prereleaseRequired(spec, "v1.2.0-beta.1"); got != want || needs != (want != "") {
			t.Errorf("prereleaseRequired(%q) = %q, %v, want %q", spec, got, needs, want)
		}
	}
}

func TestCheckNamesEachRequirementOnceInEverySection(t *testing.T) {
	req := checkRequest("1.2.0-beta.1", `"dependencies": {"a": "^1.2.0-beta.1", "app": "0.0.0-dev", "b": "1.0.0-rc.1", "other": "1.0.0-rc.1"},
		"devDependencies": {"a": "^1.2.0-beta.1"}, "peerDependencies": {"a": "workspace:*"},
		"optionalDependencies": {"a": ">=1.2.0-rc.1 || ^1.2.0-beta.1"}`, "v1.0.1")
	var want []language.Violation
	for _, spec := range []string{">=1.2.0-rc.1 || ^1.2.0-beta.1", "^1.2.0-beta.1", "workspace:*"} {
		want = append(want, language.Violation{
			ID: language.ViolationPrereleaseDependency, Module: "packages/b",
			Detail: "require a " + spec + " is on a pre-release: release a as stable too",
		})
	}
	if got := (Stages{}).Check(req); !reflect.DeepEqual(got, want) {
		t.Errorf("violations = %+v, want %+v", got, want)
	}

	// The lowest pre-release the range names is what a stable tag has to reach.
	req.Tags = map[string][]string{"packages/a": {"v1.2.0"}}
	want[0].Detail = "require a >=1.2.0-rc.1 || ^1.2.0-beta.1 is on a pre-release: move the requirement to v1.2.0 in an ordinary change first"
	if got := (Stages{}).Check(req); got[0] != want[0] {
		t.Errorf("violation = %+v, want %+v", got[0], want[0])
	}
}

func TestCheckJudgesOnlyUnitsPlannedAtAStableVersion(t *testing.T) {
	for _, planned := range []string{"", "v1.0.1-beta.1"} {
		if got := (Stages{}).Check(checkRequest("1.2.0-beta.1", `"dependencies": {"a": "^1.2.0-beta.1"}`, planned)); got != nil {
			t.Errorf("planned %q: violations = %+v", planned, got)
		}
	}
}

func TestPromotingAPackageAndItsDependentTogetherPassesCheck(t *testing.T) {
	for _, spec := range []string{">=1.2.0-beta.1 <2.0.0", "workspace:>=1.2.0-beta.1 <2.0.0"} {
		req := checkRequest("1.2.0-beta.1", `"dependencies": {"a": "`+spec+`"}`, "v1.2.0")
		req.Units = append(req.Units, language.Unit{Dir: "packages/a", Name: "a", Version: "v1.2.0", Language: config.LanguageTypeScript})
		fsys := req.FS.(fstest.MapFS)
		fsys["package-lock.json"] = &fstest.MapFile{}
		s, err := Stages{}.Prepare(language.PrepareRequest{FS: fsys, Config: req.Config, Units: req.Units})
		if err != nil {
			t.Fatal(err)
		}
		changes, err := s.Pin(fsys)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range changes {
			fsys[c.File] = &fstest.MapFile{Data: c.After}
		}
		if got := (Stages{}).Check(req); got != nil {
			t.Errorf("%s: violations = %+v", spec, got)
		}
	}
}

func TestCheckAsksForARangeEditWhenTheSiblingReleasesAsStable(t *testing.T) {
	// A pnpm workspace moves no range, so the requirement reaches Check as written.
	req := checkRequest("1.2.0", `"dependencies": {"a": ">=1.2.0-beta.1 <2.0.0"}`, "v1.2.0")
	req.Units = append(req.Units, language.Unit{Dir: "packages/a", Version: "v1.2.0", Language: config.LanguageTypeScript})
	want := []language.Violation{{
		ID: language.ViolationPrereleaseDependency, Module: "packages/b",
		Detail: "require a >=1.2.0-beta.1 <2.0.0 is on a pre-release, and a releases as v1.2.0: edit the range to accept it, such as by adding || ^1.2.0, in an ordinary change first",
	}}
	if got := (Stages{}).Check(req); !reflect.DeepEqual(got, want) {
		t.Errorf("violations = %+v, want %+v", got, want)
	}
	// A release below the pre-release does not satisfy the requirement.
	req = checkRequest("1.2.0", `"dependencies": {"a": "^2.0.0-beta.1"}`, "v1.2.0")
	req.Units = append(req.Units, language.Unit{Dir: "packages/a", Version: "v1.2.0", Language: config.LanguageTypeScript})
	want[0].Detail = "require a ^2.0.0-beta.1 is on a pre-release: release a as stable too"
	if got := (Stages{}).Check(req); !reflect.DeepEqual(got, want) {
		t.Errorf("violations = %+v, want %+v", got, want)
	}
}

func TestCheckReportsAWorkspaceItCannotRead(t *testing.T) {
	for name, file := range map[string]*fstest.MapFile{"missing": nil, "invalid": {Data: []byte("{")}} {
		req := checkRequest("1.0.0", `"dependencies": {}`, "v1.0.1")
		fsys := req.FS.(fstest.MapFS)
		delete(fsys, "packages/a/package.json")
		if file != nil {
			fsys["packages/a/package.json"] = file
		}
		got := Stages{}.Check(req)
		if len(got) != 1 || got[0].ID != language.ViolationWorkspaceUnreadable || got[0].Module != "packages/a" ||
			!strings.Contains(got[0].Detail, "packages/a/package.json") {
			t.Errorf("%s: violations = %+v", name, got)
		}
	}
	req := checkRequest("1.0.0", `"dependencies": {}`, "v1.0.1")
	delete(req.FS.(fstest.MapFS), "package.json")
	if got := (Stages{}).Check(req); len(got) != 1 || !strings.Contains(got[0].Detail, "no workspace root") {
		t.Errorf("violations = %+v", got)
	}
}
