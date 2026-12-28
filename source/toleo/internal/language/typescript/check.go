package typescript

import (
	"cmp"
	"fmt"
	"io/fs"
	"slices"
	"strings"

	"golang.org/x/mod/semver"

	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/language"
)

// packageID names a package among the modules of its workspace.
type packageID struct{ root, name string }

// modulePackage is a module's package as Check reads it. version is the manifest's in
// tag form.
type modulePackage struct {
	id           packageID
	dir, version string
	pkg          manifest
}

// Check reports, for every unit planned at a stable version, each requirement
// that only a pre-release of a sibling satisfies. A sibling is a TypeScript
// module of the unit's workspace: a package that is no TypeScript module is never
// released, so a requirement on it has no fix. When the sibling is itself one
// of the units judged, at a stable version no lower than the pre-release, the
// fix is to edit the range. A unit without a version, or
// planned at a pre-release, is not judged.
func (Stages) Check(req language.CheckRequest) []language.Violation {
	units := slices.DeleteFunc(supported(req.Units), func(u language.Unit) bool { return !language.Stable(u.Version) })
	if len(units) == 0 {
		return nil
	}
	byDir := map[string]modulePackage{}
	byID := map[packageID]modulePackage{}
	for _, m := range req.Config.Modules {
		if m.Language != config.LanguageTypeScript {
			continue
		}
		p, err := readPackage(req.FS, m.Path)
		if err != nil {
			return []language.Violation{{ID: language.ViolationWorkspaceUnreadable, Module: m.Path, Detail: err.Error()}}
		}
		byDir[p.dir], byID[p.id] = p, p
	}
	planned := map[string]string{}
	for _, u := range units {
		planned[u.Dir] = u.Version
	}
	var out []language.Violation
	for _, u := range units {
		p := byDir[u.Dir]
		for _, d := range p.pkg.deps() {
			sibling, ok := byID[packageID{p.id.root, d.name}]
			if !ok || sibling.dir == u.Dir {
				continue
			}
			if required, ok := prereleaseRequired(d.spec, sibling.version); ok {
				requirement := fmt.Sprintf("require %s %s", d.name, d.spec)
				detail := language.PrereleaseDetail(requirement, d.name, required, req.Tags[sibling.dir])
				if v, ok := planned[sibling.dir]; ok && semver.Compare(v, required) >= 0 {
					detail = fmt.Sprintf("%s is on a pre-release, and %s releases as %s: edit the range to accept it, such as by adding || ^%s, in an ordinary change first",
						requirement, d.name, v, strings.TrimPrefix(v, "v"))
				}
				out = append(out, language.Violation{ID: language.ViolationPrereleaseDependency, Module: u.Dir, Detail: detail})
			}
		}
	}
	slices.SortFunc(out, func(a, b language.Violation) int {
		return cmp.Or(cmp.Compare(a.Module, b.Module), cmp.Compare(a.Detail, b.Detail))
	})
	return slices.Compact(out)
}

// readPackage reads the package in dir and finds its workspace.
func readPackage(fsys fs.FS, dir string) (modulePackage, error) {
	root, err := workspaceRoot(fsys, dir)
	if err != nil {
		return modulePackage{}, err
	}
	pkg, err := readManifest(fsys, dir)
	if err != nil {
		return modulePackage{}, err
	}
	name, _ := pkg.str("name")
	version, _ := pkg.str("version")
	return modulePackage{id: packageID{root, name}, dir: dir, version: "v" + version, pkg: pkg}, nil
}

// prereleaseRequired reports whether spec needs a pre-release of a sibling
// whose manifest is at version own, and returns the lowest one it needs. A bare
// workspace:*, workspace:^ or workspace:~ needs own when own is a pre-release.
// A range needs one when each of its alternatives has a lower or exact bound on
// a pre-release. A specifier that is not a range needs none.
func prereleaseRequired(spec, own string) (string, bool) {
	bounds, linked := strings.CutPrefix(spec, "workspace:")
	if linked && (bounds == "*" || bounds == "^" || bounds == "~") {
		return own, semver.Prerelease(own) != ""
	}
	r, ok := parseRange(bounds)
	if !ok {
		return "", false
	}
	lowest := ""
	for _, set := range r {
		i := slices.IndexFunc(set, func(c comparator) bool {
			return c.op != "<" && c.op != "<=" && semver.Prerelease(c.version) != ""
		})
		if i < 0 {
			return "", false
		}
		if lowest == "" || semver.Compare(set[i].version, lowest) < 0 {
			lowest = set[i].version
		}
	}
	return lowest, true
}
