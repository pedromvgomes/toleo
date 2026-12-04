// Package modrewrite pins the workspace requires of a release plan.
//
// [Rewrite] computes the go.mod edits that make every module in a plan require
// the planned version of each releasing module, and [Apply] writes them
// through [output.Effects] so a dry run changes nothing. Only the version of
// an existing require is edited; comments, blocks and formatting survive.
package modrewrite

import (
	"bytes"
	"fmt"
	"io/fs"
	"path"

	"golang.org/x/mod/modfile"

	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/output"
	"github.com/pedromvgomes/toleo/internal/workspace"
)

// Change is the rewrite of one go.mod.
type Change struct {
	// File is the go.mod path, slash-separated and relative to the repository
	// root.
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

// Rewrite returns one [Change] per Go workspace module that is in the plan and
// has a require of a planned module at a version other than the planned one.
// planned maps a module path to its release version. A module outside the
// plan keeps its requires, and a require is set to the planned version
// whatever its current version, a pseudo-version included. Changes follow
// workspace module order. go.mod files are read from fsys, whose root is the
// repository root. A require of a module path in unpinned is left as it is,
// though its module may still be in the plan and have its own requires set.
func Rewrite(fsys fs.FS, ws *workspace.Workspace, planned map[string]string, unpinned map[string]bool) ([]Change, error) {
	var changes []Change
	for _, m := range ws.Modules {
		if m.Language() != config.LanguageGo {
			continue
		}
		if _, ok := planned[m.Name]; !ok {
			continue
		}
		file := path.Join(m.Dir, "go.mod")
		before, err := fs.ReadFile(fsys, file)
		if err != nil {
			return nil, fmt.Errorf("module %s: %w", m.Name, err)
		}
		f, err := modfile.Parse(file, before, nil)
		if err != nil {
			return nil, fmt.Errorf("module %s: %w", m.Name, err)
		}
		for _, r := range f.Require {
			if version, ok := planned[r.Mod.Path]; ok && !unpinned[r.Mod.Path] {
				// The version is the last token of a require line, quoted
				// path or not; editing it leaves comments and layout alone.
				r.Syntax.Token[len(r.Syntax.Token)-1] = version
			}
		}
		after := modfile.Format(f.Syntax)
		if !bytes.Equal(before, after) {
			changes = append(changes, Change{File: file, Before: before, After: after})
		}
	}
	return changes, nil
}

// Apply writes every change to fsys, each as a step of fx described as
// "rewrite <file>". It stops at the first error.
func Apply(fsys WritableFS, changes []Change, fx output.Effects) error {
	for _, c := range changes {
		if err := fx.Do("rewrite "+c.File, func() error {
			return fsys.WriteFile(c.File, c.After)
		}); err != nil {
			return err
		}
	}
	return nil
}
