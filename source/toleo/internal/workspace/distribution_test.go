package workspace

import (
	"testing"
	"testing/fstest"

	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/language"
	"github.com/pedromvgomes/toleo/internal/language/typescript"
)

func TestLoadTakesTheLoadersDefaultDistributionUnlessTheEntryNamesOne(t *testing.T) {
	language.RegisterLoader(typescript.Loader{})
	t.Cleanup(func() { language.UnregisterLoader(config.LanguageTypeScript) })
	fsys := fstest.MapFS{
		"package.json":        {Data: []byte(`{"name":"root","workspaces":["p/*"]}`)},
		"package-lock.json":   {Data: []byte(`{}`)},
		"p/pub/package.json":  {Data: []byte(`{"name":"pub"}`)},
		"p/priv/package.json": {Data: []byte(`{"name":"priv","private":true}`)},
		"p/both/package.json": {Data: []byte(`{"name":"both","private":true}`)},
	}
	cfg, err := config.Parse([]byte(`version: 1
modules:
  - path: p/pub
    language: typescript
  - path: p/priv
    language: typescript
  - path: p/both
    language: typescript
    distribution: assets
`))
	if err != nil {
		t.Fatal(err)
	}
	ws, err := Load(fsys, cfg)
	if err != nil {
		t.Fatal(err)
	}
	for dir, want := range map[string]string{"p/pub": config.DistributionRegistry, "p/priv": config.DistributionTag, "p/both": config.DistributionAssets} {
		if got := ws.Module(dir).Config.Distribution; got != want {
			t.Errorf("%s distribution = %q, want %q", dir, got, want)
		}
	}
}
