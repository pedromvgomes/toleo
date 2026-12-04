// Package config loads and validates the .toleo.yaml file at the root of a
// repository.
//
// [Parse] turns file contents into a [Config] with every default applied, and
// [Load] reads the file from a file system first. A file with problems yields
// an [Errors] value listing all of them, each naming the file, the line and
// the key it is about.
package config

import (
	"errors"
	"fmt"
	"io/fs"
	"strings"
)

const (
	// FileName is the name of the configuration file, relative to the
	// repository root.
	FileName = ".toleo.yaml"

	// SchemaVersion is the only value the file's version key may hold.
	SchemaVersion = 1

	// DefaultInitialVersion is the first version of a module that has no
	// release yet, unless the file says otherwise.
	DefaultInitialVersion = "v0.1.0"

	// DefaultReleaseBranch is the branch release pull requests are made from,
	// unless the file says otherwise.
	DefaultReleaseBranch = "toleo/release"

	// DefaultPipelineSource is where the generated workflow takes toleo and
	// its reusable workflows from, unless the file says otherwise.
	DefaultPipelineSource = PipelineSourceRelease

	// DefaultPipelineBranch is the branch the generated workflow publishes
	// from, unless the file says otherwise.
	DefaultPipelineBranch = "main"

	// DefaultBuildCommand builds every package of a module, unless the file
	// says otherwise.
	DefaultBuildCommand = "go build ./..."

	// DefaultTestCommand tests every package of a module, unless the file says
	// otherwise.
	DefaultTestCommand = "go test ./..."
)

// The languages a module may declare.
const (
	LanguageGo = "go"
	// LanguageGeneric is a folder without a manifest, versioned by its tags
	// alone.
	LanguageGeneric = "generic"
	// LanguageTypeScript is a package of an npm, pnpm or yarn workspace.
	LanguageTypeScript = "typescript"
)

// The ways a module's releases reach their consumers.
const (
	// DistributionRegistry publishes to the language's package registry.
	DistributionRegistry = "registry"
	// DistributionAssets attaches the release to its GitHub Release.
	DistributionAssets = "assets"
	// DistributionTag publishes nothing beyond the tag.
	DistributionTag = "tag"
)

// DistributionSet is the distributions a language supports.
type DistributionSet struct {
	// Default is the distribution of a module that sets none.
	Default string
	// Supported lists every distribution the language supports, Default
	// included, in the order a message names them.
	Supported []string
}

// Distributions maps each language to the distributions it supports. A pair
// of language and distribution outside it is a configuration problem.
var Distributions = map[string]DistributionSet{
	LanguageGo: {
		Default:   DistributionRegistry,
		Supported: []string{DistributionRegistry, DistributionAssets},
	},
	LanguageGeneric: {
		Default:   DistributionTag,
		Supported: []string{DistributionTag, DistributionAssets},
	},
	// A TypeScript package's default is the registry unless its manifest is
	// private, which its loader reports as the module's own default.
	LanguageTypeScript: {
		Default:   DistributionRegistry,
		Supported: []string{DistributionRegistry, DistributionTag, DistributionAssets},
	},
}

// The values of pipeline.source.
const (
	// PipelineSourceRelease runs a released toleo and calls the reusable
	// workflows of its repository at a released ref.
	PipelineSourceRelease = "release"
	// PipelineSourceLocal builds toleo from source and calls the reusable
	// workflows of this repository.
	PipelineSourceLocal = "local"
)

// The values of a pipeline permission.
const (
	PermissionRead  = "read"
	PermissionWrite = "write"
)

// Config is a validated .toleo.yaml with every default applied.
type Config struct {
	Version  int
	Defaults Defaults
	Release  Release
	Pipeline Pipeline
	// Exclude lists directories whose go.mod files are not workspace modules.
	Exclude []string
	Modules []Module
}

// Defaults holds the values a module takes when it does not set its own.
type Defaults struct {
	BumpOn         BumpOn
	InitialVersion string
}

// Release configures the release pull request.
type Release struct {
	Branch string
}

