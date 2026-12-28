package typescript

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"slices"
	"strings"

	"golang.org/x/mod/semver"

	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/language"
)

// Prepare starts the preparation of one release of the TypeScript packages
// among req.Units. A package whose distribution TypeScript does not support is
// left out.
func (Stages) Prepare(req language.PrepareRequest) (language.Session, error) {
	return &session{fsys: req.FS, modules: req.Config.Modules, units: supported(req.Units), tracked: req.Tracked, renames: map[rename]bool{}}, nil
}

// rename is one specifier a release moves: the requirement of the package in
// dir, of the workspace at root, on the package name in the directory requires,
// from the specifier old to new.
type rename struct {
	root, dir, name, requires, old, new string
}

// session is one release of TypeScript packages. It remembers the specifiers
// it pinned, which the lockfile still holds as they were.
type session struct {
	fsys    fs.FS
	modules []config.Module
	units   []language.Unit
	tracked func(path string) bool
	renames map[rename]bool
	sealed  bool
}

// planned returns the version a unit releases as, without its leading v.
func planned(u language.Unit) string {
	return strings.TrimPrefix(u.Version, "v")
}

// pinSpecifier returns a specifier that is one version moved to version,
// keeping the workspace: and the ^, ~ or = in front of it. Any other
// specifier, such as workspace:^, file:, link:, * or a range, is returned as
// it is.
func pinSpecifier(spec, version string) string {
	body := strings.TrimPrefix(spec, "workspace:")
	m := pinnable.FindStringSubmatch(body)
	if m == nil {
		return spec
	}
	return strings.TrimSuffix(spec, body) + m[1] + version
}

// moveSpecifier returns spec changed so that it holds version, as manager, npm
// or yarn, needs of a requirement on a sibling: a single version moves as in
// [pinSpecifier], and a range that excludes version gets the alternative
// ^version. So does a range that admits a stable version but, by
// [prereleaseRequired], needs a pre-release in every alternative. A last
// alternative that is a caret on a pre-release is replaced rather than
// followed, and a stable version drops it when the rest of the range holds the
// version. Every other byte of the range stays, and a specifier that is not a
// range, or that [linksAnything], is returned as it is.
func moveSpecifier(spec, version, manager string) string {
	body := strings.TrimPrefix(spec, "workspace:")
	prefix := strings.TrimSuffix(spec, body)
	if pinnable.MatchString(body) {
		return pinSpecifier(spec, version)
	}
	r, ok := parseRange(body)
	if !ok || linksAnything(spec, manager) {
		return spec
	}
	admits := r.admits(version)
	// An alternative that bounds nothing keeps npm from holding any
	// pre-release, whatever is added. npm links one to * and yarn only to
	// workspace:*, so without that protocol yarn needs the version named.
	if !admits && slices.ContainsFunc(r, func(set []comparator) bool { return len(set) == 0 }) {
		if prefix == "" && isYarn(manager) {
			return "^" + version
		}
		return prefix + "*"
	}
	stable := semver.Prerelease("v"+version) == ""
	if i := strings.LastIndex(body, "||"); i >= 0 && (stable || !admits) {
		last := pinnable.FindStringSubmatch(strings.TrimSpace(body[i+2:]))
		if last != nil && last[1] == "^" && semver.Prerelease("v"+last[2]) != "" {
			rest := strings.TrimRight(body[:i], " ")
			if stable && specifierAdmits(rest, version, manager) {
				// The rest can be a single version, or end in such an
				// alternative itself.
				return moveSpecifier(prefix+cmp.Or(rest, "*"), version, manager)
			}
			return prefix + body[:strings.LastIndex(body, "^")] + "^" + version
		}
	}
	if _, needs := prereleaseRequired(spec, "v"+version); !admits || stable && needs {
		return spec + " || ^" + version
	}
	return spec
}

// quote writes s as the JSON string npm and yarn write, which keeps <, > and &
// as they are.
func quote(s string) string {
	var b bytes.Buffer
	e := json.NewEncoder(&b)
	e.SetEscapeHTML(false)
	// A string encodes.
	_ = e.Encode(s)
	return strings.TrimSuffix(b.String(), "\n")
}

