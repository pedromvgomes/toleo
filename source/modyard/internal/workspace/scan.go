package workspace

import (
	"errors"
	"fmt"
	"io/fs"
	"path"
	"sort"
	"strings"
)

// Scan returns the directory of every go.mod in fsys, slash-separated and
// sorted, with "." for the root. It does not descend into vendor or testdata
// directories, hidden directories, or the directories listed in exclude, and
// finds modules nested inside other modules.
func Scan(fsys fs.FS, exclude []string) ([]string, error) {
	skip := map[string]bool{}
	for _, e := range exclude {
		skip[path.Clean(e)] = true
	}
	var dirs []string
	err := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p != "." && (skipName(d.Name()) || skip[p]) {
				return fs.SkipDir
			}
			return nil
		}
		if d.Name() == "go.mod" {
			dirs = append(dirs, path.Dir(p))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Strings(dirs)
	return dirs, nil
}

func skipName(name string) bool {
	return name == "vendor" || name == "testdata" || strings.HasPrefix(name, ".")
}

// BumpOn returns the modules whose release forces a patch release of m: every
// direct workspace dependency when m's bump_on is "all", otherwise the modules
// it lists, in the order listed. An entry that is not a direct dependency of m
// has no module to return and is reported by [Workspace.Validate].
func (w *Workspace) BumpOn(m *Module) []*Module {
	if m.Config.BumpOn.All {
		return w.Dependencies(m)
	}
	var out []*Module
	for _, dir := range m.Config.BumpOn.Modules {
		if dep := w.byDir[dir]; dep != nil && w.isDependency(m, dep) {
			out = append(out, dep)
		}
	}
	return out
}

func (w *Workspace) isDependency(m, dep *Module) bool {
	for _, d := range w.dependency[m] {
		if d == dep {
			return true
		}
	}
	return false
}

// Validate checks the configuration against the graph. Every bump_on entry of
// a module must be a direct workspace dependency of that module; the errors
// are reported together, naming the module and the entry.
func (w *Workspace) Validate() error {
	var errs []error
	for _, m := range w.Modules {
		for _, dir := range m.Config.BumpOn.Modules {
			dep := w.byDir[dir]
			if dep == nil || !w.isDependency(m, dep) {
				errs = append(errs, fmt.Errorf("module %s: bump_on %s is not a direct dependency of the module", m.Dir, dir))
			}
		}
	}
	return errors.Join(errs...)
}
