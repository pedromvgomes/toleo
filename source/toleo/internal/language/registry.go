package language

import (
	"io/fs"
	"sync"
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

// UnregisterLoader removes the loader of a language, if there is one.
func UnregisterLoader(name string) {
	mu.Lock()
	defer mu.Unlock()
	delete(loaders, name)
}
