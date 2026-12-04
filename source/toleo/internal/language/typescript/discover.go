package typescript

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// Discover lists the directories of the packages of the workspace whose root
// is the root of fsys, sorted. The packages are the directories holding a
// package.json that match the globs of the root's workspaces, or of the
// packages of its pnpm-workspace.yaml. It lists none when the root declares no
// workspace.
func Discover(fsys fs.FS) ([]string, error) {
	return workspacePackages(fsys, ".")
}

// workspaceGlobs returns the package globs the workspace at root declares.
func workspaceGlobs(fsys fs.FS, root string) ([]string, error) {
	if data, err := fs.ReadFile(fsys, path.Join(root, pnpmWorkspaceName)); err == nil {
		var w struct {
			Packages []string `yaml:"packages"`
		}
		if err := yaml.Unmarshal(data, &w); err != nil {
			return nil, fmt.Errorf("%s: %w", path.Join(root, pnpmWorkspaceName), err)
		}
		return w.Packages, nil
	}
	data, err := fs.ReadFile(fsys, path.Join(root, manifestName))
	if err != nil {
		return nil, nil
	}
	var m struct {
		Workspaces json.RawMessage `json:"workspaces"`
	}
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("%s: %w", path.Join(root, manifestName), err)
	}
	var list []string
	if json.Unmarshal(m.Workspaces, &list) == nil {
		return list, nil
	}
	var object struct {
		Packages []string `json:"packages"`
	}
	if json.Unmarshal(m.Workspaces, &object) != nil {
		return nil, nil
	}
	return object.Packages, nil
}

// workspacePackages returns the directories, relative to the repository root,
// of the packages of the workspace at root.
func workspacePackages(fsys fs.FS, root string) ([]string, error) {
	globs, err := workspaceGlobs(fsys, root)
	if err != nil || len(globs) == 0 {
		return nil, err
	}
	var include, exclude [][]string
	for _, g := range globs {
		negated := strings.HasPrefix(g, "!")
		g = strings.Trim(strings.TrimPrefix(g, "!"), "/")
		g = strings.TrimPrefix(g, "./")
		segs := strings.Split(g, "/")
		if negated {
			exclude = append(exclude, segs)
		} else {
			include = append(include, segs)
		}
	}
	// WalkDir visits the directories in lexical order.
	var out []string
	err = fs.WalkDir(fsys, root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			return nil
		}
		if p != root && (d.Name() == "node_modules" || strings.HasPrefix(d.Name(), ".")) {
			return fs.SkipDir
		}
		if p == root {
			return nil
		}
		if _, err := fs.Stat(fsys, path.Join(p, manifestName)); err != nil {
			return nil
		}
		rel := strings.Split(relativeTo(root, p), "/")
		if slices.ContainsFunc(include, func(g []string) bool { return matchSegments(g, rel) }) &&
			!slices.ContainsFunc(exclude, func(g []string) bool { return matchSegments(g, rel) }) {
			out = append(out, p)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// matchSegments reports whether the path segments name match the glob
// segments pattern, where "**" matches any number of segments.
func matchSegments(pattern, name []string) bool {
	if len(pattern) == 0 {
		return len(name) == 0
	}
	if pattern[0] == "**" {
		for i := 0; i <= len(name); i++ {
			if matchSegments(pattern[1:], name[i:]) {
				return true
			}
		}
		return false
	}
	if len(name) == 0 {
		return false
	}
	ok, _ := path.Match(pattern[0], name[0])
	return ok && matchSegments(pattern[1:], name[1:])
}

// packageNames returns the names of the packages of the workspace at root.
func packageNames(fsys fs.FS, root string) ([]string, error) {
	dirs, err := workspacePackages(fsys, root)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, d := range dirs {
		pkg, err := readManifest(fsys, d)
		if err != nil {
			return nil, err
		}
		if name, ok := pkg.str("name"); ok && name != "" {
			out = append(out, name)
		}
	}
	return out, nil
}
