// Package gosum computes the go.sum hashes of a module version from a commit, before
// the version's tag exists.
//
// The hashes match what the go command records only when the module zip holds exactly
// the files the go command puts in it. For a git origin the go command archives the
// tagged commit with git, not a directory, so this package does the same: Archive reads
// the repository tree as git archives it at a commit, ModuleZip builds one module's zip
// from that tree, and Hashes reads the two go.sum hashes off the zip and the go.mod.
// golang.org/x/mod/zip's CreateFromDir and CreateFromVCS each build a different zip for
// some layouts, so neither is used.
package gosum

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/mod/module"
	"golang.org/x/mod/sumdb/dirhash"
	modzip "golang.org/x/mod/zip"

	"github.com/toleomoja/toleomoja/internal/git"
)

// archiveAttributes disables the attributes the go command disables in the repository it
// archives in: export-ignore would drop files from the zip and export-subst would rewrite
// them. Every other attribute in the tree's .gitattributes, eol among them, still applies.
const archiveAttributes = "* -export-subst -export-ignore\n"

// Archive returns the repository tree at rev as `git archive` yields it to the go command,
// running the git binary found on PATH. repoDir is any directory of the repository.
func Archive(repoDir, rev string) (fs.FS, error) {
	return ArchiveWithRunner(git.RunGit, repoDir, rev)
}

// ArchiveWithRunner is Archive running git through run.
//
// The archive is made in a throwaway bare repository that borrows the repository's
// objects through objects/info/alternates, so neither the repository's configuration nor
// its info/attributes plays any part. That repository's info/attributes holds
// archiveAttributes, and git runs with core.autocrlf=input and core.eol=lf, so the output
// does not depend on the host's line-ending settings. The tree is the commit's: untracked
// and ignored files are never in it.
//
// Given paths, the archive holds only the files at or under them, each a slash-separated
// path taken literally, and git fails when one names nothing in the tree. The attributes
// of the whole tree still apply to the files archived.
func ArchiveWithRunner(run git.Runner, repoDir, rev string, paths ...string) (fs.FS, error) {
	out, err := gitIn(run, repoDir, "rev-parse", "--verify", "--end-of-options", rev+"^{commit}")
	if err != nil {
		return nil, err
	}
	commit := strings.TrimSpace(string(out))
	out, err = gitIn(run, repoDir, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return nil, err
	}
	objects := filepath.Join(strings.TrimSpace(string(out)), "objects")

	bare, err := os.MkdirTemp("", "toleomoja-gosum-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(bare) }()
	if _, err := gitIn(run, bare, "init", "-q", "--bare"); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(bare, "objects", "info", "alternates"), []byte(objects+"\n"), 0o600); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Join(bare, "info"), 0o750); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(bare, "info", "attributes"), []byte(archiveAttributes), 0o600); err != nil {
		return nil, err
	}
	args := []string{"-c", "core.autocrlf=input", "-c", "core.eol=lf", "archive", "--format=zip", "--end-of-options", commit}
	for _, p := range paths {
		args = append(args, ":(literal)"+p)
	}
	archive, err := gitIn(run, bare, args...)
	if err != nil {
		return nil, err
	}
	zr, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		return nil, fmt.Errorf("read git archive of %s: %w", commit, err)
	}
	return zr, nil
}

// gitIn runs one git command in dir and names its arguments in any failure.
func gitIn(run git.Runner, dir string, args ...string) ([]byte, error) {
	out, err := run(dir, args...)
	if err != nil {
		return nil, fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	return out, nil
}

// ModuleZip writes the zip of modulePath at version to w, as the go command builds it for
// a git origin. fsys is the repository tree at the commit, as Archive returns it, and dir
// is the module's slash-separated directory in it, "." for the repository root.
//
// Every file under dir goes to zip.Create, which leaves out nested modules (any
// subdirectory holding its own go.mod), vendored packages, symlinks and other non-regular
// files. When dir is not the root and holds no LICENSE, the root's LICENSE is added as the
// module's, as the go command does; a root LICENSE that cannot be read as a file, or is
// larger than a module LICENSE may be, is left out.
func ModuleZip(fsys fs.FS, dir, modulePath, version string, w io.Writer) error {
	files, err := moduleFiles(fsys, dir)
	if err != nil {
		return err
	}
	return modzip.Create(w, module.Version{Path: modulePath, Version: version}, files)
}

// moduleFiles lists every non-directory under dir, named relative to it, plus the root
// LICENSE fallback.
func moduleFiles(fsys fs.FS, dir string) ([]modzip.File, error) {
	prefix := dir + "/"
	if dir == "." {
		prefix = ""
	}
	var files []modzip.File
	haveLICENSE := false
	err := fs.WalkDir(fsys, dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		name := strings.TrimPrefix(p, prefix)
		files = append(files, treeFile{fsys: fsys, path: p, name: name, info: info})
		haveLICENSE = haveLICENSE || name == "LICENSE"
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("list module files in %s: %w", dir, err)
	}
	if !haveLICENSE && dir != "." {
		if data, err := fs.ReadFile(fsys, "LICENSE"); err == nil && len(data) <= modzip.MaxLICENSE {
			files = append(files, licenseFile(data))
		}
	}
	return files, nil
}

// treeFile is a file of the archived tree. Its FileInfo is the tree's, so a symlink keeps
// its symlink mode and zip.Create leaves it out.
type treeFile struct {
	fsys       fs.FS
	path, name string
	info       fs.FileInfo
}

func (f treeFile) Path() string                 { return f.name }
func (f treeFile) Lstat() (fs.FileInfo, error)  { return f.info, nil }
func (f treeFile) Open() (io.ReadCloser, error) { return f.fsys.Open(f.path) }

// licenseFile is the root LICENSE added to a module that has none. The go command reads
// it as a blob, so it is a regular file holding data whatever its mode in the tree: a
// zip.FileHeader that names a file and sets no mode describes a regular file.
func licenseFile(data []byte) modzip.File {
	h := &zip.FileHeader{Name: "LICENSE", UncompressedSize64: uint64(len(data))}
	return dataFile{info: h.FileInfo(), data: data}
}

type dataFile struct {
	info fs.FileInfo
	data []byte
}

func (f dataFile) Path() string                 { return "LICENSE" }
func (f dataFile) Lstat() (fs.FileInfo, error)  { return f.info, nil }
func (f dataFile) Open() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(f.data)), nil }

// Hashes returns the two hashes go.sum records for a module version: zipHash, of the
// module zip at zipPath, and modHash, the "/go.mod" hash, which hashes a single file named
// go.mod holding goMod. goMod is the module's go.mod as git stores it at the commit.
func Hashes(zipPath string, goMod []byte) (zipHash, modHash string, err error) {
	zipHash, err = dirhash.HashZip(zipPath, dirhash.Hash1)
	if err != nil {
		return "", "", err
	}
	modHash, err = dirhash.Hash1([]string{"go.mod"}, func(string) (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(goMod)), nil
	})
	return zipHash, modHash, err
}
