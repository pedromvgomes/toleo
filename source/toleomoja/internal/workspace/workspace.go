// Package workspace models the Go modules of a repository and the dependency
// edges between them.
//
// [Load] reads the go.mod of every module the configuration lists and links
// the modules that require one another. [Workspace.Levels] orders them for
// release, [Workspace.Dependents] answers what a release reaches, and
// [Workspace.Validate] checks the configuration against the graph. [Scan]
// finds the go.mod files in a tree. Everything works over an [fs.FS]; nothing
// here touches git.
package workspace

import (
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/mod/modfile"
	"golang.org/x/mod/module"

	"github.com/toleomoja/toleomoja/internal/config"
)

// Module is one workspace module: what its go.mod declares and what the
// configuration says about it.
type Module struct {
	// Dir is the module's directory, slash-separated and relative to the
	// repository root; "." is the root.
	Dir string
	// Path is the module path from the module directive, including any /vN
	// suffix; [Module.Major] reads the major version from it.
	Path string
	// GoVersion is the go directive's value, empty when go.mod has none.
	GoVersion string
	// Requires lists the require directives in file order.
	Requires []Require
	// Replaces lists the replace directives in file order.
	Replaces []Replace
	// Config is the module's configuration entry, carrying its tag prefix and
	// release options.
	Config config.Module
}

// Require is one require directive.
type Require struct {
	Path     string
	Version  string
	Indirect bool
}

// Replace is one replace directive. NewVersion is empty when the target is a
// local directory.
type Replace struct {
	OldPath    string
	OldVersion string
	NewPath    string
	NewVersion string
}

// Edge says that Dependent requires Dependency, both being workspace modules.
type Edge struct {
	Dependent  *Module
	Dependency *Module
}

// Workspace is the set of modules a configuration lists and the edges between
// them.
type Workspace struct {
	// Modules are in configuration order.
	Modules []*Module
	// Edges are ordered by dependent directory, then by dependency directory.
	Edges []Edge

	byDir      map[string]*Module
	dependency map[*Module][]*Module
	dependent  map[*Module][]*Module
}

// Load reads the go.mod of every module in cfg from fsys and links the
// modules that require one another. An edge is a require directive whose path
// is another workspace module's path, a /vN suffix included; requires of
// modules outside the workspace produce none.
//
// A listed directory without a go.mod, a go.mod that does not parse or has no
// module directive, and two modules declaring the same module path are
// errors, all reported together.
func Load(fsys fs.FS, cfg config.Config) (*Workspace, error) {
	w := &Workspace{
		byDir:      map[string]*Module{},
		dependency: map[*Module][]*Module{},
		dependent:  map[*Module][]*Module{},
	}
	var errs []error
	byPath := map[string]*Module{}
	for _, cm := range cfg.Modules {
		m, err := readModule(fsys, cm)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if other, dup := byPath[m.Path]; dup {
			errs = append(errs, fmt.Errorf("modules %s and %s both declare the module path %s", other.Dir, m.Dir, m.Path))
			continue
		}
		byPath[m.Path] = m
		w.byDir[m.Dir] = m
		w.Modules = append(w.Modules, m)
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}

	for _, m := range w.Modules {
		seen := map[*Module]bool{}
		for _, r := range m.Requires {
			dep, ok := byPath[r.Path]
			if !ok || dep == m || seen[dep] {
				continue
			}
			seen[dep] = true
			w.dependency[m] = append(w.dependency[m], dep)
			w.dependent[dep] = append(w.dependent[dep], m)
		}
	}
	for _, m := range w.Modules {
		sortByDir(w.dependency[m])
		sortByDir(w.dependent[m])
	}
	for _, m := range sortedByDir(w.Modules) {
		for _, dep := range w.dependency[m] {
			w.Edges = append(w.Edges, Edge{Dependent: m, Dependency: dep})
		}
	}
	return w, nil
}

func readModule(fsys fs.FS, cm config.Module) (*Module, error) {
	file := path.Join(cm.Path, "go.mod")
	data, err := fs.ReadFile(fsys, file)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("module %s: %s not found", cm.Path, file)
		}
		return nil, fmt.Errorf("module %s: %w", cm.Path, err)
	}
	f, err := modfile.Parse(file, data, nil)
	if err != nil {
		return nil, fmt.Errorf("module %s: %w", cm.Path, err)
	}
	if f.Module == nil {
		return nil, fmt.Errorf("module %s: %s has no module directive", cm.Path, file)
	}
	m := &Module{Dir: cm.Path, Path: f.Module.Mod.Path, Config: cm}
	if f.Go != nil {
		m.GoVersion = f.Go.Version
	}
	for _, r := range f.Require {
		m.Requires = append(m.Requires, Require{Path: r.Mod.Path, Version: r.Mod.Version, Indirect: r.Indirect})
	}
	for _, r := range f.Replace {
		m.Replaces = append(m.Replaces, Replace{
			OldPath:    r.Old.Path,
			OldVersion: r.Old.Version,
			NewPath:    r.New.Path,
			NewVersion: r.New.Version,
		})
	}
	return m, nil
}

// Major is the major version the module path admits under semantic import
// versioning: N when the path ends in a /vN suffix with N >= 2 (or a gopkg.in
// .vN suffix), and 1 otherwise. A path without a suffix admits both v0 and v1
// versions, which Major reports as 1. A suffix Go rejects, such as /v1 or
// /v02, counts as no suffix.
func (m *Module) Major() int {
	_, pathMajor, ok := module.SplitPathVersion(m.Path)
	if !ok || pathMajor == "" {
		return 1
	}
	n, err := strconv.Atoi(strings.TrimPrefix(module.PathMajorPrefix(pathMajor), "v"))
	if err != nil || n < 2 {
		return 1
	}
	return n
}

// Module returns the module in directory dir, or nil when none is listed.
func (w *Workspace) Module(dir string) *Module {
	return w.byDir[dir]
}

// Dependencies returns the workspace modules m requires directly, ordered by
// directory.
func (w *Workspace) Dependencies(m *Module) []*Module {
	return append([]*Module(nil), w.dependency[m]...)
}

// DirectDependents returns the workspace modules that require m directly,
// ordered by directory.
func (w *Workspace) DirectDependents(m *Module) []*Module {
	return append([]*Module(nil), w.dependent[m]...)
}

// Dependents returns every workspace module that reaches m through any chain
// of requires, ordered by directory. m itself is not included, even when the
// graph has a cycle through it.
func (w *Workspace) Dependents(m *Module) []*Module {
	seen := map[*Module]bool{m: true}
	var out []*Module
	queue := []*Module{m}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, d := range w.dependent[cur] {
			if seen[d] {
				continue
			}
			seen[d] = true
			out = append(out, d)
			queue = append(queue, d)
		}
	}
	sortByDir(out)
	return out
}

func sortByDir(ms []*Module) {
	slices.SortFunc(ms, func(a, b *Module) int { return strings.Compare(a.Dir, b.Dir) })
}

func sortedByDir(ms []*Module) []*Module {
	out := append([]*Module(nil), ms...)
	sortByDir(out)
	return out
}
