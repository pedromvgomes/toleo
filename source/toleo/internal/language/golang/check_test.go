package golang

import (
	"strings"
	"testing"
	"testing/fstest"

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
