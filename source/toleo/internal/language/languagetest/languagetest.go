// Package languagetest is the test support for the language contract: the
// suite every [language.Loader] passes, a helper that registers loaders for
// one test, and a stub language without a manifest.
package languagetest

import (
	"io/fs"
	"reflect"
	"testing"

	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/language"
)

// Fixture is one module a loader is held to the contract on.
type Fixture struct {
	// Loader is the loader under test.
	Loader language.Loader
	// FS holds the module's files.
	FS fs.FS
	// Module is the configuration entry of the module to load.
	Module config.Module
	// Toolchain is the toolchain the module's load must report, nil when its
	// stages need none.
	Toolchain *language.Toolchain
	// Requires lists the names of the requirements the module declares, in
	// manifest order.
	Requires []string
}

// Run holds the fixture's loader to the contract: loading is deterministic,
// the load names every requirement the module declares and reports the fixture's toolchain, and the loader's
// distributions equal its language's row of [config.Distributions].
func Run(t testing.TB, f Fixture) {
	t.Helper()
	first, err := f.Loader.Load(f.FS, f.Module)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	second, err := f.Loader.Load(f.FS, f.Module)
	if err != nil {
		t.Fatalf("second Load: %v", err)
	}
	if !reflect.DeepEqual(first, second) {
		t.Errorf("Load is not deterministic:\n first: %+v\nsecond: %+v", first, second)
	}
	names := []string{}
	for _, r := range first.Requires {
		names = append(names, r.Name)
	}
	want := f.Requires
	if want == nil {
		want = []string{}
	}
	if !reflect.DeepEqual(names, want) {
		t.Errorf("Load names requirements %v, want %v", names, want)
	}
	if !reflect.DeepEqual(first.Toolchain, f.Toolchain) {
		t.Errorf("Load reports toolchain %+v, want %+v", first.Toolchain, f.Toolchain)
	}
	if tc := first.Toolchain; tc != nil && tc.Name == "" {
		t.Errorf("Load reports a toolchain without a name: %+v", tc)
	}
	if got, want := f.Loader.Distributions(), config.Distributions[f.Loader.Name()]; !reflect.DeepEqual(got, want) {
		t.Errorf("Distributions() = %+v, want the %s row of config.Distributions, %+v", got, f.Loader.Name(), want)
	}
}

// Use registers loaders for the length of one test and restores the registry
// when it ends. A loader that is also [language.Stages] registers its stages
// too. A language [config.Distributions] does not list yet is listed with the
// loader's distributions, so a configuration file can name it.
func Use(t testing.TB, loaders ...language.Loader) {
	t.Helper()
	for _, l := range loaders {
		name := l.Name()
		previous, had := language.LoaderFor(name)
		language.RegisterLoader(l)
		if s, ok := l.(language.Stages); ok {
			previousStages, hadStages := language.StagesFor(name)
			language.RegisterStages(name, s)
			t.Cleanup(func() {
				if hadStages {
					language.RegisterStages(name, previousStages)
				} else {
					language.UnregisterStages(name)
				}
			})
		}
		_, listed := config.Distributions[name]
		if !listed {
			config.Distributions[name] = l.Distributions()
		}
		t.Cleanup(func() {
			if had {
				language.RegisterLoader(previous)
			} else {
				language.UnregisterLoader(name)
			}
			if !listed {
				delete(config.Distributions, name)
			}
		})
	}
}
