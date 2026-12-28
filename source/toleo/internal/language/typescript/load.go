// Package typescript is the language of the packages of an npm, pnpm or yarn
// workspace. A package is read from its package.json, its siblings' requirements on it are
// rewritten in place, and the workspace's lockfile is edited to match without
// running a package manager.
package typescript

import (
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/language"
)

// Loader reads TypeScript packages.
type Loader struct{}

// Name is [config.LanguageTypeScript].
func (Loader) Name() string { return config.LanguageTypeScript }

// Distributions is the TypeScript row of [config.Distributions].
func (Loader) Distributions() config.DistributionSet {
	return config.Distributions[config.LanguageTypeScript]
}

// A version spelled bare, such as 1.3.0 or 1.3.0-rc.1, is one version. A
// specifier that adds a ^, ~ or = in front of one keeps its form when the
// version moves.
var (
	bareVersion = regexp.MustCompile(`^\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?(?:\+[0-9A-Za-z.-]+)?$`)
	pinnable    = regexp.MustCompile(`^(\^|~|=)?(\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?(?:\+[0-9A-Za-z.-]+)?)$`)
)

// manifest is a package.json read for what toleo edits and reports.
type manifest struct {
	data []byte
	top  []member
}

// parseManifest reads the top-level entries of a package.json.
func parseManifest(data []byte) (manifest, error) {
	top, err := parse(data)
	if err != nil {
		return manifest{}, err
	}
	return manifest{data: data, top: top}, nil
}

// str returns the string value of a top-level key.
func (m manifest) str(key string) (string, bool) {
	e, ok := lookup(m.top, key)
	if !ok {
		return "", false
	}
	return stringValue(m.data, e.val)
}

// private reports whether the manifest says "private": true.
func (m manifest) private() bool {
	e, ok := lookup(m.top, "private")
	return ok && string(m.data[e.val.start:e.val.end]) == "true"
}

// dep is one entry of a dependency section.
type dep struct {
	name, spec string
	val        span
}

// deps lists the entries of every dependency section, the sections in the
// order of [dependencySections] and the entries in file order.
func (m manifest) deps() []dep {
	var out []dep
	for _, section := range dependencySections {
		e, ok := lookup(m.top, section)
		if !ok {
			continue
		}
		for _, d := range members(m.data, e.val.start) {
			if spec, ok := stringValue(m.data, d.val); ok {
				out = append(out, dep{name: d.key, spec: spec, val: d.val})
			}
		}
	}
	return out
}

// readManifest reads and parses the package.json in dir.
func readManifest(fsys fs.FS, dir string) (manifest, error) {
	file := path.Join(dir, manifestName)
	data, err := fs.ReadFile(fsys, file)
	if err != nil {
		return manifest{}, err
	}
	m, err := parseManifest(data)
	if err != nil {
		return manifest{}, fmt.Errorf("%s: %w", file, err)
	}
	return m, nil
}

// Load reads the package.json in m's directory. The package's name is its
// name, which siblings require it by, and it pins no major. The requirements
// are the entries of its dependency sections that name another package of the
// workspace, and one is exact only when its specifier is a bare version.
//
// The workspace root is the nearest ancestor with a workspaces key or a
// pnpm-workspace.yaml, and its lockfile names the package manager. A missing
// package.json, a missing name, a workspace without one lockfile of a manager
// toleo edits, and the registry distribution of a private package are errors.
func (l Loader) Load(fsys fs.FS, m config.Module) (language.Loaded, error) {
	return load(fsys, m, packageNames)
}

// Scope returns a loader for the one tree fsys that finds the sibling names
// of each workspace root once, however many of its packages are loaded. It
// must not outlive the tree's contents.
func (l Loader) Scope(fsys fs.FS) language.Loader {
	return &scoped{Loader: l, names: map[string][]string{}}
}

// scoped is a [Loader] that remembers the package names of each workspace
// root it has read.
type scoped struct {
	Loader
	names map[string][]string
}

// Load reads the package like [Loader.Load], reading its workspace's package
// names the first time a package of that workspace needs them.
func (s *scoped) Load(fsys fs.FS, m config.Module) (language.Loaded, error) {
	return load(fsys, m, func(fsys fs.FS, root string) ([]string, error) {
		if names, ok := s.names[root]; ok {
			return names, nil
		}
		names, err := packageNames(fsys, root)
		if err == nil {
			s.names[root] = names
		}
		return names, err
	})
}

