package golang

import (
	"strings"
	"testing"
	"testing/fstest"

	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/language"
)

func TestCheckJudgesTheUnitsAgainstTheTags(t *testing.T) {
	fsys := tree()
	fsys["b/go.mod"] = &fstest.MapFile{Data: []byte("module example.com/b\n\ngo 1.26\n\nrequire example.com/a v0.9.0\n\nreplace example.com/a => ../a\n")}
	us := units()
	us[1].Version = ""
	got := Stages{}.Check(language.CheckRequest{
		FS: fsys, Config: treeConfig(), Units: us[1:2], Tags: map[string][]string{"a": {"v0.1.0"}},
	})
	var ids []string
	for _, v := range got {
		ids = append(ids, v.ID)
	}
	if want := "local-path replace-directive unreleased-dependency"; strings.Join(ids, " ") != want {
		t.Errorf("ids = %v, want %s", ids, want)
	}
	if got[0].Module != "b" {
		t.Errorf("module = %q, want b", got[0].Module)
	}
}

func TestCheckJudgesAPlannedReleaseAgainstItsDependencies(t *testing.T) {
	got := Stages{}.Check(language.CheckRequest{
		FS: tree(), Config: treeConfig(), Units: units(), Tags: map[string][]string{"a": {"v0.1.0"}, "b": {"v0.1.0"}},
	})
	for _, v := range got {
		if v.ID != "stale-dependency" {
			t.Errorf("violation = %+v, want only stale dependencies", v)
		}
	}
	if len(got) != 3 {
		t.Errorf("violations = %v, want b's require of a and c's requires of a and b", got)
	}
}

func TestCheckJudgesNothingWithoutUnits(t *testing.T) {
	if got := (Stages{}).Check(language.CheckRequest{FS: tree(), Config: treeConfig()}); got != nil {
		t.Errorf("violations = %v", got)
	}
}

func TestCheckReportsATreeItCannotLoad(t *testing.T) {
	got := Stages{}.Check(language.CheckRequest{FS: fstest.MapFS{}, Config: treeConfig(), Units: units()})
	if len(got) != 1 || got[0].ID != IDWorkspace || got[0].Module != "a" || !strings.Contains(got[0].Detail, "go.mod not found") {
		t.Errorf("violations = %+v", got)
	}
}

func TestCheckJudgesEveryUnitWithoutAVersionAlone(t *testing.T) {
	us := units()
	for i := range us {
		us[i].Version = ""
	}
	// b and c require a version nothing is tagged at. Judged together as releasing they would
	// be stale; each alone, they are unreleased.
	got := Stages{}.Check(language.CheckRequest{FS: tree(), Config: treeConfig(), Units: us})
	for _, v := range got {
		if v.ID != "unreleased-dependency" {
			t.Errorf("violation = %+v, want only unreleased dependencies", v)
		}
	}
	if len(got) != 3 {
		t.Errorf("violations = %v, want b's require of a and c's requires of a and b", got)
	}
}

func vanityTree(goVersion string) fstest.MapFS {
	return fstest.MapFS{
		"go/go.mod":     {Data: []byte("module hatua.dev/go\n\ngo 1.26\n")},
		"runner/go.mod": {Data: []byte("module hatua.dev/runner\n\ngo 1.26\n\nrequire hatua.dev/go " + goVersion + "\n")},
	}
}

func vanityConfig() config.Config {
	return config.Config{Modules: []config.Module{
		{Path: "go", Language: config.LanguageGo, Distribution: config.DistributionRegistry, TagPrefix: "go/"},
		{Path: "runner", Language: config.LanguageGo, Distribution: config.DistributionRegistry, TagPrefix: "runner/"},
	}}
}

func vanityUnits() []language.Unit {
	mk := func(dir, name, version string, level int) language.Unit {
		return language.Unit{Dir: dir, Name: name, Version: version, Level: level,
			Language: config.LanguageGo, Distribution: config.DistributionRegistry}
	}
	return []language.Unit{mk("go", "hatua.dev/go", "v1.1.0", 0), mk("runner", "hatua.dev/runner", "v1.0.0", 1)}
}

func TestCheckJudgesVanityPathsByDirectoryAndTagPrefix(t *testing.T) {
	tests := []struct {
		name    string
		require string
		want    []string
	}{
		{name: "a require of the planned version passes", require: "v1.1.0"},
		{name: "a require of a version neither planned nor tagged is unreleased", require: "v1.5.0", want: []string{"unreleased-dependency"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Stages{}.Check(language.CheckRequest{
				FS: vanityTree(tt.require), Config: vanityConfig(), Units: vanityUnits(),
				Tags: map[string][]string{"go": {"v1.0.0"}},
			})
			var ids []string
			for _, v := range got {
				ids = append(ids, v.ID)
			}
			if strings.Join(ids, " ") != strings.Join(tt.want, " ") {
				t.Errorf("ids = %v, want %v (%+v)", ids, tt.want, got)
			}
		})
	}
}
