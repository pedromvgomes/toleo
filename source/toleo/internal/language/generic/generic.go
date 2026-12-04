// Package generic is the language of a folder without a manifest: its name is
// its directory, it requires nothing and it is versioned by its tags alone.
// No stage does anything for it.
package generic

import (
	"context"
	"io/fs"

	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/language"
)

// Loader reads generic modules. It also implements [language.Stages], every
// stage of which does nothing.
type Loader struct{}

// Name is [config.LanguageGeneric].
func (Loader) Name() string { return config.LanguageGeneric }

// Distributions is the generic row of [config.Distributions].
func (Loader) Distributions() config.DistributionSet {
	return config.Distributions[config.LanguageGeneric]
}

// Load names the module after its directory. It has no manifest, no
// requirements and no pinned major, so every major is admitted.
func (l Loader) Load(_ fs.FS, m config.Module) (language.Loaded, error) {
	return language.Loaded{Name: m.Path, Distribution: l.Distributions().Default}, nil
}

// Stages are the stages of generic modules, which change and judge nothing.
// Register them with [language.RegisterStages] under
// [config.LanguageGeneric].
type Stages struct{}

// Prepare starts a release that changes nothing.
func (Stages) Prepare(language.PrepareRequest) (language.Session, error) { return session{}, nil }

// Resolve sets no environment.
func (Stages) Resolve(language.ResolveRequest) ([]language.EnvVar, error) { return nil, nil }

// Verify verifies nothing.
func (Stages) Verify(context.Context, language.VerifyRequest) ([]language.Verified, error) {
	return nil, nil
}

// Check finds no violation.
func (Stages) Check(language.CheckRequest) []language.Violation { return nil }

// session pins and seals nothing.
type session struct{}

func (session) Pin(fs.FS) ([]language.Change, error)                           { return nil, nil }
func (session) Seal([]language.Unit, language.Tree) ([]language.Change, error) { return nil, nil }
