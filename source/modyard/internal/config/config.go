// Package config loads and validates the .modyard.yaml file at the root of a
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
	FileName = ".modyard.yaml"

	// SchemaVersion is the only value the file's version key may hold.
	SchemaVersion = 1

	// DefaultInitialVersion is the first version of a module that has no
	// release yet, unless the file says otherwise.
	DefaultInitialVersion = "v0.1.0"

	// DefaultReleaseBranch is the branch release pull requests are made from,
	// unless the file says otherwise.
	DefaultReleaseBranch = "modyard/release"
)

// Config is a validated .modyard.yaml with every default applied.
type Config struct {
	Version  int
	Defaults Defaults
	Release  Release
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
	// Fetchable is false for a module the go command cannot fetch from its
	// origin, such as one whose path is not its directory in the repository.
	// Nothing that needs the module's released versions to resolve from the
	// network is done for it: no go.sum lines in its dependents, no seeded
	// proxy entry and no network verification. It is true unless the module
	// sets it.
	Fetchable bool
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
