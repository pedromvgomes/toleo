package language

import (
	"io/fs"
	"sync"

	"github.com/pedromvgomes/toleo/internal/config"
)

var (
	mu      sync.RWMutex
	loaders = map[string]Loader{}
)

// RegisterLoader makes l the loader of the language it names, replacing any
// loader registered for that language before.
func RegisterLoader(l Loader) {
	mu.Lock()
	defer mu.Unlock()
	loaders[l.Name()] = l
}

// LoaderFor returns the loader registered for a language.
func LoaderFor(name string) (Loader, bool) {
	mu.RLock()
	defer mu.RUnlock()
	l, ok := loaders[name]
	return l, ok
}

// Admits asks the loader of a language whether r, a requirement of the module
// in dir, holds version. A language whose loader is no [Admitter], or that has
// no loader, admits every version.
func Admits(name string, fsys fs.FS, dir string, r Require, version string) (bool, error) {
	l, _ := LoaderFor(name)
	a, ok := l.(Admitter)
	if !ok {
		return true, nil
	}
	return a.Admits(fsys, dir, r, version)
}

// RequiresPrerelease asks the loader of a language whether r, a requirement of
// the module in dir, needs a pre-release once it is pinned to version, a
// pre-release. A language whose loader is no [PrereleaseRequirer], or that has
// no loader, pins the exact version, so there every requirement does.
func RequiresPrerelease(name string, fsys fs.FS, dir string, r Require, version string) (bool, error) {
	l, _ := LoaderFor(name)
	p, ok := l.(PrereleaseRequirer)
	if !ok {
		return true, nil
	}
	return p.RequiresPrerelease(fsys, dir, r, version)
}

// ExcludedRequires asks the loader of a language which requirements of
// packages that are no modules of it exclude a released version, as
// [Excluder.ExcludedRequires] lists them. A language whose loader is no
// [Excluder], or that has no loader, has none.
func ExcludedRequires(name string, fsys fs.FS, modules []config.Module, released map[string]string, tracked func(path string) bool) ([]ExcludedRequire, error) {
	l, _ := LoaderFor(name)
	e, ok := l.(Excluder)
	if !ok {
		return nil, nil
	}
	return e.ExcludedRequires(fsys, modules, released, tracked)
}

// UnregisterLoader removes the loader of a language, if there is one.
func UnregisterLoader(name string) {
	mu.Lock()
	defer mu.Unlock()
	delete(loaders, name)
}
