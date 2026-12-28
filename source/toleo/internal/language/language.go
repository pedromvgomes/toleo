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

// PrereleaseRequirer is implemented by a loader of a language whose
// requirements can keep a stable alternative when a sibling releases as a
// pre-release. [RequiresPrerelease] asks it.
type PrereleaseRequirer interface {
	// RequiresPrerelease reports whether r, a requirement of the module in
	// dir, needs a pre-release of the module r names once [Session.Pin] moved it
	// for that module's release at version, with or without a leading v. It
	// answers as the language's Check stage judges the moved requirement.
	RequiresPrerelease(fsys fs.FS, dir string, r Require, version string) (bool, error)
}

// Excluder is implemented by a loader of a language whose workspaces hold
// packages that are no modules of that language and require modules.
// [ExcludedRequires] asks it.
type Excluder interface {
	// ExcludedRequires lists the requirements, of packages that are none of
	// modules, which exclude a released version. released maps the directory of
	// each releasing module to its version, with or without a leading v. A
	// package whose manifest tracked does not report, as
	// [PrepareRequest.Tracked] does, is not part of the release and is left
	// out; a nil tracked reports none. The requirements of installed packages
	// that the release leaves on a version they exclude are listed too, unless
	// they excluded what they resolved to before it. The list is sorted by Dir,
	// Requires and Version and holds no duplicate.
	ExcludedRequires(fsys fs.FS, modules []config.Module, released map[string]string, tracked func(path string) bool) ([]ExcludedRequire, error)
}

// ExcludedRequire is a requirement, of a package that is no module of its
// language, which excludes the version a module releases as.
type ExcludedRequire struct {
	// Dir is the directory of the package that requires.
	Dir string
	// Requires is the directory of the released module.
	Requires string
	// Version is the specifier as the manifest writes it. For an Installed one
	// it is empty when the specifier is no version range, which can hold a
	// credential.
	Version string
	// Installed says that the lockfile holds the requirement and the release
	// does not move it, as for a package of a registry.
	Installed bool
}

// Loaded is what a [Loader] learned about one module.
type Loaded struct {
	// Name identifies the module among its siblings. For Go it is the module
	// path, a /vN suffix included.
	Name string
	// Root names the scope the requirements resolve in: they reach only
	// modules of the same language and Root. For TypeScript it is the
	// workspace root's directory, and it is empty for a language whose names
	// resolve across the whole repository.
	Root string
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
