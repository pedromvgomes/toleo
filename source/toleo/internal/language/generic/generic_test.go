package generic

import (
	"context"
	"testing"
	"testing/fstest"

	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/language"
	"github.com/pedromvgomes/toleo/internal/language/languagetest"
)

func TestLoaderHoldsTheContract(t *testing.T) {
	languagetest.Run(t, languagetest.Fixture{
		Loader: Loader{},
		FS:     fstest.MapFS{"docs/readme.md": {Data: []byte("hi")}},
		Module: config.Module{Path: "docs", Language: config.LanguageGeneric},
	})
}

func TestStagesHoldTheContract(t *testing.T) {
	languagetest.RunStages(t, languagetest.StagesFixture{
		Stages:   Stages{},
		FS:       fstest.MapFS{"docs/readme.md": {Data: []byte("hi")}},
		Config:   config.Config{Modules: []config.Module{{Path: "docs", Language: config.LanguageGeneric}}},
		Units:    []language.Unit{{Dir: "docs", Name: "docs", Version: "v0.1.0", Language: config.LanguageGeneric, Distribution: config.DistributionTag}},
		Unserved: language.Unit{Dir: "docs", Name: "docs", Version: "v0.1.0", Distribution: config.DistributionRegistry},
	})
}

func TestLoadNamesTheModuleAfterItsDirectory(t *testing.T) {
	got, err := Loader{}.Load(fstest.MapFS{}, config.Module{Path: "tools/docs", Language: config.LanguageGeneric})
	if err != nil {
		t.Fatal(err)
	}
	want := language.Loaded{Name: "tools/docs", Distribution: config.DistributionTag}
	if got.Name != want.Name || got.Distribution != want.Distribution || got.Major != 0 ||
		got.ManifestPath != "" || len(got.Requires) != 0 {
		t.Errorf("Load = %+v, want %+v with no manifest, requirements or major", got, want)
	}
}

func TestSupportedDistributionsAreTagAndAssets(t *testing.T) {
	d := Loader{}.Distributions()
	if d.Default != config.DistributionTag || len(d.Supported) != 2 ||
		d.Supported[0] != config.DistributionTag || d.Supported[1] != config.DistributionAssets {
		t.Errorf("Distributions = %+v, want tag (default) and assets", d)
	}
}

func TestVerifyAndResolveDoNothing(t *testing.T) {
	if v, err := (Stages{}).Verify(context.Background(), language.VerifyRequest{}); v != nil || err != nil {
		t.Errorf("Verify = %v, %v", v, err)
	}
	if e, err := (Stages{}).Resolve(language.ResolveRequest{}); e != nil || err != nil {
		t.Errorf("Resolve = %v, %v", e, err)
	}
	if v := (Stages{}).Check(language.CheckRequest{}); v != nil {
		t.Errorf("Check = %v", v)
	}
}
