// Package major migrates a workspace module to a new major version.
//
// [Migrate] computes the edits that move a module to the path of its new major
// version, and [Apply] writes them through [output.Effects] so a dry run
// changes nothing. Edits are minimal: comments, blocks and formatting survive.
package major

import (
	"fmt"
	"io/fs"
	"path"
	"strings"

	"golang.org/x/mod/modfile"
	"golang.org/x/mod/module"

	"github.com/toleomoja/toleomoja/internal/output"
	"github.com/toleomoja/toleomoja/internal/workspace"
)

// Change is the rewrite of one file.
type Change struct {
	// File is the path, slash-separated and relative to the repository root.
	File string
	// Before is the file's content as read, After the rewritten content.
	Before, After []byte
}

// WritableFS is the file system [Apply] writes to.
type WritableFS interface {
	// WriteFile replaces the file name, slash-separated and relative to the
	// repository root.
	WriteFile(name string, data []byte) error
}

// Migrate returns the changes that move the workspace module in directory
// module to major version toMajor. Its go.mod declares the new module path,
// and the go.mod of each module that requires it directly requires the new
// path at the version it already holds; the release flow sets the version.
// The Go files of the module and of those dependents import its packages at
// the new path; packages of other workspace modules nested under its path keep
// theirs. toMajor must be at least 2 and differ from the module's current
// major. Changes list the module first, then its dependents by directory; for
// each module, go.mod comes first, then its Go files by path. Files are read
// from fsys, whose root is the repository root.
func Migrate(fsys fs.FS, ws *workspace.Workspace, module string, toMajor int) ([]Change, error) {
	m := ws.Module(module)
	if m == nil {
		return nil, fmt.Errorf("module %q is not in the workspace", module)
	}
	if toMajor < 2 {
		return nil, fmt.Errorf("module %s: major version %d is not a migration target; it must be at least 2", m.Path, toMajor)
	}
	if toMajor == m.Major() {
		return nil, fmt.Errorf("module %s is already at major version %d", m.Path, toMajor)
	}
	if err := checkMajorSuffix(m.Path); err != nil {
		return nil, err
	}
	newPath := pathAtMajor(m.Path, toMajor)

	r := newImportRewriter(ws, m, newPath)
	var changes []Change
	c, err := rewriteGoMod(fsys, m, func(f *modfile.File) {
		// AddModuleStmt replaces the path of the existing directive and
		// cannot fail on a parsed file.
		_ = f.AddModuleStmt(newPath)
	})
	if err != nil {
		return nil, err
	}
	changes = append(changes, c)
	imports, err := rewriteImports(fsys, m, r)
	if err != nil {
		return nil, err
	}
	changes = append(changes, imports...)

	for _, d := range ws.DirectDependents(m) {
		c, err := rewriteGoMod(fsys, d, func(f *modfile.File) {
			for _, r := range f.Require {
				if r.Mod.Path == m.Path {
					// The path is the token before the version, quoted or
					// not; editing it leaves the version, comments and
					// layout alone.
					r.Syntax.Token[len(r.Syntax.Token)-2] = newPath
				}
			}
		})
		if err != nil {
			return nil, err
		}
		changes = append(changes, c)
		imports, err := rewriteImports(fsys, d, r)
		if err != nil {
			return nil, err
		}
		changes = append(changes, imports...)
	}
	return changes, nil
}

// checkMajorSuffix reports an error when modPath has no valid major version
// suffix.
func checkMajorSuffix(modPath string) error {
	if _, _, ok := module.SplitPathVersion(modPath); !ok {
		return fmt.Errorf("module path %q has no valid major version suffix", modPath)
	}
	return nil
}

// pathAtMajor returns modPath with its major version suffix set to major: /vN,
// or .vN for a gopkg.in path. modPath must pass checkMajorSuffix.
func pathAtMajor(modPath string, major int) string {
	prefix, pathMajor, _ := module.SplitPathVersion(modPath)
	sep := "/"
	if strings.HasPrefix(pathMajor, ".") {
		sep = "."
	}
	return fmt.Sprintf("%s%sv%d", prefix, sep, major)
}

// rewriteGoMod reads the go.mod of m, applies edit to it and returns the
// resulting change.
func rewriteGoMod(fsys fs.FS, m *workspace.Module, edit func(*modfile.File)) (Change, error) {
	file := path.Join(m.Dir, "go.mod")
	before, err := fs.ReadFile(fsys, file)
	if err != nil {
		return Change{}, fmt.Errorf("module %s: %w", m.Path, err)
	}
	f, err := modfile.Parse(file, before, nil)
	if err != nil {
		return Change{}, fmt.Errorf("module %s: %w", m.Path, err)
	}
	edit(f)
	return Change{File: file, Before: before, After: modfile.Format(f.Syntax)}, nil
}

// Apply writes every change to fsys, each as a step of fx described as
// "rewrite <file>". It stops at the first error.
func Apply(fsys WritableFS, fx output.Effects, changes []Change) error {
	for _, c := range changes {
		if err := fx.Do("rewrite "+c.File, func() error {
			return fsys.WriteFile(c.File, c.After)
		}); err != nil {
			return err
		}
	}
	return nil
}
