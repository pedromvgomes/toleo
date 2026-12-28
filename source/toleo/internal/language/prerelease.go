package language

import (
	"slices"

	"golang.org/x/mod/semver"
)

// The violation ids that more than one language's Check stage reports.
const (
	// ViolationWorkspaceUnreadable is a tree a Check stage cannot read the
	// workspace from.
	ViolationWorkspaceUnreadable = "workspace-unreadable"
	// ViolationPrereleaseDependency is a module planned at a stable version
	// that requires a pre-release of a sibling.
	ViolationPrereleaseDependency = "prerelease-dependency"
)

// Stable reports whether version, in tag form such as v1.2.0, is a semantic
// version without a pre-release.
func Stable(version string) bool {
	return semver.IsValid(version) && semver.Prerelease(version) == ""
}

// PrereleaseDetail is the detail of a [ViolationPrereleaseDependency]:
// requirement, which needs the pre-release required of sibling, and the fix.
// tags are the versions sibling is tagged at. The fix is to move the
// requirement to the highest stable one at or above required, or, when there is
// none, to release sibling as stable.
func PrereleaseDetail(requirement, sibling, required string, tags []string) string {
	stable := slices.DeleteFunc(slices.Clone(tags), func(v string) bool { return !Stable(v) })
	highest := slices.MaxFunc(append(stable, required), semver.Compare)
	if highest == required {
		return requirement + " is on a pre-release: release " + sibling + " as stable too"
	}
	return requirement + " is on a pre-release: move the requirement to " + highest + " in an ordinary change first"
}
