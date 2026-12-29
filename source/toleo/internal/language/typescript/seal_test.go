package typescript

import (
	"bytes"
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/pedromvgomes/toleo/internal/language"
)

func TestReleaseOfEachFixtureEqualsTheManagersOwnOutput(t *testing.T) {
	for _, m := range managers {
		t.Run(m.dir, func(t *testing.T) {
			got := release(t, m.dir, releaseUnits())
			want := fixture(t, m.dir+"/after")
			for name, f := range want {
				if g, ok := got[name]; !ok || !bytes.Equal(g.Data, f.Data) {
					t.Errorf("%s =\n%s\nwant\n%s", name, got[name].Data, f.Data)
				}
			}
		})
	}
}

func TestSealRunsOnceAtTheFirstLevelAndIgnoresLevelsOfOtherDistributions(t *testing.T) {
	fsys := fixture(t, "npm/before")
	units := releaseUnits()
	s, _ := Stages{}.Prepare(language.PrepareRequest{FS: fsys, Units: units})
	if _, err := s.Pin(fsys); err != nil {
		t.Fatal(err)
	}
	unserved := []language.Unit{units[0]}
	unserved[0].Distribution = "zip"
	if changes, err := s.Seal(unserved, noTree{}); err != nil || len(changes) != 0 {
		t.Fatalf("Seal of an unserved level = %v, %v", changes, err)
	}
	first, err := s.Seal(units[:1], noTree{})
	if err != nil || len(first) != 1 {
		t.Fatalf("first Seal = %v, %v, want the lockfile", first, err)
	}
	if again, err := s.Seal(units[1:], noTree{}); err != nil || len(again) != 0 {
		t.Errorf("second Seal = %v, %v, want nothing", again, err)
	}
}

func TestSealOfAWorkspaceBelowTheRepositoryRootUsesItsOwnPaths(t *testing.T) {
	fsys := fstest.MapFS{}
	for name, f := range fixture(t, "npm/before") {
		fsys["web/"+name] = f
	}
	units := releaseUnits()
	for i := range units {
		units[i].Dir = "web/" + units[i].Dir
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
	want := fixture(t, "npm/after")["package-lock.json"].Data
	if len(changes) != 1 || changes[0].File != "web/package-lock.json" || !bytes.Equal(changes[0].After, want) {
		t.Errorf("Seal = %+v, want the sealed lockfile of web", changes)
	}
}

func TestSealOfTheRootPackageEditsItsEntryAtTheEmptyKey(t *testing.T) {
	fsys := fstest.MapFS{
		"package.json":      {Data: []byte(`{"name":"root","version":"1.0.0","workspaces":["p/*"],"dependencies":{"x":"^1.0.0"}}`)},
		"p/x/package.json":  {Data: []byte(`{"name":"x","version":"1.0.0"}`)},
		"package-lock.json": {Data: []byte(`{"packages":{"":{"name":"root","version":"1.0.0","dependencies":{"x":"^1.0.0"}},"p/x":{"version":"1.0.0"}}}`)},
	}
	units := []language.Unit{
		{Dir: "p/x", Name: "x", Version: "v1.1.0", Distribution: "registry"},
		{Dir: ".", Name: "root", Version: "v1.1.0", Level: 1, Distribution: "registry"},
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
	want := `{"packages":{"":{"name":"root","version":"1.1.0","dependencies":{"x":"^1.1.0"}},"p/x":{"version":"1.1.0"}}}`
	if len(changes) != 1 || string(changes[0].After) != want {
		t.Errorf("Seal = %s, want %s", changes[0].After, want)
	}
}

func TestSealFailsWhereTheWorkspaceOrItsLockfileIsUnreadable(t *testing.T) {
	units := releaseUnits()[:1]
	tests := []struct {
		name string
		fsys fstest.MapFS
		want string
	}{
		{"no workspace root", fstest.MapFS{"packages/a/package.json": {Data: []byte(`{"name":"@acme/a"}`)}}, "no workspace root"},
		{"no lockfile", fstest.MapFS{
			"package.json":            {Data: []byte(`{"workspaces":["packages/*"]}`)},
			"packages/a/package.json": {Data: []byte(`{"name":"@acme/a"}`)},
		}, "no lockfile"},
		{"malformed lockfile", fstest.MapFS{
			"package.json":            {Data: []byte(`{"workspaces":["packages/*"]}`)},
			"packages/a/package.json": {Data: []byte(`{"name":"@acme/a"}`)},
			"package-lock.json":       {Data: []byte(`{`)},
		}, "package-lock.json: malformed JSON"},
		{"malformed pnpm lockfile", fstest.MapFS{
			"pnpm-workspace.yaml":     {Data: []byte("packages: [packages/*]\n")},
			"packages/a/package.json": {Data: []byte(`{"name":"@acme/a"}`)},
			"pnpm-lock.yaml":          {Data: []byte("a: [\n")},
		}, "pnpm-lock.yaml"},
		{"malformed berry lockfile", fstest.MapFS{
			"package.json":            {Data: []byte(`{"workspaces":["packages/*"]}`)},
			"packages/a/package.json": {Data: []byte(`{"name":"@acme/a"}`)},
			"yarn.lock":               {Data: []byte("\n__metadata:\n  a: [\n")},
		}, "yarn.lock"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			s, _ := Stages{}.Prepare(language.PrepareRequest{FS: tt.fsys, Units: units})
			_, err := s.Seal(units, noTree{})
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("Seal error = %v, want it to contain %q", err, tt.want)
			}
		})
	}
}

