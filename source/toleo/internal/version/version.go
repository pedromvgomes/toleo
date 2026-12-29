// Package version decides how a module's version moves: the bump its commits call for, the
// version that bump produces, and whether a proposed version is acceptable. It performs no I/O.
package version

import (
	"errors"
	"fmt"
	"math/big"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/mod/semver"

	"github.com/pedromvgomes/toleo/internal/commits"
)

// DefaultInitial is the first version of a module that has never been released.
const DefaultInitial = "v0.1.0"

// The channels [Channel] gives.
const (
	Stable = "stable"
	Beta   = "beta"
)

// Channel returns the channel of v, a valid version: [Beta] when it carries a
// pre-release suffix of any kind, else [Stable].
func Channel(v string) string {
	if semver.Prerelease(v) != "" {
		return Beta
	}
	return Stable
}

// StableAbove reports whether tag, a tag of the module with tag prefix prefix, names a stable
// version higher than v. A tag names a version only when what follows the prefix is a full
// vMAJOR.MINOR.PATCH semantic version, with or without pre-release and build suffixes, which
// floating tags such as "v1" and the tags of a module nested under the prefix are not.
func StableAbove(tag, prefix, v string) bool {
	have := strings.TrimPrefix(tag, prefix)
	return semver.IsValid(have) && semver.Canonical(have) == strings.TrimSuffix(have, semver.Build(have)) &&
		Channel(have) == Stable && semver.Compare(have, v) > 0
}

// Bump is the size of a version change. The values are ordered so the larger one wins when
// several commits disagree.
type Bump int

const (
	None Bump = iota
	Patch
	Minor
	Major
)

func (b Bump) String() string {
	switch b {
	case None:
		return "none"
	case Patch:
		return "patch"
	case Minor:
		return "minor"
	case Major:
		return "major"
	}
	return fmt.Sprintf("Bump(%d)", int(b))
}

// Suggest returns the largest bump the messages call for. A breaking change is Major, a feat is
// Minor, and every other commit, conventional or not, is Patch. No messages means None.
func Suggest(msgs []commits.Message) Bump {
	bump := None
	for _, m := range msgs {
		b := Patch
		switch {
		case m.Breaking:
			b = Major
		case m.Type == "feat":
			b = Minor
		}
		bump = max(bump, b)
	}
	return bump
}

// Next applies b to current, a vMAJOR.MINOR.PATCH version that may carry a pre-release or build
// suffix.
//
// From v1 onwards the bump is standard semver. A 0.x version treats Major and Minor alike as a
// minor bump and Patch as a patch bump, so Next never produces v1.0.0; that move is an explicit
// choice made through Validate. A Patch bump of a pre-release drops the suffix and yields the
// release core (v1.2.0-rc.1 becomes v1.2.0). A Minor or Major bump of a pre-release is computed
// from the core as for a release, so v1.2.0-rc.1 becomes v1.3.0 or v2.0.0. The result never
// carries a suffix.
func Next(current string, b Bump) (string, error) {
	if !semver.IsValid(current) {
		return "", fmt.Errorf("invalid version %q", current)
	}
	if b < Patch || b > Major {
		return "", fmt.Errorf("cannot apply bump %s to %s", b, current)
	}
	core := Core(current)
	if b == Patch && Channel(current) == Beta {
		return core, nil
	}
	parts := strings.Split(strings.TrimPrefix(core, "v"), ".")
	// The core of a valid version is three decimal numbers; an overflowing one saturates.
	major, _ := strconv.Atoi(parts[0])
	minor, _ := strconv.Atoi(parts[1])
	patch, _ := strconv.Atoi(parts[2])

	if major == 0 && b == Major {
		b = Minor
	}
	switch b {
	case Major:
		major, minor, patch = major+1, 0, 0
	case Minor:
		minor, patch = minor+1, 0
	default:
		patch++
	}
	return fmt.Sprintf("v%d.%d.%d", major, minor, patch), nil
}

// Core returns the release core of v, a valid version: vMAJOR.MINOR.PATCH without the
// pre-release and build suffixes. It is empty for any other v.
func Core(v string) string {
	return strings.TrimSuffix(semver.Canonical(v), semver.Prerelease(v))
}

// Target returns the stable version that b leads to from stable, the last stable version, but
// never one below floor, the core of the latest release: a pre-release leads at least to its
// own core, which exceeds what b gives when its version was typed or came from a migration.
func Target(stable, floor string, b Bump) (string, error) {
	next, err := Next(stable, b)
	if err != nil {
		return "", err
	}
	// An empty or invalid floor orders below every version.
	return slices.MaxFunc([]string{next, floor}, semver.Compare), nil
}

// NextBeta returns the pre-release of target, a valid version, that follows latest, the latest
// release, empty when there is none, and is not among taken: <target>-beta.1, or target itself
// when it is a pre-release already, when that orders above latest, and otherwise latest with its
// last pre-release identifier incremented (v1.2.0-rc.1 becomes v1.2.0-rc.2), or with .1 appended
// when that identifier is not a number. A taken result is incremented the same way until it is
// free. target orders above latest unless latest is a pre-release. Build metadata is dropped.
func NextBeta(latest, target string, taken []string) string {
	next := semver.Canonical(target)
	if semver.Prerelease(next) == "" {
		next += "-beta.1"
	}
	if semver.Compare(next, latest) <= 0 {
		next = increment(semver.Canonical(latest))
	}
	for slices.Contains(taken, next) {
		next = increment(next)
	}
	return next
}

// increment returns v, a canonical pre-release, with its last pre-release identifier
// incremented, or with .1 appended when that identifier is not a number.
func increment(v string) string {
	ids := strings.Split(semver.Prerelease(v), ".")
	last := strings.TrimPrefix(ids[len(ids)-1], "-")
	// A hyphen is part of an identifier, so only one made of digits is a number, which may be
	// too large for any integer type.
	if last == "" || strings.Trim(last, "0123456789") != "" {
		return v + ".1"
	}
	n, _ := new(big.Int).SetString(last, 10)
	return strings.TrimSuffix(v, last) + n.Add(n, big.NewInt(1)).String()
}

// Initial returns the first version of a module: initialVersion when set, DefaultInitial
// otherwise.
func Initial(initialVersion string) string {
	if initialVersion != "" {
		return initialVersion
	}
	return DefaultInitial
}

// Validate reports whether proposed is an acceptable successor of current: both must be valid
// semver and proposed must be greater. Any jump is allowed, including 0.x to v1.0.0.
func Validate(current, proposed string) error {
	if !semver.IsValid(current) {
		return fmt.Errorf("invalid current version %q", current)
	}
	if !semver.IsValid(proposed) {
		return fmt.Errorf("invalid proposed version %q", proposed)
	}
	if semver.Compare(proposed, current) <= 0 {
		return errors.New("proposed version " + proposed + " is not greater than " + current)
	}
	return nil
}

// NeedsMigration reports whether moving from current to proposed enters a major version of 2 or
// higher, which changes the module path and is handled by the major-version workflow rather than
// by a plain version bump. Invalid versions never need migration.
func NeedsMigration(current, proposed string) bool {
	if !semver.IsValid(current) || !semver.IsValid(proposed) {
		return false
	}
	major, _ := strconv.Atoi(strings.TrimPrefix(semver.Major(proposed), "v"))
	return major >= 2 && semver.Major(proposed) != semver.Major(current)
}
