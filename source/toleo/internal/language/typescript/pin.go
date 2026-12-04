package typescript

import (
	"io/fs"
	"path"
	"strings"

	"github.com/pedromvgomes/toleo/internal/language"
)

// Prepare starts the preparation of one release of the TypeScript packages
// among req.Units. A package whose distribution TypeScript does not support is
// left out.
func (Stages) Prepare(req language.PrepareRequest) (language.Session, error) {
	return &session{fsys: req.FS, units: supported(req.Units), renames: map[rename]bool{}}, nil
}

// rename is one specifier a release moves: the requirement of the package in
// dir on the package name, from the specifier old to new.
type rename struct {
	dir, name, old, new string
}

// session is one release of TypeScript packages. It remembers the specifiers
// it pinned, which the lockfile still holds as they were.
type session struct {
	fsys    fs.FS
	units   []language.Unit
	renames map[rename]bool
	sealed  bool
}

// planned returns the version a unit releases as, without its leading v.
func planned(u language.Unit) string {
	return strings.TrimPrefix(u.Version, "v")
}

// pinSpecifier returns spec moved to version, keeping the ^, ~ or = in front
// of it. A specifier that is not one version, such as workspace:^, file:, link:,
// * or a range, is returned as it is.
func pinSpecifier(spec, version string) string {
	m := pinnable.FindStringSubmatch(spec)
	if m == nil {
		return spec
	}
	return m[1] + version
}

// Pin sets the version of every releasing package to its planned version and
// every requirement of a releasing package on another releasing package to
// that package's planned version, editing only those values so that every
// other byte of the manifests stays.
func (s *session) Pin(staged fs.FS) ([]language.Change, error) {
	versions := map[string]string{}
	for _, u := range s.units {
		versions[u.Name] = planned(u)
	}
	var out []language.Change
	for _, u := range s.units {
		file := path.Join(u.Dir, manifestName)
		data, err := fs.ReadFile(staged, file)
		if err != nil {
			return nil, err
		}
		pkg, err := parseManifest(data)
		if err != nil {
			return nil, err
		}
		var edits []edit
		if v, ok := lookup(pkg.top, "version"); ok {
			if cur, ok := stringValue(data, v.val); ok && cur != planned(u) {
				edits = append(edits, stringEdit(v.val, planned(u)))
			}
		}
		for _, d := range pkg.deps() {
			version, ok := versions[d.name]
			if !ok || d.name == u.Name {
				continue
			}
			if spec := pinSpecifier(d.spec, version); spec != d.spec {
				edits = append(edits, stringEdit(d.val, spec))
				s.renames[rename{dir: u.Dir, name: d.name, old: d.spec, new: spec}] = true
			}
		}
		if len(edits) > 0 {
			out = append(out, language.Change{File: file, Before: data, After: apply(data, edits)})
		}
	}
	return out, nil
}
