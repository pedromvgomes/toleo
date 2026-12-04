package languagetest

import (
	"context"
	"io/fs"

	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/language"
)

// StubName is the language of [Stub].
const StubName = "stub"

// Stub is a language without a manifest whose names do not pin a major. A
// module's name is its directory, and it requires the names in Requires. Its
// stages change and judge nothing.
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

// Prepare starts a release that changes nothing.
func (Stub) Prepare(language.PrepareRequest) (language.Session, error) { return stubSession{}, nil }

// Resolve sets no environment.
func (Stub) Resolve(language.ResolveRequest) ([]language.EnvVar, error) { return nil, nil }

// Verify verifies nothing.
func (Stub) Verify(context.Context, language.VerifyRequest) ([]language.Verified, error) {
	return nil, nil
}

// Check finds no violation.
func (Stub) Check(language.CheckRequest) []language.Violation { return nil }

// stubSession pins and seals nothing.
type stubSession struct{}

func (stubSession) Pin(fs.FS) ([]language.Change, error)                           { return nil, nil }
func (stubSession) Seal([]language.Unit, language.Tree) ([]language.Change, error) { return nil, nil }
