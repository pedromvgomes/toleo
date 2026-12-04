package golang

import (
	"io/fs"
	"testing"
	"testing/fstest"

	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/language"
	"github.com/pedromvgomes/toleo/internal/language/gomod"
	"github.com/pedromvgomes/toleo/internal/language/languagetest"
)

func init() { language.RegisterLoader(gomod.Loader{}) }

// tree is a repository of three Go modules: b requires a, and c requires a and b.
func tree() fstest.MapFS {
	return fstest.MapFS{
		"a/go.mod": {Data: []byte("module example.com/a\n\ngo 1.26\n")},
		"b/go.mod": {Data: []byte("module example.com/b\n\ngo 1.26\n\nrequire example.com/a v0.1.0\n")},
		"c/go.mod": {Data: []byte("module example.com/c\n\ngo 1.26\n\nrequire (\n\texample.com/a v0.1.0\n\texample.com/b v0.1.0\n)\n")},
	}
}

func treeConfig() config.Config {
	return config.Config{Modules: []config.Module{
		{Path: "a", Language: config.LanguageGo, Distribution: config.DistributionRegistry, TagPrefix: "a/"},
		{Path: "b", Language: config.LanguageGo, Distribution: config.DistributionRegistry, TagPrefix: "b/"},
		{Path: "c", Language: config.LanguageGo, Distribution: config.DistributionRegistry, TagPrefix: "c/"},
	}}
}

// units releases a, b and c at v0.2.0, a at level 0, b at 1 and c at 2.
func units() []language.Unit {
	mk := func(dir string, level int) language.Unit {
		return language.Unit{Dir: dir, Name: "example.com/" + dir, Version: "v0.2.0", Level: level,
			Language: config.LanguageGo, Distribution: config.DistributionRegistry}
	}
	return []language.Unit{mk("a", 0), mk("b", 1), mk("c", 2)}
}

func TestStagesHoldTheContract(t *testing.T) {
	languagetest.RunStages(t, languagetest.StagesFixture{
		Stages:   Stages{},
		FS:       tree(),
		Config:   treeConfig(),
		Units:    units(),
		Unserved: language.Unit{Dir: "a", Name: "example.com/a", Version: "v0.2.0", Distribution: config.DistributionTag},
	})
}

func TestUnitsOfAnUnsetDistributionAreServedAsTheDefault(t *testing.T) {
	u := language.Unit{Dir: "a"}
	if got := supported([]language.Unit{u}); len(got) != 1 {
		t.Errorf("served = %v, want the unit", got)
	}
	if got := resolvable([]language.Unit{u}); len(got) != 1 {
		t.Errorf("resolvable = %v, want the unit", got)
	}
	u.Distribution = config.DistributionAssets
	if got := supported([]language.Unit{u}); len(got) != 1 {
		t.Errorf("served assets = %v, want the unit", got)
	}
	if got := resolvable([]language.Unit{u}); len(got) != 0 {
		t.Errorf("resolvable assets = %v, want none", got)
	}
}

// readFS is the content of name in fsys.
func readFS(t *testing.T, fsys fs.FS, name string) string {
	t.Helper()
	data, err := fs.ReadFile(fsys, name)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