func TestSealFailsWhereTheLockfileCannotBeRead(t *testing.T) {
	fsys := fstest.MapFS{
		"package.json":            {Data: []byte(`{"workspaces":["packages/*"]}`)},
		"packages/a/package.json": {Data: []byte(`{"name":"@acme/a"}`)},
		"package-lock.json":       {Mode: fs.ModeDir},
	}
	units := releaseUnits()[:1]
	s, _ := Stages{}.Prepare(language.PrepareRequest{FS: fsys, Units: units})
	if _, err := s.Seal(units, noTree{}); err == nil {
		t.Error("Seal read a directory as a lockfile")
	}
}

func TestSealWritesTheLockfilesOfSeveralWorkspacesInOrderOfTheirRoots(t *testing.T) {
	fsys := fstest.MapFS{}
	var units []language.Unit
	for _, root := range []string{"b", "a"} {
		fsys[root+"/package.json"] = &fstest.MapFile{Data: []byte(`{"name":"` + root + `","workspaces":["p/*"]}`)}
		fsys[root+"/package-lock.json"] = &fstest.MapFile{Data: []byte(`{"packages":{"p/x":{"version":"1.0.0"}}}`)}
		fsys[root+"/p/x/package.json"] = &fstest.MapFile{Data: []byte(`{"name":"` + root + `x","version":"1.0.0"}`)}
		units = append(units, language.Unit{Dir: root + "/p/x", Name: root + "x", Version: "v1.1.0", Distribution: "registry"})
	}
	s, _ := Stages{}.Prepare(language.PrepareRequest{FS: fsys, Units: units})
	changes, err := s.Seal(units, noTree{})
	if err != nil || len(changes) != 2 || changes[0].File != "a/package-lock.json" || changes[1].File != "b/package-lock.json" {
		t.Errorf("Seal = %+v, %v, want the lockfiles of a then b", changes, err)
	}
}

func TestReleaseOfAPrereleaseAndItsPromotionEqualsTheManagersOwnOutput(t *testing.T) {
	for _, step := range []struct {
		dir, from, to string
		stable        bool
	}{
		{"npm-beta", "before", "after", false},
		{"npm-beta", "after", "promoted", true},
		{"berry-beta", "before", "after", false},
		{"berry-beta", "after", "promoted", true},
		{"pnpm-beta", "before", "after", false},
	} {
		t.Run(step.dir+"/"+step.to, func(t *testing.T) {
			got := releaseStep(t, step.dir+"/"+step.from, betaUnits(step.stable), betaModules())
			for name, f := range fixture(t, step.dir+"/"+step.to) {
				if g, ok := got[name]; !ok || !bytes.Equal(g.Data, f.Data) {
					t.Errorf("%s =\n%s\nwant\n%s", name, got[name].Data, f.Data)
				}
			}
		})
	}
}
