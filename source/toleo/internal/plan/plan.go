// Package plan decides, from a workspace, its configuration and its git history, which
// modules release and at what version. It takes only values and performs no I/O, so the
// same inputs always produce the same plan.
package plan

import (
	"cmp"
	"path"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/mod/semver"

	"github.com/pedromvgomes/toleo/internal/commits"
	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/git"
	"github.com/pedromvgomes/toleo/internal/history"
	"github.com/pedromvgomes/toleo/internal/version"
	"github.com/pedromvgomes/toleo/internal/workspace"
)

// Plan is what every workspace module would release.
type Plan struct {
	// Head is the revision the history was collected up to.
	Head string
	// Modules holds one entry per workspace module, sorted by Dir.
	Modules []Module
}

// MajorMigration is a release that crosses into a major version the module's path does
// not yet carry: the module path must gain the /vN suffix before the release can be
// tagged.
type MajorMigration struct {
	// From is the major version of the module path, 1 for a path without a suffix.
	From int
	// To is the major version of the module's next release, at least 2.
	To int
}

// Module is one module's part of the plan.
type Module struct {
	// Dir is the module's directory, slash-separated and relative to the repository root;
	// "." is the root.
	Dir string
	// Current is the module's latest released version, empty when it has none.
	Current string
	// Stable is the module's last stable version, empty when it has none. It equals Current
	// unless the module is on a beta, that is, Current has a pre-release suffix.
	Stable string
	// Taken holds the versions the module's tags already name, those Current leaves out
	// included: see [history.Module].
	Taken []string
	// Commits are the commits since Current that touch a file the module owns, newest
	// first, in the order the history lists them.
	Commits []git.Commit
	// SinceStable are the commits since Stable that touch a file the module owns, in the
	// order of Commits.
	SinceStable []git.Commit
	// Changed is true when Commits is not empty.
	Changed bool
	// AffectedBy lists the changed modules the module reaches through any chain of
	// requires, sorted by directory. A module can be affected without releasing: only
	// its own commits, Cascade, Forced and Promotes make it release.
	AffectedBy []string
	// Cascade is true when a dependency the module's bump_on names releases in this plan,
	// whether that dependency changed, cascaded, was forced or is promoted itself.
	Cascade bool
	// Forced is true when the module was named to release whether or not it changed.
	Forced bool
	// Promotes is true when the module is on a beta and the plan is for the stable channel,
	// which releases it as stable whether or not it changed.
	Promotes bool
	// Bump is the largest bump the commits in SinceStable call for, at least Patch, and None
	// when the module does not release.
	Bump version.Bump
	// Target is the stable version the module leads to, whether or not it releases: Stable
	// moved by the bump of SinceStable, at least a patch, and never below the core of
	// Current. A module with no stable version leads to its initial_version, with the same
	// floor; one never released leads to it as configured, a pre-release suffix included.
	// Target is empty when Stable is not a valid version, which no history of release tags
	// reports.
	Target string
	// Next is the version the module would release as, empty when Bump is None: Target in
	// the stable channel, taken or not, and the next free pre-release of Target in the beta
	// channel or when Target is itself a pre-release.
	Next string
	// MajorMigration is set when Next has a major version of 2 or more that differs from
	// the module path's major; it is nil otherwise.
	MajorMigration *MajorMigration
	// Level is the module's release level from [workspace.Workspace.Levels], or -1 for
	// every module when a dependency cycle leaves the workspace without levels.
	Level int
}

// Compute builds the plan of a plain release, one in the stable channel that forces nothing,
// for every module in ws.
//
// A commit counts for a module when one of the files it touches belongs to the module. A
// file belongs to the innermost directory containing it among the workspace modules and the
// directories cfg excludes, so a file in a nested module, or in an excluded go.mod
// directory, does not count for the enclosing module, and the root module "." owns only the
// files no other directory claims. A commit touching several modules counts fully for each.
//
// The files of a commit are those the history lists, which leaves out what a release wrote
// outside the modules it releases: see [history.LeaveOutReleaseWrites].
//
// Go modules nested in a module directory that are neither workspace modules nor excluded
// are not visible from these values; their files count for the enclosing module.
func Compute(ws workspace.Workspace, cfg config.Config, hist history.History) Plan {
	return ComputeForced(ws, cfg, hist, version.Stable, nil)
}

