package golang

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"testing/fstest"

	"golang.org/x/mod/module"

	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/gosum"
	"github.com/pedromvgomes/toleo/internal/language"
	"github.com/pedromvgomes/toleo/internal/workspace"
)

// Seal writes the go.sum of each unit of level with the lines of every
// planned version it reaches through releasing modules, whose hashes were
// computed when their levels were sealed. It then snapshots the tree with those
// go.sum files and computes the hashes of the units' own planned versions from
// it, as the go command computes them from the release commit. A unit
// distributed as assets has no go.sum lines to compute.
func (s *session) Seal(level []language.Unit, tree language.Tree) ([]language.Change, error) {
	level = supported(level)
	if len(level) == 0 {
		return nil, nil
	}
	if s.ws == nil {
		ws, err := workspace.Load(s.fsys, s.cfg)
		if err != nil {
			return nil, err
		}
		s.ws = ws
		s.required = requiredVersions(ws)
	}
	var changes []language.Change
	paths := make([]string, len(level))
	for i, u := range level {
		paths[i] = u.Dir
		c, err := s.updateSums(u)
		if err != nil {
			return nil, err
		}
		if c != nil {
			changes = append(changes, *c)
		}
	}
	snap, err := tree.Snapshot(changes, paths)
	if err != nil {
		return nil, err
	}
	for _, u := range level {
		if distribution(u) == config.DistributionAssets {
			continue
		}
		if s.entries[u.Dir], err = entry(snap, u); err != nil {
			return nil, err
		}
	}
	return changes, nil
}

// requiredVersions returns every version of a module that a go.mod of ws
// requires. A go.sum line of a workspace module at any of them is kept, since
// the module graph of a release can reach it through another workspace
// module.
func requiredVersions(ws *workspace.Workspace) []module.Version {
	var out []module.Version
	for _, m := range ws.Modules {
		for _, r := range m.Requires {
			out = append(out, module.Version{Path: r.Path, Version: r.Version})
		}
	}
	return out
}

// updateSums returns the go.sum of u with the lines of every planned version u
// reaches through releasing modules, nil when it reaches none. A releasing
// module's requires of releasing modules are pinned to their planned
// versions, so each of those versions is in its module graph. Lines of the
// replaced versions of those modules are dropped unless a go.mod of the
// workspace still requires them.
func (s *session) updateSums(u language.Unit) (*language.Change, error) {
	m := s.ws.Module(u.Dir)
	if m == nil {
		return nil, fmt.Errorf("release %s: not a workspace module", u.Dir)
	}
	var reached []gosum.Entry
	var paths []string
	seen := map[string]bool{}
	var walk func(*workspace.Module)
	walk = func(m *workspace.Module) {
		for _, dep := range s.ws.Dependencies(m) {
			e, ok := s.entries[dep.Dir]
			if !ok || seen[dep.Dir] {
				continue
			}
			seen[dep.Dir] = true
			reached = append(reached, e)
			paths = append(paths, e.Module)
			walk(dep)
		}
	}
	walk(m)
	if len(reached) == 0 {
		return nil, nil
	}
	name := path.Join(u.Dir, "go.sum")
	before, err := fs.ReadFile(s.fsys, name)
	if errors.Is(err, fs.ErrNotExist) {
		before, err = nil, nil
	}
	if err != nil {
		return nil, err
	}
	after := gosum.PruneSums(gosum.UpdateSums(before, reached), paths, s.required)
	return &language.Change{File: name, Before: before, After: after}, nil
}

// entry returns the go.sum hashes of u's planned version as the go command
// computes them from the commit snap holds.
func entry(snap language.Snapshot, u language.Unit) (gosum.Entry, error) {
	// The archive is eol-converted, so go.mod is read as the commit stores it.
	goMod, err := snap.ReadFile(path.Join(u.Dir, "go.mod"))
	if err != nil {
		return gosum.Entry{}, err
	}
	license, _ := snap.ReadFile("LICENSE")
	return moduleHashes(snap.Archive(), goMod, license, u, snap.WriteScratch)
}

// moduleHashes returns the go.sum hashes of u's version as the go command
// computes them from its commit. tree is the repository tree as git archives
// the commit, goMod is u's go.mod and license the repository's root LICENSE
// (nil for none), both as the commit stores them: the go command reads a
// module's fallback LICENSE as the raw blob, so the archive's eol-converted
// copy is not used. The module zip is written with writeScratch, which returns
// the path of the file it wrote.
func moduleHashes(tree fs.FS, goMod, license []byte, u language.Unit, writeScratch func(name string, data []byte) (string, error)) (gosum.Entry, error) {
	var zip bytes.Buffer
	if license != nil {
		tree = rootLicense{FS: tree, file: fstest.MapFS{"LICENSE": {Data: license}}}
	}
	if err := gosum.ModuleZip(tree, u.Dir, u.Name, u.Version, &zip); err != nil {
		return gosum.Entry{}, err
	}
	zipPath, err := writeScratch("module.zip", zip.Bytes())
	if err != nil {
		return gosum.Entry{}, err
	}
	zipHash, modHash, err := gosum.Hashes(zipPath, goMod)
	if err != nil {
		return gosum.Entry{}, err
	}
	return gosum.Entry{Module: u.Name, Version: u.Version, ZipHash: zipHash, ModHash: modHash}, nil
}

// rootLicense is a tree whose root LICENSE is file's, not the tree's own.
type rootLicense struct {
	fs.FS
	file fs.FS
}

func (r rootLicense) Open(name string) (fs.File, error) {
	if name == "LICENSE" {
		return r.file.Open(name)
	}
	return r.FS.Open(name)
}
