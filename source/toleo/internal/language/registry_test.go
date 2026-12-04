package language_test

import (
	"io/fs"
	"testing"

	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/language"
)

type fake struct{ id string }

func (fake) Name() string                          { return "fake" }
func (fake) Distributions() config.DistributionSet { return config.DistributionSet{} }
func (f fake) Load(fs.FS, config.Module) (language.Loaded, error) {
	return language.Loaded{Name: f.id}, nil
}

func TestRegisterReplacesAndUnregisterRemoves(t *testing.T) {
	t.Cleanup(func() { language.UnregisterLoader("fake") })
	if _, ok := language.LoaderFor("fake"); ok {
		t.Fatal("loader registered before the test")
	}
	language.RegisterLoader(fake{id: "one"})
	language.RegisterLoader(fake{id: "two"})
	l, ok := language.LoaderFor("fake")
	if !ok {
		t.Fatal("loader not registered")
	}
	if got, _ := l.Load(nil, config.Module{}); got.Name != "two" {
		t.Errorf("loader = %q, want the later registration", got.Name)
	}
	language.UnregisterLoader("fake")
	if _, ok := language.LoaderFor("fake"); ok {
		t.Error("loader still registered after UnregisterLoader")
	}
}
