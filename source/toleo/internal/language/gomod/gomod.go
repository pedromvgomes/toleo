// Package gomod is the loader of Go modules: it reads a module's go.mod.
package gomod

import (
	"errors"
	"fmt"
	"io/fs"
	"path"
	"strconv"
	"strings"

	"golang.org/x/mod/modfile"
	"golang.org/x/mod/module"

	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/language"
)

// Loader reads Go modules.
type Loader struct{}

// Name is [config.LanguageGo].
func (Loader) Name() string { return config.LanguageGo }

// Distributions is the Go row of [config.Distributions].
func (Loader) Distributions() config.DistributionSet {
	return config.Distributions[config.LanguageGo]
}

// Load reads the go.mod in m's directory. The module's name is its module
// path; its major is the one the path admits, which is 1 for a path without a
// /vN suffix. A missing go.mod, one that does not parse and one without a
// module directive are errors.
func (l Loader) Load(fsys fs.FS, m config.Module) (language.Loaded, error) {
	file := path.Join(m.Path, "go.mod")
	data, err := fs.ReadFile(fsys, file)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return language.Loaded{}, fmt.Errorf("module %s: %s not found", m.Path, file)
		}
		return language.Loaded{}, fmt.Errorf("module %s: %w", m.Path, err)
	}
	f, err := modfile.Parse(file, data, nil)
	if err != nil {
		return language.Loaded{}, fmt.Errorf("module %s: %w", m.Path, err)
	}
	if f.Module == nil {
		return language.Loaded{}, fmt.Errorf("module %s: %s has no module directive", m.Path, file)
	}
	loaded := language.Loaded{
		Name:         f.Module.Mod.Path,
		ManifestPath: file,
		Major:        Major(f.Module.Mod.Path),
		Distribution: l.Distributions().Default,
	}
	if f.Go != nil {
		loaded.GoVersion = f.Go.Version
		loaded.Toolchain = &language.Toolchain{Name: config.LanguageGo, Version: f.Go.Version}
	}
	for _, r := range f.Require {
		loaded.Requires = append(loaded.Requires, language.Require{
			Name:     r.Mod.Path,
			Version:  r.Mod.Version,
			Exact:    true,
			Indirect: r.Indirect,
		})
	}
	for _, r := range f.Replace {
		loaded.Replaces = append(loaded.Replaces, language.Replace{
			OldPath:    r.Old.Path,
			OldVersion: r.Old.Version,
			NewPath:    r.New.Path,
			NewVersion: r.New.Version,
		})
	}
	return loaded, nil
}

// Major is the major version a module path admits under semantic import
// versioning: N when the path ends in a /vN suffix with N >= 2 (or a gopkg.in
// .vN suffix), and 1 otherwise. A path without a suffix admits both v0 and v1
// versions, which Major reports as 1. A suffix Go rejects, such as /v1 or
// /v02, counts as no suffix.
func Major(modulePath string) int {
	_, pathMajor, ok := module.SplitPathVersion(modulePath)
	if !ok || pathMajor == "" {
		return 1
	}
	n, err := strconv.Atoi(strings.TrimPrefix(module.PathMajorPrefix(pathMajor), "v"))
	if err != nil || n < 2 {
		return 1
	}
	return n
}