// sibling is a released package as the packages of its workspace name it.
type sibling struct {
	dir, version string
}

// releasedWorkspace is a workspace holding released packages, by name.
type releasedWorkspace struct {
	manager  string
	released map[string]sibling
}

// releasedPackage is a released package read for [session.Pin].
type releasedPackage struct {
	root     string
	manifest manifest
}

// releasedWorkspaces reads the released packages, by directory, and their
// workspaces, by root. versions maps the directory of each released package to
// its version, without its leading v.
func releasedWorkspaces(fsys fs.FS, versions map[string]string) (map[string]releasedWorkspace, map[string]releasedPackage, error) {
	out := map[string]releasedWorkspace{}
	packages := map[string]releasedPackage{}
	for _, dir := range slices.Sorted(maps.Keys(versions)) {
		root, err := workspaceRoot(fsys, dir)
		if err != nil {
			return nil, nil, fmt.Errorf("release %s: %w", dir, err)
		}
		w, ok := out[root]
		if !ok {
			manager, err := managerOf(fsys, root)
			if err != nil {
				return nil, nil, fmt.Errorf("release %s: %w", dir, err)
			}
			w = releasedWorkspace{manager: manager, released: map[string]sibling{}}
			out[root] = w
		}
		pkg, err := readManifest(fsys, dir)
		if err != nil {
			return nil, nil, err
		}
		name, _ := pkg.str("name")
		w.released[name] = sibling{dir: dir, version: versions[dir]}
		packages[dir] = releasedPackage{root: root, manifest: pkg}
	}
	return out, packages, nil
}

// move is a requirement of a package on a released sibling and the specifier
// it moves to.
type move struct {
	dep            dep
	requires, spec string
}

// moves lists the requirements of pkg that the release of w changes. A package
// that releases moves every requirement its manager needs moved. Any other one
// only moves a requirement that excludes the released version, and none in a
// pnpm workspace, which links a sibling whatever the specifier says.
func (w releasedWorkspace) moves(pkg manifest, releasing bool) []move {
	own, _ := pkg.str("name")
	pnpm := w.manager == managerPNPM
	var out []move
	for _, d := range pkg.deps() {
		s, ok := w.released[d.name]
		if !ok || d.name == own || !releasing && (pnpm || specifierAdmits(d.spec, s.version, w.manager)) {
			continue
		}
		var spec string
		if pnpm {
			spec = pinSpecifier(d.spec, s.version)
		} else {
			spec = moveSpecifier(d.spec, s.version, w.manager)
		}
		if spec != d.spec {
			out = append(out, move{dep: d, requires: s.dir, spec: spec})
		}
	}
	return out
}

// outsider is a package of a workspace that is no TypeScript module, with the
// requirements a release moves.
type outsider struct {
	root, dir string
	manifest  manifest
	moves     []move
}

// outsiders finds, in the workspaces of the released packages, the packages
// that are neither TypeScript modules nor released and whose requirements
// exclude a released version. The workspace root's package.json is one of them,
// as is one in the directory of a module of another language. A package
// whose package.json tracked does not report, and every package when tracked is
// nil, is left out: the release commit cannot hold a change to an ignored file.
func outsiders(fsys fs.FS, modules []config.Module, versions map[string]string, workspaces map[string]releasedWorkspace, tracked func(string) bool) ([]outsider, error) {
	listed := map[string]bool{}
	for _, m := range modules {
		if m.Language == config.LanguageTypeScript {
			listed[path.Clean(m.Path)] = true
		}
	}
	var out []outsider
	for _, root := range slices.Sorted(maps.Keys(workspaces)) {
		w := workspaces[root]
		if w.manager == managerPNPM {
			continue
		}
		dirs, err := workspacePackages(fsys, root)
		if err != nil {
			return nil, err
		}
		for _, dir := range append([]string{root}, dirs...) {
			if _, released := versions[dir]; released || listed[dir] || tracked == nil || !tracked(path.Join(dir, manifestName)) {
				continue
			}
			pkg, err := readManifest(fsys, dir)
			if err != nil {
				return nil, err
			}
			if moves := w.moves(pkg, false); len(moves) > 0 {
				out = append(out, outsider{root: root, dir: dir, manifest: pkg, moves: moves})
			}
		}
	}
	return out, nil
}