// Pipeline configures the CI workflow generated for the repository, with every
// default applied.
type Pipeline struct {
	// Source is [PipelineSourceRelease] or [PipelineSourceLocal].
	Source string
	// DefaultBranch is the branch whose pushes publish releases.
	DefaultBranch string
	// GoVersion is the Go version the workflow sets up. It is empty when the
	// highest go directive among the workspace modules applies.
	GoVersion string
	// BuildCommand and TestCommand run in each module's directory.
	BuildCommand string
	TestCommand  string
	Build        Stage
	Ship         Stage
}

// Stage is one stage of the pipeline.
type Stage struct {
	// Permissions are the GitHub permissions the stage holds beyond its
	// baseline, by name. It is nil when the stage adds none.
	Permissions map[string]string
}

// StageBaseline is the permission every stage holds before its own additions.
var StageBaseline = map[string]string{"contents": PermissionRead}

// Resolved returns every permission the stage holds: the baseline with the
// stage's additions applied. The map is a copy the caller may change.
func (s Stage) Resolved() map[string]string {
	out := make(map[string]string)
	for k, v := range StageBaseline {
		out[k] = v
	}
	for k, v := range s.Permissions {
		out[k] = v
	}
	return out
}

// BumpOn says which dependencies force a patch release of a module when they
// release: every module in the workspace, or the listed ones.
type BumpOn struct {
	All     bool
	Modules []string
}

// Module is one workspace module, with its defaults resolved.
type Module struct {
	// Path is the module's directory, slash-separated and relative to the
	// repository root; "." is the root.
	Path string
	// TagPrefix precedes the version in the module's tag names, trailing slash
	// included, so a tag name is TagPrefix + "v1.2.3". It is empty for a
	// module whose tags are bare versions.
	TagPrefix string
	// BumpOn is the module's own setting, or the file's default when the
	// module has none.
	BumpOn BumpOn
	// InitialVersion is the module's own setting, or the file's default when
	// the module has none.
	InitialVersion string
	// BootstrapSHA is the commit where the history of an untagged module
	// starts. It is empty when unset.
	BootstrapSHA string
	// FloatMajor moves a floating <prefix>vN tag on release.
	FloatMajor bool
	// Language is the language of the module's ecosystem, one of the keys of
	// [Distributions].
	Language string
	// Distribution is how the module's releases reach their consumers, one
	// of the values [Distributions] lists for its language. It is the
	// language's default unless the module sets it. A module distributed as
	// [DistributionAssets] is not resolved from a registry, so nothing that
	// needs its released versions to resolve from the network is done for it:
	// no go.sum lines in its dependents, no seeded proxy entry and no network
	// verification.
	Distribution string
	// DistributionDeclared is true when the module's entry names its
	// distribution. A language whose default depends on the module's manifest
	// supplies it only when the entry names none.
	DistributionDeclared bool
}

// Error is one problem found in the configuration file.
type Error struct {
	File string
	// Line is the 1-based line the problem is on.
	Line int
	// Key is the dotted path of the offending key, such as
	// "modules[1].tag_prefix". It is empty for a problem with the file as a
	// whole.
	Key     string
	Message string
}

// Error formats the problem as "file:line: key: message".
func (e *Error) Error() string {
	if e.Key == "" {
		return fmt.Sprintf("%s:%d: %s", e.File, e.Line, e.Message)
	}
	return fmt.Sprintf("%s:%d: %s: %s", e.File, e.Line, e.Key, e.Message)
}

// Errors is every problem found in one configuration file, in line order.
type Errors []*Error

// Error lists the problems one per line.
func (es Errors) Error() string {
	lines := make([]string, len(es))
	for i, e := range es {
		lines[i] = e.Error()
	}
	return strings.Join(lines, "\n")
}

// Unwrap exposes each problem to [errors.As].
func (es Errors) Unwrap() []error {
	out := make([]error, len(es))
	for i, e := range es {
		out[i] = e
	}
	return out
}

// NotFoundError reports that the configuration file does not exist. It matches
// [fs.ErrNotExist] under [errors.Is].
type NotFoundError struct {
	// Path is the file that was looked for.
	Path string
}

// Error names the missing file.
func (e *NotFoundError) Error() string {
	return e.Path + " not found"
}

// Unwrap returns [fs.ErrNotExist].
func (e *NotFoundError) Unwrap() error {
	return fs.ErrNotExist
}

// IsNotFound reports whether err says the configuration file does not exist.
func IsNotFound(err error) bool {
	var nf *NotFoundError
	return errors.As(err, &nf)
}