// load is [Loader.Load] with the way the names of a workspace's packages are
// found given.
func load(fsys fs.FS, m config.Module, packageNames func(fs.FS, string) ([]string, error)) (language.Loaded, error) {
	pkg, err := readManifest(fsys, m.Path)
	if err != nil {
		return language.Loaded{}, fmt.Errorf("module %s: %w", m.Path, err)
	}
	name, ok := pkg.str("name")
	if !ok || name == "" {
		return language.Loaded{}, fmt.Errorf("module %s: %s has no name", m.Path, path.Join(m.Path, manifestName))
	}
	root, err := workspaceRoot(fsys, m.Path)
	if err != nil {
		return language.Loaded{}, fmt.Errorf("module %s: %w", m.Path, err)
	}
	if _, err := managerOf(fsys, root); err != nil {
		return language.Loaded{}, fmt.Errorf("module %s: %w", m.Path, err)
	}
	distribution := config.DistributionRegistry
	if pkg.private() {
		distribution = config.DistributionTag
		if m.DistributionDeclared && m.Distribution == config.DistributionRegistry {
			return language.Loaded{}, fmt.Errorf("module %s: distribution registry is not possible for a private package", m.Path)
		}
	}
	version, _ := pkg.str("version")
	loaded := language.Loaded{
		Name:         name,
		Root:         root,
		Version:      version,
		ManifestPath: path.Join(m.Path, manifestName),
		Distribution: distribution,
	}
	deps := pkg.deps()
	if len(deps) == 0 {
		return loaded, nil
	}
	// The workspace is walked only for a package that has requirements to
	// match against its siblings.
	siblings, err := packageNames(fsys, root)
	if err != nil {
		return language.Loaded{}, fmt.Errorf("module %s: %w", m.Path, err)
	}
	for _, d := range deps {
		if d.name == name || !slices.Contains(siblings, d.name) {
			continue
		}
		r := language.Require{Name: d.name, Version: d.spec}
		if bareVersion.MatchString(d.spec) {
			r.Version, r.Exact = "v"+d.spec, true
		}
		loaded.Requires = append(loaded.Requires, r)
	}
	return loaded, nil
}

// Admits reports whether the requirement r of the package in dir holds version
// of its sibling, as [specifierAdmits] reads the specifier. pnpm links a
// sibling whatever its specifier says, so a pnpm workspace admits every
// version. A dir without a workspace root or one lockfile of a manager toleo
// edits is an error.
func (Loader) Admits(fsys fs.FS, dir string, r language.Require, version string) (bool, error) {
	manager, err := managerFor(fsys, dir)
	if err != nil {
		return false, err
	}
	return manager == managerPNPM || specifierAdmits(r.Version, version, manager), nil
}

// RequiresPrerelease reports whether the requirement r of the package in dir,
// moved to version of its sibling as [session.Pin] moves it, needs a
// pre-release by [prereleaseRequired], which Check asks too. It fails as
// [Loader.Admits] does.
func (Loader) RequiresPrerelease(fsys fs.FS, dir string, r language.Require, version string) (bool, error) {
	manager, err := managerFor(fsys, dir)
	if err != nil {
		return false, err
	}
	spec := r.Version
	if r.Exact {
		// Load reports a bare version in tag form.
		spec = strings.TrimPrefix(spec, "v")
	}
	version = strings.TrimPrefix(version, "v")
	if manager == managerPNPM {
		spec = pinSpecifier(spec, version)
	} else {
		spec = moveSpecifier(spec, version, manager)
	}
	_, needs := prereleaseRequired(spec, "v"+version)
	return needs, nil
}

// managerFor returns the package manager of the workspace the package in dir
// sits in.
func managerFor(fsys fs.FS, dir string) (string, error) {
	root, err := workspaceRoot(fsys, dir)
	if err != nil {
		return "", fmt.Errorf("module %s: %w", dir, err)
	}
	manager, err := managerOf(fsys, root)
	if err != nil {
		return "", fmt.Errorf("module %s: %w", dir, err)
	}
	return manager, nil
}

// specifierAdmits reports whether a dependency specifier holds version of the
// sibling it names in a workspace of manager. A specifier that is not a range,
// such as workspace:^, a path, a URL or a tag, names no version to exclude. Any
// other is read by npm's rules, unless it [linksAnything].
func specifierAdmits(spec, version, manager string) bool {
	if linksAnything(spec, manager) {
		return true
	}
	r, ok := parseRange(strings.TrimPrefix(spec, "workspace:"))
	return !ok || r.admits(version)
}

// linksAnything reports whether manager links a sibling to the specifier
// whatever its version, pre-releases included: workspace:* does, and so does an
// empty specifier or * except in yarn, which reads them as ranges.
func linksAnything(spec, manager string) bool {
	switch body := strings.TrimPrefix(spec, "workspace:"); body {
	case "", "*":
		return body != spec || !isYarn(manager)
	}
	return false
}