// ExcludedRequires lists the requirements that [session.Pin] moves in the
// packages that are no TypeScript modules: those of npm and yarn workspaces that
// exclude the version a TypeScript module of the same workspace releases as. It
// lists too, as installed, those that the release leaves in a package-lock.json
// on a version they exclude, as [unmetByNPM] finds them.
func (Loader) ExcludedRequires(fsys fs.FS, modules []config.Module, released map[string]string, tracked func(string) bool) ([]language.ExcludedRequire, error) {
	s := &session{fsys: fsys, modules: modules, tracked: tracked, renames: map[rename]bool{}}
	for _, m := range modules {
		if v, ok := released[m.Path]; ok && m.Language == config.LanguageTypeScript {
			s.units = append(s.units, language.Unit{Dir: m.Path, Version: v})
		}
	}
	// The stages return the files the release changes and write none.
	if _, err := s.Pin(fsys); err != nil {
		return nil, err
	}
	var out []language.ExcludedRequire
	for r := range s.renames {
		if !slices.ContainsFunc(s.units, func(u language.Unit) bool { return u.Dir == r.dir }) {
			out = append(out, language.ExcludedRequire{Dir: r.dir, Requires: r.requires, Version: r.old})
		}
	}
	locks, err := s.Seal(s.units, nil)
	if err != nil {
		return nil, err
	}
	for _, c := range locks {
		if path.Base(c.File) != npmLockName {
			continue
		}
		root := path.Dir(c.File)
		for _, u := range unmetByNPM(c.Before, c.After) {
			out = append(out, language.ExcludedRequire{Dir: path.Join(root, u.key), Requires: path.Join(root, u.dir), Version: u.spec, Installed: true})
		}
	}
	slices.SortFunc(out, func(a, b language.ExcludedRequire) int {
		return cmp.Or(cmp.Compare(a.Dir, b.Dir), cmp.Compare(a.Requires, b.Requires), cmp.Compare(a.Version, b.Version))
	})
	return slices.Compact(out), nil
}

// edits returns the edits of the manifest of the package in dir that make
// moves, and remembers them for [session.Seal].
func (s *session) edits(root, dir string, moves []move) []edit {
	var out []edit
	for _, m := range moves {
		out = append(out, edit{at: m.dep.val, text: quote(m.spec)})
		s.renames[rename{root: root, dir: dir, name: m.dep.name, requires: m.requires, old: m.dep.spec, new: m.spec}] = true
	}
	return out
}

// Pin sets the version of every releasing package to its planned version and
// moves every requirement of a releasing package on a releasing package of its
// workspace to hold that package's planned version. A package of the workspace
// that is no TypeScript module has only its requirements that exclude such a
// version moved. Only those values are edited, so every other byte of the manifests
// stays.
func (s *session) Pin(staged fs.FS) ([]language.Change, error) {
	versions := map[string]string{}
	for _, u := range s.units {
		versions[u.Dir] = planned(u)
	}
	workspaces, packages, err := releasedWorkspaces(staged, versions)
	if err != nil {
		return nil, err
	}
	var out []language.Change
	change := func(dir string, data []byte, edits []edit) {
		if len(edits) > 0 {
			out = append(out, language.Change{File: path.Join(dir, manifestName), Before: data, After: apply(data, edits)})
		}
	}
	for _, u := range s.units {
		p := packages[u.Dir]
		data := p.manifest.data
		edits := s.edits(p.root, u.Dir, workspaces[p.root].moves(p.manifest, true))
		if v, ok := lookup(p.manifest.top, "version"); ok {
			if cur, ok := stringValue(data, v.val); ok && cur != planned(u) {
				edits = append(edits, stringEdit(v.val, planned(u)))
			}
		}
		change(u.Dir, data, edits)
	}
	others, err := outsiders(staged, s.modules, versions, workspaces, s.tracked)
	if err != nil {
		return nil, err
	}
	for _, o := range others {
		change(o.dir, o.manifest.data, s.edits(o.root, o.dir, o.moves))
	}
	return out, nil
}
