// Package language is the contract between toleo and the language a module is
// written in.
//
// A [Loader] reads one module's manifest and answers what toleo needs to know
// about it: its name, the requirements it declares, the major its name pins and
// the distributions its language supports. [RegisterLoader] adds a loader to
// the registry that [LoaderFor] reads. The package imports only the
// configuration, so a loader never depends on the workspace that uses it.
package language

import (
	"io/fs"

	"github.com/pedromvgomes/toleo/internal/config"
)

// Loader reads the modules of one language.
type Loader interface {
	// Name is the language the loader reads, a key of [config.Distributions].
	Name() string
	// Distributions is what the language supports. It equals the language's
	// row of [config.Distributions].
	Distributions() config.DistributionSet
	// Load reads the manifest of module m from fsys. Paths in fsys are
	// slash-separated and relative to the repository root, so the module's own
	// files sit under m.Path.
	Load(fsys fs.FS, m config.Module) (Loaded, error)
}

// Scoper is implemented by a loader that can share what it reads across the
// modules of one load of one tree, such as the members of a workspace.
type Scoper interface {
	// Scope returns a loader that reads fsys and is dropped once every
	// module of that tree is loaded.
	Scope(fsys fs.FS) Loader
}

// Admitter is implemented by a loader of a language whose requirements can
// exclude a sibling's new version. [Admits] asks it.
type Admitter interface {
	// Admits reports whether r, a requirement of the module in dir, holds
	// version, with or without a leading v, of the module r names. It reads
	// fsys because the answer can depend on the workspace dir sits in.
	Admits(fsys fs.FS, dir string, r Require, version string) (bool, error)
}

// Loaded is what a [Loader] learned about one module.
type Loaded struct {
	// Name identifies the module among its siblings. For Go it is the module
	// path, a /vN suffix included.
	Name string
	// Version is the version the manifest declares, informational and empty
	// for a language whose manifest has none.
	Version string
	// ManifestPath is the manifest's path in the repository, empty when the
	// language has none.
	ManifestPath string
	// Requires lists the requirements the manifest declares in file order,
	// sibling modules or not.
	Requires []Require
	// Major is the major version Name pins, or 0 when the name pins none and
	// every major is admitted.
	Major int
	// Distribution is the language's default distribution.
	Distribution string

	// GoVersion is the go directive's value, empty when there is none and for
	// every language but Go.
	GoVersion string
	// Replaces lists the replace directives, empty for every language but Go.
	Replaces []Replace

	// Toolchain is what the module's stages need installed to run, nil when
	// they need nothing beyond toleo.
	Toolchain *Toolchain
}

// Toolchain is a tool a language's stages run, by the name a CI platform maps
// to its own setup.
type Toolchain struct {
	// Name identifies the tool, such as "go".
	Name string
	// Version is the version of the tool the module asks for.
	Version string
}

// Require is one requirement of a module on another.
type Require struct {
	// Name is the required module's name.
	Name string
	// Version is the required version. A loader normalises an Exact
	// requirement's version to tag form, such as "v1.3.0".
	Version string
	// Exact says Version is one version and not a range.
	Exact bool
	// Indirect marks a requirement the module needs only through another.
	Indirect bool
}

// Replace is one replace directive. NewVersion is empty when the target is a
// local directory.
type Replace struct {
	OldPath    string
	OldVersion string
	NewPath    string
	NewVersion string
}