// ComputeForced is [Compute] for channel, [version.Stable] or [version.Beta], with the modules
// in forced, named by directory, released whether or not they changed: each releases as at least a patch, and counts as a releasing
// dependency for the modules whose bump_on names it. A directory that is not a workspace
// module is ignored.
func ComputeForced(ws workspace.Workspace, cfg config.Config, hist history.History, channel string, forced []string) Plan {
	modules := slices.Clone(ws.Modules)
	slices.SortFunc(modules, func(a, b *workspace.Module) int { return strings.Compare(a.Dir, b.Dir) })

	forcedDirs := map[string]bool{}
	for _, dir := range forced {
		forcedDirs[dir] = true
	}
	owners := ownerDirs(modules, cfg.Exclude)
	byDir := map[string]history.Module{}
	for _, hm := range hist.Modules {
		byDir[hm.Dir] = hm
	}

	entries := map[*workspace.Module]*Module{}
	for _, m := range modules {
		hm := byDir[m.Dir]
		e := &Module{
			Dir:         m.Dir,
			Current:     hm.Version,
			Stable:      hm.StableVersion,
			Taken:       hm.Taken,
			Commits:     owned(hm.Commits, m.Dir, owners),
			SinceStable: owned(hm.SinceStable, m.Dir, owners),
			Promotes:    channel == version.Stable && version.Channel(hm.Version) == version.Beta,
			Level:       -1,
		}
		e.Changed = len(e.Commits) > 0
		e.Forced = forcedDirs[m.Dir]
		entries[m] = e
	}

	for _, m := range modules {
		if !entries[m].Changed {
			continue
		}
		for _, d := range ws.Dependents(m) {
			entries[d].AffectedBy = append(entries[d].AffectedBy, m.Dir)
		}
	}

	cascade(&ws, modules, entries)

	if levels, err := ws.Levels(); err == nil {
		for i, level := range levels {
			for _, m := range level {
				entries[m].Level = i
			}
		}
	}

	p := Plan{Head: hist.Head}
	for _, m := range modules {
		e := entries[m]
		bump := max(suggest(e.SinceStable), version.Patch)
		e.Target = target(e, bump, cmp.Or(m.Config.InitialVersion, cfg.Defaults.InitialVersion))
		if e.releases() {
			e.Bump, e.Next = bump, e.Target
			if e.Target != "" && (channel == version.Beta || version.Channel(e.Target) == version.Beta) {
				e.Next = version.NextBeta(e.Current, e.Target, e.Taken)
			}
		}
		e.MajorMigration = migration(e.Next, m.Major())
		p.Modules = append(p.Modules, *e)
	}
	return p
}

// releases reports whether the module releases in the plan.
func (m *Module) releases() bool {
	return m.Changed || m.Cascade || m.Forced || m.Promotes
}

// cascade marks every module that a bump_on dependency's release forces to release. It
// repeats until nothing changes, so a cascade travels along chains of bump_on edges.
func cascade(ws *workspace.Workspace, modules []*workspace.Module, entries map[*workspace.Module]*Module) {
	for marked := true; marked; {
		marked = false
		for _, m := range modules {
			if entries[m].Cascade {
				continue
			}
			for _, dep := range ws.BumpOn(m) {
				if entries[dep].releases() {
					entries[m].Cascade = true
					marked = true
					break
				}
			}
		}
	}
}

// suggest returns the largest bump the commits cs call for.
func suggest(cs []git.Commit) version.Bump {
	msgs := make([]commits.Message, len(cs))
	for i, c := range cs {
		msgs[i] = commits.Parse(c.Subject, c.Body)
	}
	return version.Suggest(msgs)
}

// target returns the Target of e, whose commits since its last stable version call for bump
// and whose configured initial version is initial, empty for the default one.
func target(e *Module, bump version.Bump, initial string) string {
	floor := version.Core(e.Current)
	switch {
	case e.Stable != "":
		// An invalid Stable leaves the target empty.
		v, _ := version.Target(e.Stable, floor, bump)
		return v
	case e.Current == "":
		return version.Initial(initial)
	}
	return slices.MaxFunc([]string{version.Core(version.Initial(initial)), floor}, semver.Compare)
}

// migration reports the major migration of releasing next from a module name that pins
// the major pathMajor, nil when there is none. A name that pins none, 0, never migrates.
func migration(next string, pathMajor int) *MajorMigration {
	if pathMajor == 0 || !semver.IsValid(next) {
		return nil
	}
	to, err := strconv.Atoi(strings.TrimPrefix(semver.Major(next), "v"))
	if err != nil || to < 2 || to == pathMajor {
		return nil
	}
	return &MajorMigration{From: pathMajor, To: to}
}

// ownerDirs is every directory that can own a file: the workspace modules' and the
// excluded ones, cleaned.
func ownerDirs(modules []*workspace.Module, exclude []string) []string {
	var dirs []string
	for _, m := range modules {
		dirs = append(dirs, path.Clean(m.Dir))
	}
	for _, e := range exclude {
		dirs = append(dirs, path.Clean(e))
	}
	return dirs
}

// owned returns the commits among cs that touch a file whose owner is dir.
func owned(cs []git.Commit, dir string, owners []string) []git.Commit {
	var out []git.Commit
	for _, c := range cs {
		if touches(c, dir, owners) {
			out = append(out, c)
		}
	}
	return out
}

// touches reports whether c touches a file whose owner is dir.
func touches(c git.Commit, dir string, owners []string) bool {
	dir = path.Clean(dir)
	return slices.ContainsFunc(c.Files, func(f string) bool { return Owner(f, owners) == dir })
}

// Owner returns the innermost directory among owners that contains file, or "" when none
// does. "." contains every file.
func Owner(file string, owners []string) string {
	best, bestDepth := "", -1
	for _, d := range owners {
		if depth := containing(file, d); depth > bestDepth {
			best, bestDepth = d, depth
		}
	}
	return best
}

// containing ranks dir by depth when it contains file, and returns -1 when it does not.
// The root "." ranks 0; any other directory ranks by its length, since among directories
// that all contain one file the deepest is the longest.
func containing(file, dir string) int {
	switch {
	case dir == ".":
		return 0
	case strings.HasPrefix(file, dir+"/"):
		return len(dir)
	}
	return -1
}
