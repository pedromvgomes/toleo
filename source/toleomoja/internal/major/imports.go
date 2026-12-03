package major

import (
	"bytes"
	"fmt"
	"go/parser"
	"go/token"
	"io/fs"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/toleomoja/toleomoja/internal/workspace"
)

// importRewriter maps the import paths of a migrating module to its new path.
type importRewriter struct {
	oldPath, newPath string
	// keep holds the paths of other workspace modules nested under oldPath.
	// Their packages are not the migrating module's, so imports of them stay.
	keep []string
}

func newImportRewriter(ws *workspace.Workspace, m *workspace.Module, newPath string) importRewriter {
	r := importRewriter{oldPath: m.Path, newPath: newPath}
	for _, other := range ws.Modules {
		if other != m && within(other.Path, m.Path) {
			r.keep = append(r.keep, other.Path)
		}
	}
	return r
}

// within reports whether p is prefix or a path under it. The match is on a
// path-element boundary: example.com/ab is not within example.com/a.
func within(p, prefix string) bool {
	return p == prefix || strings.HasPrefix(p, prefix+"/")
}

// rewrite returns the new import path for p, and the empty string when p is
// not a package of the migrating module.
func (r importRewriter) rewrite(p string) string {
	if !within(p, r.oldPath) {
		return ""
	}
	for _, k := range r.keep {
		if within(p, k) {
			return ""
		}
	}
	return r.newPath + p[len(r.oldPath):]
}

// rewriteImports returns a change for every Go file of module m whose imports
// r rewrites, ordered by file path. The walk covers the files the go command
// builds as part of m: it leaves out nested modules, vendor and testdata
// directories, and directories whose name starts with "." or "_".
func rewriteImports(fsys fs.FS, m *workspace.Module, r importRewriter) ([]Change, error) {
	var changes []Change
	err := fs.WalkDir(fsys, m.Dir, func(file string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if file != m.Dir && skipDir(fsys, file, d.Name()) {
				return fs.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(file, ".go") {
			return nil
		}
		c, err := rewriteFile(fsys, file, r)
		if err != nil || c.File == "" {
			return err
		}
		changes = append(changes, c)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("module %s: %w", m.Path, err)
	}
	slices.SortFunc(changes, func(a, b Change) int { return strings.Compare(a.File, b.File) })
	return changes, nil
}

// skipDir reports whether the directory dir, named name, holds no packages of
// the module being walked.
func skipDir(fsys fs.FS, dir, name string) bool {
	switch {
	case name == "vendor", name == "testdata",
		strings.HasPrefix(name, "."), strings.HasPrefix(name, "_"):
		return true
	}
	_, err := fs.Stat(fsys, path.Join(dir, "go.mod"))
	return err == nil
}

// rewriteFile rewrites the import paths of one Go file. Only the import path
// literals change; every other byte, comments and layout included, is kept.
// A literal keeps its quoting: a raw string stays raw. The zero Change means
// the file has no import to rewrite.
func rewriteFile(fsys fs.FS, file string, r importRewriter) (Change, error) {
	before, err := fs.ReadFile(fsys, file)
	if err != nil {
		return Change{}, err
	}
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, file, before, parser.ImportsOnly|parser.ParseComments)
	if err != nil {
		return Change{}, err
	}
	var after bytes.Buffer
	last := 0
	for _, spec := range f.Imports {
		// A parsed import path is always a valid string literal.
		p, _ := strconv.Unquote(spec.Path.Value)
		np := r.rewrite(p)
		if np == "" {
			continue
		}
		lit := strconv.Quote(np)
		if strings.HasPrefix(spec.Path.Value, "`") {
			lit = "`" + np + "`"
		}
		start := fset.Position(spec.Path.Pos()).Offset
		after.Write(before[last:start])
		after.WriteString(lit)
		last = start + len(spec.Path.Value)
	}
	if last == 0 {
		return Change{}, nil
	}
	after.Write(before[last:])
	return Change{File: file, Before: before, After: after.Bytes()}, nil
}
