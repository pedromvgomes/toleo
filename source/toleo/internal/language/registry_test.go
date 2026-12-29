package language_test

import (
	"errors"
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

type admitter struct {
	fake
	err error
}

func (a admitter) Admits(_ fs.FS, dir string, r language.Require, version string) (bool, error) {
	return dir == "b" && r.Name == "a" && version == "v2.0.0", a.err
}

func TestAdmitsAsksOnlyALoaderThatAnswers(t *testing.T) {
	t.Cleanup(func() { language.UnregisterLoader("fake") })
	ask := func(version string) (bool, error) {
		return language.Admits("fake", nil, "b", language.Require{Name: "a"}, version)
	}
	for name, register := range map[string]func(){
		"no loader":   func() {},
		"no Admitter": func() { language.RegisterLoader(fake{}) },
	} {
		register()
		if ok, err := ask("v3.0.0"); !ok || err != nil {
			t.Errorf("%s: Admits = %v, %v, want every version admitted", name, ok, err)
		}
	}
	broken := errors.New("broken")
	language.RegisterLoader(admitter{err: broken})
	if ok, err := ask("v2.0.0"); !ok || !errors.Is(err, broken) {
		t.Errorf("Admits = %v, %v, want the loader's answer and error", ok, err)
	}
	if ok, _ := ask("v3.0.0"); ok {
		t.Error("Admits = true, want the loader's refusal")
	}
}

type prereleaseRequirer struct {
	fake
	err error
}

func (p prereleaseRequirer) RequiresPrerelease(_ fs.FS, dir string, r language.Require, version string) (bool, error) {
	return dir == "b" && r.Name == "a" && version == "v2.0.0-beta.1", p.err
}

func TestRequiresPrereleaseAsksOnlyALoaderThatAnswers(t *testing.T) {
	t.Cleanup(func() { language.UnregisterLoader("fake") })
	ask := func(version string) (bool, error) {
		return language.RequiresPrerelease("fake", nil, "b", language.Require{Name: "a"}, version)
	}
	for name, register := range map[string]func(){
		"no loader":             func() {},
		"no PrereleaseRequirer": func() { language.RegisterLoader(fake{}) },
	} {
		register()
		if ok, err := ask("v3.0.0-beta.1"); !ok || err != nil {
			t.Errorf("%s: RequiresPrerelease = %v, %v, want every requirement to need it", name, ok, err)
		}
	}
	broken := errors.New("broken")
	language.RegisterLoader(prereleaseRequirer{err: broken})
	if ok, err := ask("v2.0.0-beta.1"); !ok || !errors.Is(err, broken) {
		t.Errorf("RequiresPrerelease = %v, %v, want the loader's answer and error", ok, err)
	}
	if ok, _ := ask("v3.0.0-beta.1"); ok {
		t.Error("RequiresPrerelease = true, want the loader's answer")
	}
}

type excluder struct {
	fake
}

func (excluder) ExcludedRequires(_ fs.FS, _ []config.Module, released map[string]string, _ func(string) bool) ([]language.ExcludedRequire, error) {
	return []language.ExcludedRequire{{Requires: released["a"]}}, nil
}

func TestExcludedRequiresAsksOnlyALoaderThatAnswers(t *testing.T) {
	t.Cleanup(func() { language.UnregisterLoader("fake") })
	ask := func() ([]language.ExcludedRequire, error) {
		return language.ExcludedRequires("fake", nil, nil, map[string]string{"a": "v2.0.0"}, nil)
	}
	language.RegisterLoader(fake{})
	if got, err := ask(); err != nil || len(got) != 0 {
		t.Errorf("ExcludedRequires = %v, %v, want none", got, err)
	}
	language.RegisterLoader(excluder{})
	if got, err := ask(); err != nil || len(got) != 1 || got[0].Requires != "v2.0.0" {
		t.Errorf("ExcludedRequires = %v, %v, want the loader's answer", got, err)
	}
}
