package typescript

import (
	"bytes"
	"cmp"
	"fmt"
	"io/fs"
	"path"
	"slices"

	"github.com/pedromvgomes/toleo/internal/language"
)

// sealUnit is a releasing package as its lockfile names it: its directory
// relative to the workspace root, its name and its planned version.
type sealUnit struct {
	dir, name, version string
}

// sealInput is what a lockfile editor changes: the releasing packages of one
// workspace and the specifiers the release moved, with directories relative
// to the workspace root.
type sealInput struct {
	units   []sealUnit
	renames []rename
}

// lockEditor returns the content of a lockfile with the entries of the
// workspace's own packages moved to in's versions and specifiers.
type lockEditor func(lock []byte, in sealInput) ([]byte, error)

// Seal edits the lockfile of every workspace the release touches so that
// the manager's frozen install accepts the pinned manifests. It runs once,
// when the first level holding a TypeScript package is sealed, and returns no
// change after that. The entries of workspace packages change, in their
// versions and the specifiers of their requirements on one another, and the
// entry of a registry copy of a sibling goes from an npm or yarn lockfile when
// the requirement that resolved to it moves, from a berry one with what only the
// copy needed. [Loader.ExcludedRequires] lists the installed packages that an npm
// lockfile then leaves on a version they exclude. No package manager runs and
// nothing is fetched.
func (s *session) Seal(level []language.Unit, _ language.Tree) ([]language.Change, error) {
	if s.sealed || len(supported(level)) == 0 {
		return nil, nil
	}
	s.sealed = true
	type workspace struct {
		root, manager string
		in            sealInput
	}
	byRoot := map[string]*workspace{}
	var roots []string
	for _, u := range s.units {
		root, err := workspaceRoot(s.fsys, u.Dir)
		if err != nil {
			return nil, fmt.Errorf("release %s: %w", u.Dir, err)
		}
		w, ok := byRoot[root]
		if !ok {
			manager, err := managerOf(s.fsys, root)
			if err != nil {
				return nil, fmt.Errorf("release %s: %w", u.Dir, err)
			}
			w = &workspace{root: root, manager: manager}
			byRoot[root] = w
			roots = append(roots, root)
		}
		w.in.units = append(w.in.units, sealUnit{dir: relativeTo(root, u.Dir), name: u.Name, version: planned(u)})
	}
	for r := range s.renames {
		r.dir = relativeTo(r.root, r.dir)
		byRoot[r.root].in.renames = append(byRoot[r.root].in.renames, r)
	}
	slices.Sort(roots)
	var out []language.Change
	for _, root := range roots {
		w := byRoot[root]
		slices.SortFunc(w.in.renames, func(a, b rename) int {
			return cmp.Or(cmp.Compare(a.dir, b.dir), cmp.Compare(a.name, b.name), cmp.Compare(a.old, b.old))
		})
		file := path.Join(root, lockName(w.manager))
		before, err := fs.ReadFile(s.fsys, file)
		if err != nil {
			return nil, err
		}
		after, err := editors[w.manager](before, w.in)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", file, err)
		}
		if !bytes.Equal(before, after) {
			out = append(out, language.Change{File: file, Before: before, After: after})
		}
	}
	return out, nil
}

// editors are the lockfile editors by manager.
var editors = map[string]lockEditor{
	managerNPM:       sealNPM,
	managerPNPM:      sealPNPM,
	managerYarn1:     sealYarn1,
	managerYarnBerry: sealBerry,
}
