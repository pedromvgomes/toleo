package language

import "sync"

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

// UnregisterLoader removes the loader of a language, if there is one.
func UnregisterLoader(name string) {
	mu.Lock()
	defer mu.Unlock()
	delete(loaders, name)
}
