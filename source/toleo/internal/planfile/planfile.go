// Package planfile defines the release plan a release pull request carries at
// .toleo/release.yaml: the modules to release, their versions and levels,
// the modules left out although they changed, cascade or are promoted, and the files the
// release writes outside the modules it releases.
//
// [Read] and [Parse] parse the file, [Validate] checks it against a workspace, and
// [Write] renders it in a stable order so that equal plans produce equal
// bytes.
package planfile

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"slices"

	"go.yaml.in/yaml/v3"
	"golang.org/x/mod/semver"

	"github.com/pedromvgomes/toleo/internal/workspace"
)

const (
	// FileName is the name of the plan file, relative to the repository root.
	FileName = ".toleo/release.yaml"

	// SchemaVersion is the only value the file's version key may hold.
	SchemaVersion = 1
)

// Reasons a module is part of a release.
const (
	// ReasonChanged marks a module with commits of its own.
	ReasonChanged = "changed"
	// ReasonCascade marks a module released because a dependency was.
	ReasonCascade = "cascade"
	// ReasonPromotion marks a module released only to make its beta stable.
	ReasonPromotion = "promotion"
	// ReasonOverride marks a module released only because it was forced with --force, or a
	// module on a beta given another pre-release without changes.
	ReasonOverride = "override"
	// ReasonJoined marks a module released only because its requirement on a released
	// module excludes the new version.
	ReasonJoined = "joined"
)

// File is the content of a plan file.
type File struct {
	Version  int       `yaml:"version"`
	Releases []Release `yaml:"releases"`
	Skipped  []Skip    `yaml:"skipped,omitempty"`
	// Written lists the files the release writes that belong to no module it
	// releases, other than the plan itself.
	Written []Written `yaml:"written,omitempty"`
}

// Release is one module's planned release.
type Release struct {
	// Path is the module directory, relative to the repository root.
	Path string `yaml:"path"`
	// Module is the module path its go.mod declares.
	Module string `yaml:"module"`
	// Previous is the module's latest released version, empty for a first
	// release.
	Previous string `yaml:"previous,omitempty"`
	// Version is the version being released.
	Version string `yaml:"version"`
	// Level is the module's release level in the workspace.
	Level int `yaml:"level"`
	// Tree is the git tree hash of the module directory in the release
	// commit's tree.
	Tree string `yaml:"tree"`
	// Reason is one of [ReasonChanged], [ReasonCascade], [ReasonPromotion],
	// [ReasonOverride] and [ReasonJoined].
	Reason string `yaml:"reason"`
}

// Skip is a module left out of the release although it changed, cascades or is
// promoted.
type Skip struct {
	// Path is the module directory, relative to the repository root.
	Path string `yaml:"path"`
	// Reason is free text saying why the module is skipped.
	Reason string `yaml:"reason"`
}

// Written is a file a release writes outside the modules it releases.
type Written struct {
	// Path is the file, relative to the repository root.
	Path string `yaml:"path"`
	// Blob is the git blob hash of what the release wrote. It is empty for a
	// lockfile, which a package manager may rewrite in the release's commit.
	Blob string `yaml:"blob,omitempty"`
}

// NoPlanError reports that the plan file does not exist. It matches
// [fs.ErrNotExist] under [errors.Is], and is told apart from every other read
// failure with [errors.As] or [IsNoPlan].
type NoPlanError struct {
	// Path is the file that was looked for.
	Path string
}

// Error names the missing file.
func (e *NoPlanError) Error() string {
	return "no release plan: " + e.Path + " not found"
}

// Unwrap returns [fs.ErrNotExist].
func (e *NoPlanError) Unwrap() error {
	return fs.ErrNotExist
}

// IsNoPlan reports whether err says the plan file does not exist.
func IsNoPlan(err error) bool {
	var np *NoPlanError
	return errors.As(err, &np)
}

// Read reads and parses [FileName] at the root of fsys. A missing file yields
// a [*NoPlanError], and the content is parsed as by [Parse].
func Read(fsys fs.FS) (File, error) {
	data, err := fs.ReadFile(fsys, FileName)
	if errors.Is(err, fs.ErrNotExist) {
		return File{}, &NoPlanError{Path: FileName}
	}
	if err != nil {
		return File{}, fmt.Errorf("read %s: %w", FileName, err)
	}
	return Parse(data)
}

// Parse parses data, the content of a plan file. It is not checked against a
// workspace; see [Validate]. Keys the schema does not define are an error.
func Parse(data []byte) (File, error) {
	var f File
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(true)
	if err := dec.Decode(&f); err != nil {
		return File{}, fmt.Errorf("parse %s: %w", FileName, err)
	}
	return f, nil
}

