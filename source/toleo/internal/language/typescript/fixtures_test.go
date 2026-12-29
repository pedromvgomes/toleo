package typescript

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/language"
)

// managers are the fixture directories of testdata, one per package manager
// and format, with the manager the loader identifies for each.
var managers = []struct{ dir, manager, lock string }{
	{"npm", managerNPM, npmLockName},
	{"pnpm", managerPNPM, pnpmLockName},
	{"yarn1", managerYarn1, yarnLockName},
	{"berry", managerYarnBerry, yarnLockName},
}

// fixture reads a directory of testdata into a tree.
func fixture(t testing.TB, dir string) fstest.MapFS {
	t.Helper()
	root := filepath.Join("testdata", filepath.FromSlash(dir))
	out := fstest.MapFS{}
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		out[filepath.ToSlash(rel)] = &fstest.MapFile{Data: data}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// releaseUnits are the three packages of the fixtures, releasing as the
// versions the "after" trees hold. @acme/c is private.
func releaseUnits() []language.Unit {
	return []language.Unit{
		{Dir: "packages/a", Name: "@acme/a", Version: "v1.3.0", Level: 0, Language: config.LanguageTypeScript, Distribution: config.DistributionRegistry},
		{Dir: "packages/b", Name: "@acme/b", Version: "v1.1.0", Level: 1, Language: config.LanguageTypeScript, Distribution: config.DistributionRegistry},
		{Dir: "packages/c", Name: "@acme/c", Version: "v0.6.0", Level: 1, Language: config.LanguageTypeScript, Distribution: config.DistributionTag},
	}
}

// betaUnits are the releasing packages of the -beta fixtures: a pre-release of
// @acme/a with its dependents, or, when stable, its promotion.
func betaUnits(stable bool) []language.Unit {
	units := releaseUnits()
	for i, v := range []string{"v1.3.0-beta.1", "v1.0.1-beta.1", "v0.5.1-beta.1"} {
		if stable {
			v, _, _ = strings.Cut(v, "-")
		}
		units[i].Version = v
	}
	return units
}

// betaModules are the modules of the -beta fixtures. Their root package and
// examples/app are none.
func betaModules() []config.Module {
	var out []config.Module
	for _, u := range releaseUnits() {
		out = append(out, config.Module{Path: u.Dir, Language: config.LanguageTypeScript})
	}
	return out
}

// noTree is a tree a stage that needs no snapshot never uses.
type noTree struct{}

func (noTree) Snapshot([]language.Change, []string) (language.Snapshot, error) {
	panic("typescript takes no snapshot")
}

// stage applies changes to the tree as a release stages them.
func stage(fsys fstest.MapFS, changes []language.Change) {
	for _, c := range changes {
		fsys[c.File] = &fstest.MapFile{Data: c.After}
	}
}

// release pins and seals the "before" tree of a fixture as a release does,
// level by level, and returns the tree it leaves.
func release(t testing.TB, dir string, units []language.Unit) fstest.MapFS {
	t.Helper()
	return releaseStep(t, dir+"/before", units, nil)
}

// releaseStep is release of the tree in dir, in a repository that configures
// modules.
func releaseStep(t testing.TB, dir string, units []language.Unit, modules []config.Module) fstest.MapFS {
	t.Helper()
	fsys := fixture(t, dir)
	s, err := Stages{}.Prepare(language.PrepareRequest{FS: fsys, Config: config.Config{Modules: modules}, Units: units, Tracked: allTracked})
	if err != nil {
		t.Fatal(err)
	}
	changes, err := s.Pin(fsys)
	if err != nil {
		t.Fatal(err)
	}
	stage(fsys, changes)
	for level := 0; level <= 1; level++ {
		var at []language.Unit
		for _, u := range units {
			if u.Level == level {
				at = append(at, u)
			}
		}
		changes, err := s.Seal(at, noTree{})
		if err != nil {
			t.Fatal(err)
		}
		stage(fsys, changes)
	}
	return fsys
}
