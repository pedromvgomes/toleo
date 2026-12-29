// Package workspace models the modules of a repository and the dependency
// edges between them.
//
// [Load] reads every module the configuration lists through the loader of its
// language and links the modules that require one another. [Workspace.Levels] orders them for
// release, [Workspace.Dependents] answers what a release reaches, and
// [Workspace.Validate] checks the configuration against the graph. [Scan]
// finds the go.mod files in a tree. Everything works over an [fs.FS]; nothing
// here touches git.
package workspace

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"

	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/language"
)

// Module is one workspace module: what its manifest declares and what the
// configuration says about it.
type Module struct {
	// Dir is the module's directory, slash-separated and relative to the
	// repository root; "." is the root.
	Dir string
	// Name identifies the module among the modules of its language: for Go the
	// module path from the module directive, a /vN suffix included.
	Name string
	// Root is the scope Requires resolve in, as [language.Loaded.Root].
	Root string
	// PinnedMajor is the major version Name pins, 0 when it pins none.
	PinnedMajor int
	// ManifestPath is the module's manifest in the repository, empty when its
	// language has none.
	ManifestPath string
	// GoVersion is the go directive's value, empty when go.mod has none and
	// for every language but Go.
	GoVersion string
	// Toolchain is what the module's stages need installed, nil when they
	// need nothing beyond toleo.
	Toolchain *language.Toolchain
	// Requires lists the require directives in file order.
	Requires []Require
	// Replaces lists the replace directives in file order, empty for every
	// language but Go.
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
	// Exact says Version is one version and not a range.
	Exact bool
}

// Replace is one replace directive. NewVersion is empty when the target is a
// local directory.
type Replace = language.Replace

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

// Load reads every module in cfg from fsys through the loader registered for
// its language and links the modules that require one another. An edge is a
// requirement whose name is another workspace module's name of the same
// language and [Module.Root], a /vN suffix included; requirements of modules
// outside the workspace produce none.
//
// A module whose language has no loader, a manifest its loader rejects and two
// modules declaring the same name are errors, all reported together.
func Load(fsys fs.FS, cfg config.Config) (*Workspace, error) {
	w := &Workspace{
		byDir:      map[string]*Module{},
		dependency: map[*Module][]*Module{},
		dependent:  map[*Module][]*Module{},
	}
	var errs []error
	byPath := map[string]*Module{}
	loaders := map[string]language.Loader{}
	for _, cm := range cfg.Modules {
		m, err := loadModule(fsys, cm, loaders)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if other, dup := byPath[m.Name]; dup {
			errs = append(errs, fmt.Errorf("modules %s and %s both declare the module path %s", other.Dir, m.Dir, m.Name))
			continue
		}
		byPath[m.Name] = m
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
			if !ok || dep == m || seen[dep] || languageOf(dep.Config) != languageOf(m.Config) || dep.Root != m.Root {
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

// loadModule reads one module through the loader of its language.
// A loader that can scope itself to the tree is scoped once per load and
// kept in loaders.
func loadModule(fsys fs.FS, cm config.Module, loaders map[string]language.Loader) (*Module, error) {
	lang := languageOf(cm)
	l, ok := loaders[lang]
	if !ok {
		if l, ok = language.LoaderFor(lang); !ok {
			return nil, fmt.Errorf("module %s: no loader for language %q", cm.Path, lang)
		}
		if sc, ok := l.(language.Scoper); ok {
			l = sc.Scope(fsys)
		}
		loaders[lang] = l
	}
	loaded, err := l.Load(fsys, cm)
	if err != nil {
		return nil, err
	}
	// A language whose default depends on the manifest supplies it when the
	// entry left the distribution at the language's default.
	if !cm.DistributionDeclared && cm.Distribution == config.Distributions[languageOf(cm)].Default && loaded.Distribution != "" {
		cm.Distribution = loaded.Distribution
	}
	m := &Module{
		Dir:          cm.Path,
		Name:         loaded.Name,
		Root:         loaded.Root,
		PinnedMajor:  loaded.Major,
		GoVersion:    loaded.GoVersion,
		Toolchain:    loaded.Toolchain,
		Replaces:     loaded.Replaces,
		Config:       cm,
		ManifestPath: loaded.ManifestPath,
	}
	for _, r := range loaded.Requires {
		m.Requires = append(m.Requires, Require{Path: r.Name, Version: r.Version, Indirect: r.Indirect, Exact: r.Exact})
	}
	return m, nil
}

// languageOf is the language of a configuration entry. [config.Parse] always
// sets one; an entry built without it is a Go module.
func languageOf(cm config.Module) string {
	return cmp.Or(cm.Language, config.LanguageGo)
}

// Language is the language of the module.
func (m *Module) Language() string {
	return languageOf(m.Config)
}

// Unit returns the module as the unit a language's stages work on, releasing
// as version. Its distribution is the module's effective one.
func (m *Module) Unit(version string) language.Unit {
	return language.Unit{
		Dir:          m.Dir,
		Name:         m.Name,
		Version:      version,
		Language:     m.Language(),
		Distribution: m.Config.Distribution,
	}
}

// Major is the major version the module's name pins, which its loader reports:
// for Go, N when the module path ends in a /vN suffix and 1 otherwise. It is 0
// when the name pins none and every major is admitted.
func (m *Module) Major() int {
	return m.PinnedMajor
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

// Requirements returns every workspace module m reaches through any chain of
// requires, ordered by directory: the mirror of [Workspace.Dependents]. m
// itself is not included, even when the graph has a cycle through it.
func (w *Workspace) Requirements(m *Module) []*Module {
	seen := map[*Module]bool{m: true}
	var out []*Module
	queue := []*Module{m}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, d := range w.dependency[cur] {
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
