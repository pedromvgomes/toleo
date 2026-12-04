// Package golang is the stages of Go modules: it pins their go.mod requires,
// seals their go.sum lines, serves their planned versions to a build, proves
// their released versions through the go command and checks their go.mod
// files against the release guardrails.
package golang

import (
	"cmp"
	"slices"

	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/language"
)

// Stages are the stages of Go modules. Register them with
// [language.RegisterStages] under [config.LanguageGo].
type Stages struct{}

// distribution is the distribution of u, the language's default when it has
// none.
func distribution(u language.Unit) string {
	return cmp.Or(u.Distribution, config.Distributions[config.LanguageGo].Default)
}

// supported returns the units of units whose distribution Go supports, in order.
func supported(units []language.Unit) []language.Unit {
	distributions := config.Distributions[config.LanguageGo].Supported
	return slices.DeleteFunc(slices.Clone(units), func(u language.Unit) bool {
		return !slices.Contains(distributions, distribution(u))
	})
}

// resolvable returns the units of units that are resolved from a registry.
func resolvable(units []language.Unit) []language.Unit {
	return slices.DeleteFunc(slices.Clone(units), func(u language.Unit) bool {
		return distribution(u) != config.DistributionRegistry
	})
}
