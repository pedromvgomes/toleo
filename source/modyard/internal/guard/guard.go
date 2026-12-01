// Package guard judges whether the go.mod of each module in a release is fit
// to be tagged. It takes only values and performs no I/O, so the same inputs
// always produce the same violations.
package guard

import (
	"cmp"
	"fmt"
	goversion "go/version"
	"slices"

	"golang.org/x/mod/modfile"
	"golang.org/x/mod/module"

	"github.com/vipengele/modyard/internal/workspace"
)

// The violation IDs are stable: they appear in output and are what a reader
// filters on.
const (
	// ReplaceDirective is any replace directive. A published module's replace
	// directives are ignored by every module that requires it, so the tagged
	// build would differ from the one consumers get.
	ReplaceDirective = "replace-directive"
	// LocalPath is a require or replace pointing at a filesystem path, which
	// no consumer of the tagged module can resolve.
	LocalPath = "local-path"
	// PseudoVersion is a require on a workspace module at a pseudo-version
	// rather than a release.
	PseudoVersion = "pseudo-version"
	// UnreleasedDependency is a require on a workspace module at a version
	// that is neither an existing tag of that module nor its planned version
	// in this release.
	UnreleasedDependency = "unreleased-dependency"
	// StaleDependency is a require on a workspace module that releases in
	// this plan, at an existing tag of that module other than the planned
	// version.
	StaleDependency = "stale-dependency"
	// GoDirectiveLower is a go directive lower than that of a workspace
	// module the module requires.
	GoDirectiveLower = "go-directive-lower"
)

// defaultGoVersion is the language version the go command assumes for a
// go.mod without a go directive.
const defaultGoVersion = "1.16"

// Violation is one reason a module's go.mod is not fit to be tagged.
type Violation struct {
	// ID is one of the violation ID constants.
	ID string
	// Module is the directory of the releasing module whose go.mod violates.
	Module string
	// Detail names the directive at fault.
	Detail string
}

// Check judges the go.mod of every module in ws whose directory is a key of
// releasing. releasing maps a module directory to the version it releases as
// in this plan; tags maps a module directory to the versions it is already
// tagged at. Directories in releasing that are not workspace modules are
// ignored.
//
// Every replace directive fails, and so does every require or replace whose
// target is a filesystem path, whatever module it names. Other requires are
// judged only when they name a workspace module, and each such require
// reports at most one of pseudo-version, unreleased-dependency and
// stale-dependency, checked in that order: a pseudo-version is never a tag or
// a planned version, and a version that was never tagged is unreleased even
// when its module releases in this plan, so stale-dependency is reported only
// for a version that exists as a tag but is not the planned one. A require on
// the planned version, or on a tag of a module not releasing, passes.
//
// The violations are sorted by module directory, then ID, then detail.
func Check(ws workspace.Workspace, releasing map[string]string, tags map[string][]string) []Violation {
	byPath := map[string]*workspace.Module{}
	for _, m := range ws.Modules {
		byPath[m.Path] = m
	}
	var out []Violation
	for _, m := range ws.Modules {
		if _, ok := releasing[m.Dir]; !ok {
			continue
		}
		add := func(id, format string, args ...any) {
			out = append(out, Violation{ID: id, Module: m.Dir, Detail: fmt.Sprintf(format, args...)})
		}
		for _, r := range m.Replaces {
			target := r.NewPath
			if r.NewVersion != "" {
				target += " " + r.NewVersion
			}
			add(ReplaceDirective, "replace %s => %s", r.OldPath, target)
			if modfile.IsDirectoryPath(r.NewPath) {
				add(LocalPath, "replace %s => %s", r.OldPath, r.NewPath)
			}
		}
		for _, r := range m.Requires {
			if modfile.IsDirectoryPath(r.Path) {
				add(LocalPath, "require %s %s", r.Path, r.Version)
				continue
			}
			dep, ok := byPath[r.Path]
			if !ok || dep == m {
				continue
			}
			planned, releases := releasing[dep.Dir]
			tagged := slices.Contains(tags[dep.Dir], r.Version)
			switch {
			case module.IsPseudoVersion(r.Version):
				add(PseudoVersion, "require %s %s", r.Path, r.Version)
			case releases && r.Version == planned:
			case !tagged:
				add(UnreleasedDependency, "require %s %s", r.Path, r.Version)
			case releases:
				add(StaleDependency, "require %s %s, releasing as %s", r.Path, r.Version, planned)
			}
			own, theirs := goVersion(m), goVersion(dep)
			if goversion.Compare("go"+own, "go"+theirs) < 0 {
				add(GoDirectiveLower, "go %s is lower than go %s of %s", own, theirs, r.Path)
			}
		}
	}
	slices.SortFunc(out, func(a, b Violation) int {
		return cmp.Or(cmp.Compare(a.Module, b.Module), cmp.Compare(a.ID, b.ID), cmp.Compare(a.Detail, b.Detail))
	})
	return out
}

func goVersion(m *workspace.Module) string {
	if m.GoVersion == "" {
		return defaultGoVersion
	}
	return m.GoVersion
}
