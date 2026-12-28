// Package plan decides, from a workspace, its configuration and its git history, which
// modules release and at what version. It takes only values and performs no I/O, so the
// same inputs always produce the same plan.
package plan

import (
	"path"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/mod/semver"

	"github.com/pedromvgomes/toleo/internal/commits"
	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/git"
	"github.com/pedromvgomes/toleo/internal/history"
	"github.com/pedromvgomes/toleo/internal/planfile"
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
	// Commits are the commits since Current that touch a file the module owns, newest
	// first, in the order the history lists them.
	Commits []git.Commit
	// Changed is true when the module has commits of its own.
	Changed bool
	// AffectedBy lists the changed modules the module reaches through any chain of
	// requires, sorted by directory. A module can be affected without releasing: only
	// its own commits, Cascade and Forced make it release.
	AffectedBy []string
	// Cascade is true when a dependency the module's bump_on names releases in this plan,
	// whether that dependency changed, cascaded or was forced itself.
	Cascade bool
	// Forced is true when the module was named to release whether or not it changed.
	Forced bool
	// Bump is the suggested bump: the one the module's commits call for, at least Patch
	// under Cascade or Forced, and None when the module does not release.
	Bump version.Bump
	// Next is the version the module would release as, empty when Bump is None. An
	// untagged module releases as its initial_version. Next is also empty when Current is
	// not a valid version, which no history of release tags reports.
	Next string
	// MajorMigration is set when Next has a major version of 2 or more that differs from
	// the module path's major; it is nil otherwise.
	MajorMigration *MajorMigration
	// Level is the module's release level from [workspace.Workspace.Levels], or -1 for
	// every module when a dependency cycle leaves the workspace without levels.
	Level int
}

// Compute builds the plan for every module in ws.
//
// A commit counts for a module when one of the files it touches belongs to the module. A
// file belongs to the innermost directory containing it among the workspace modules and the
// directories cfg excludes, so a file in a nested module, or in an excluded go.mod
// directory, does not count for the enclosing module, and the root module "." owns only the
// files no other directory claims. A commit touching several modules counts fully for each.
//
// In a commit that touches [planfile.FileName], the files a release writes outside the modules
// it releases belong to none: see releaseWrites.
//
// Go modules nested in a module directory that are neither workspace modules nor excluded
// are not visible from these values; their files count for the enclosing module.
func Compute(ws workspace.Workspace, cfg config.Config, hist history.History) Plan {
	return ComputeForced(ws, cfg, hist, nil)
}

// ComputeForced is [Compute] with the modules in forced, named by directory, released whether
// or not they changed: each releases as at least a patch, and counts as a releasing
// dependency for the modules whose bump_on names it. A directory that is not a workspace
// module is ignored.
func ComputeForced(ws workspace.Workspace, cfg config.Config, hist history.History, forced []string) Plan {
	modules := slices.Clone(ws.Modules)
	slices.SortFunc(modules, func(a, b *workspace.Module) int { return strings.Compare(a.Dir, b.Dir) })

	forcedDirs := map[string]bool{}
	for _, dir := range forced {
		forcedDirs[dir] = true
	}
	owners := ownerDirs(modules, cfg.Exclude)
	packages := map[string]bool{}
	for _, m := range modules {
		if m.Config.Language == config.LanguageTypeScript {
			packages[path.Clean(m.Dir)] = true
		}
	}
	byDir := map[string]history.Module{}
	for _, hm := range hist.Modules {
		byDir[hm.Dir] = hm
	}

	entries := map[*workspace.Module]*Module{}
	for _, m := range modules {
		hm := byDir[m.Dir]
		e := &Module{Dir: m.Dir, Current: hm.Version, Level: -1}
		for _, c := range hm.Commits {
			if touches(c, m.Dir, owners, packages) {
				e.Commits = append(e.Commits, c)
			}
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
		e.Bump = suggest(e)
		e.Next = next(e, m, cfg)
		e.MajorMigration = migration(e.Next, m.Major())
		p.Modules = append(p.Modules, *e)
	}
	return p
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
				if d := entries[dep]; d.Changed || d.Cascade || d.Forced {
					entries[m].Cascade = true
					marked = true
					break
				}
			}
		}
	}
}

func suggest(e *Module) version.Bump {
	msgs := make([]commits.Message, len(e.Commits))
	for i, c := range e.Commits {
		msgs[i] = commits.Parse(c.Subject, c.Body)
	}
	b := version.Suggest(msgs)
	if e.Cascade || e.Forced {
		b = max(b, version.Patch)
	}
	return b
}

func next(e *Module, m *workspace.Module, cfg config.Config) string {
	if e.Bump == version.None {
		return ""
	}
	if e.Current == "" {
		initial := m.Config.InitialVersion
		if initial == "" {
			initial = cfg.Defaults.InitialVersion
		}
		return version.Initial(initial)
	}
	v, err := version.Next(e.Current, e.Bump)
	if err != nil {
		return ""
	}
	return v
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

// touches reports whether c touches a file whose owner is dir, other than the releaseWrites of
// a commit that touches the plan file. packages holds the directories of the TypeScript modules.
func touches(c git.Commit, dir string, owners []string, packages map[string]bool) bool {
	dir = path.Clean(dir)
	planned := slices.Contains(c.Files, planfile.FileName)
	return slices.ContainsFunc(c.Files, func(f string) bool {
		return owner(f, owners) == dir && (!planned || !releaseWrites(f, packages))
	})
}

// releaseWrites reports whether file is one a release writes outside the modules it releases:
// the plan file, the root go.work, a lockfile the TypeScript stages edit, or the package.json
// of a directory that is no TypeScript module, whose ranges those stages move. Only the name
// tells, so an edit made by hand to such a file in the release's commit is not seen.
func releaseWrites(file string, packages map[string]bool) bool {
	switch path.Base(file) {
	case "package-lock.json", "pnpm-lock.yaml", "yarn.lock":
		return true
	case "package.json":
		return !packages[path.Dir(file)]
	}
	return file == planfile.FileName || file == "go.work"
}

// owner returns the innermost directory among owners that contains file, or "" when none
// does. "." contains every file.
func owner(file string, owners []string) string {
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
