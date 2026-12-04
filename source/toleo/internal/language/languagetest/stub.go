package languagetest

import (
	"io/fs"

	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/language"
)

// StubName is the language of [Stub].
const StubName = "stub"

// Stub is a language without a manifest whose names do not pin a major. A
// module's name is its directory, and it requires the names in Requires.
type Stub struct {
	Requires []string
}

// Name is [StubName].
func (Stub) Name() string { return StubName }

// Distributions is the tag distribution alone.
func (Stub) Distributions() config.DistributionSet {
	return config.DistributionSet{Default: config.DistributionTag, Supported: []string{config.DistributionTag}}
}

// Load names the module after its directory.
func (s Stub) Load(_ fs.FS, m config.Module) (language.Loaded, error) {
	loaded := language.Loaded{Name: m.Path, Distribution: config.DistributionTag}
	for _, name := range s.Requires {
		loaded.Requires = append(loaded.Requires, language.Require{Name: name, Version: "v1.0.0", Exact: true})
	}
	return loaded, nil
}
