package golang

import (
	"bytes"
	"errors"
	"io/fs"
	"maps"
	"path"
	"slices"
	"testing/fstest"

	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/gosum"
	"github.com/pedromvgomes/toleo/internal/language"
)

// Seal rewrites, in the go.sum of each unit of level, the hash of every line
// of a planned version whose level is sealed; the lines Pin leaves carry the
// hashes of the zips its file proxy served. Which lines a go.sum holds is
// go mod tidy's decision, so none is inserted or removed. It then snapshots the tree with those
// go.sum files and computes the hashes of the units' own planned versions from
// it, as the go command computes them from the release commit. A unit
// distributed as assets has no go.sum lines to compute.
func (s *session) Seal(level []language.Unit, tree language.Tree) ([]language.Change, error) {
	level = supported(level)
	if len(level) == 0 {
		return nil, nil
	}
	var changes []language.Change
	paths := make([]string, len(level))
	for i, u := range level {
		paths[i] = u.Dir
		c, err := s.rewriteSums(u)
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

// rewriteSums returns the change to u's go.sum that gives its lines the hashes
// of the sealed versions, nil when there is no go.sum or no hash differs.
func (s *session) rewriteSums(u language.Unit) (*language.Change, error) {
	name := path.Join(u.Dir, "go.sum")
	before, err := fs.ReadFile(s.fsys, name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	after := gosum.RewriteSums(before, slices.Collect(maps.Values(s.entries)))
	if bytes.Equal(before, after) {
		return nil, nil
	}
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