// Write renders f to w. Releases are ordered by level, then path, and skipped
// entries and written files by path, whatever order f holds them in; f itself
// is not modified.
func Write(w io.Writer, f File) error {
	out := File{
		Version: f.Version,
		Releases: slices.SortedStableFunc(slices.Values(f.Releases), func(a, b Release) int {
			return cmp.Or(cmp.Compare(a.Level, b.Level), cmp.Compare(a.Path, b.Path))
		}),
		Skipped: slices.SortedStableFunc(slices.Values(f.Skipped), func(a, b Skip) int {
			return cmp.Compare(a.Path, b.Path)
		}),
		Written: slices.SortedStableFunc(slices.Values(f.Written), func(a, b Written) int {
			return cmp.Compare(a.Path, b.Path)
		}),
	}
	if out.Releases == nil {
		out.Releases = []Release{}
	}
	enc := yaml.NewEncoder(w)
	enc.SetIndent(2)
	return errors.Join(enc.Encode(out), enc.Close())
}

// Validate checks f against ws and reports every problem together: an
// unsupported version; releases and skipped entries naming directories that
// are not workspace modules; a module path that differs from the workspace
// module's; versions that are not semantic versions or do not exceed the
// previous one; a directory released twice or both released and skipped; a
// level that differs from the module's level in the workspace; a reason that
// is not one of the defined ones; and a written file listed twice.
func Validate(f File, ws *workspace.Workspace) error {
	var errs []error
	if f.Version != SchemaVersion {
		errs = append(errs, fmt.Errorf("unsupported version %d: want %d", f.Version, SchemaVersion))
	}

	levelOf := map[string]int{}
	levels, err := ws.Levels()
	if err != nil {
		errs = append(errs, fmt.Errorf("workspace levels: %w", err))
	}
	for i, level := range levels {
		for _, m := range level {
			levelOf[m.Dir] = i
		}
	}

	released := map[string]bool{}
	for i, r := range f.Releases {
		at := fmt.Sprintf("releases[%d] %s", i, r.Path)
		if released[r.Path] {
			errs = append(errs, fmt.Errorf("%s: released more than once", at))
		}
		released[r.Path] = true

		if m := ws.Module(r.Path); m == nil {
			errs = append(errs, fmt.Errorf("%s: not a workspace module", at))
		} else {
			if r.Module != m.Name {
				errs = append(errs, fmt.Errorf("%s: module path %q does not match go.mod path %q", at, r.Module, m.Name))
			}
			if want, ok := levelOf[r.Path]; ok && r.Level != want {
				errs = append(errs, fmt.Errorf("%s: level %d contradicts workspace level %d", at, r.Level, want))
			}
		}

		versionOK := semver.IsValid(r.Version)
		if !versionOK {
			errs = append(errs, fmt.Errorf("%s: version %q is not a valid semantic version", at, r.Version))
		}
		if r.Previous != "" {
			switch {
			case !semver.IsValid(r.Previous):
				errs = append(errs, fmt.Errorf("%s: previous %q is not a valid semantic version", at, r.Previous))
			case versionOK && semver.Compare(r.Version, r.Previous) <= 0:
				errs = append(errs, fmt.Errorf("%s: version %s does not exceed previous %s", at, r.Version, r.Previous))
			}
		}

		switch r.Reason {
		case ReasonChanged, ReasonCascade, ReasonPromotion, ReasonOverride, ReasonJoined:
		default:
			errs = append(errs, fmt.Errorf("%s: reason %q is not one of changed, cascade, promotion, override, joined", at, r.Reason))
		}
	}

	skipped := map[string]bool{}
	for i, s := range f.Skipped {
		at := fmt.Sprintf("skipped[%d] %s", i, s.Path)
		if skipped[s.Path] {
			errs = append(errs, fmt.Errorf("%s: skipped more than once", at))
		}
		skipped[s.Path] = true
		if ws.Module(s.Path) == nil {
			errs = append(errs, fmt.Errorf("%s: not a workspace module", at))
		}
		if released[s.Path] {
			errs = append(errs, fmt.Errorf("%s: both released and skipped", at))
		}
	}

	written := map[string]bool{}
	for i, w := range f.Written {
		if written[w.Path] {
			errs = append(errs, fmt.Errorf("written[%d] %s: written more than once", i, w.Path))
		}
		written[w.Path] = true
	}
	return errors.Join(errs...)
}
