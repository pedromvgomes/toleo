package typescript

import (
	"cmp"
	"context"
	"slices"

	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/language"
)

// Stages are the stages of TypeScript packages. Register them with
// [language.RegisterStages] under [config.LanguageTypeScript]. A release
// pins the packages' manifests and seals the workspace's lockfile. Resolve
// sets no environment, since the workspace links the packages a build needs
// to each other, and Check judges nothing.
type Stages struct{}

// supported returns the units of units whose distribution TypeScript
// supports, in order, an empty distribution being the language's default.
func supported(units []language.Unit) []language.Unit {
	row := config.Distributions[config.LanguageTypeScript]
	return slices.DeleteFunc(slices.Clone(units), func(u language.Unit) bool {
		return !slices.Contains(row.Supported, cmp.Or(u.Distribution, row.Default))
	})
}

// Resolve sets no environment.
func (Stages) Resolve(language.ResolveRequest) ([]language.EnvVar, error) { return nil, nil }

// Verify verifies nothing.
func (Stages) Verify(context.Context, language.VerifyRequest) ([]language.Verified, error) {
	return nil, nil
}

// Check finds no violation.
func (Stages) Check(language.CheckRequest) []language.Violation { return nil }
