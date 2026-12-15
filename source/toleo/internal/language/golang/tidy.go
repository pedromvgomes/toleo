package golang

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/pedromvgomes/toleo/internal/gosum"
	"github.com/pedromvgomes/toleo/internal/guard"
	"github.com/pedromvgomes/toleo/internal/language"
	"github.com/pedromvgomes/toleo/internal/output"
	"github.com/pedromvgomes/toleo/internal/workspace"
)

const (
	// CodeTidy is the code of the error of a releasing module that go mod tidy
	// cannot tidy: the go command fails, or the module requires a module
	// distributed as assets, which the go command cannot resolve.
	CodeTidy = "tidy"
	// tidyTimeout bounds one run of go mod tidy.
	tidyTimeout = 5 * time.Minute
	// tidyDirPattern names the temporary directory the modules are tidied in.
	tidyDirPattern = "toleo-tidy-"
	// The directories under the temporary one that hold the copied modules and
	// the module cache. The temporary directory is also the file proxy, whose
	// entries are escaped module paths: their first element holds a dot, so
	// neither name can be one.
	tidyTree  = "tree"
	tidyCache = "modcache"
)

// tidy runs go mod tidy in every releasing unit the go command resolves, level
// by level, and returns pinned with go.mod and go.sum as tidy leaves them.
// Each unit is copied from staged with pinned applied into a temporary
// directory, so tidy sees the pinned requires and nothing is written to the
// working tree. A unit resolves the planned versions of the lower levels from
// a file proxy seeded with them as tidied, and every other module from the
// GOPROXY of the environment. A change that ends where it began is dropped.
//
// Only the files the release commit holds are copied, so an untracked or
// ignored file that imports a package cannot make tidy keep a require that a
// clean checkout of the release does not need.
func (s *session) tidy(staged fs.FS, ws *workspace.Workspace, pinned []language.Change) (_ []language.Change, err error) {
	units := resolvable(s.units)
	if len(units) == 0 {
		return pinned, nil
	}
	assets := guard.Unpinned(*ws)
	mods := make([]string, len(units))
	planned := make(map[string]string, len(units))
	for i, u := range units {
		m := ws.Module(u.Dir)
		if m == nil {
			return nil, fmt.Errorf("tidy %s: not a workspace module", u.Dir)
		}
		for _, r := range m.Requires {
			if assets[r.Path] {
				return nil, &output.Error{Code: CodeTidy, Message: fmt.Sprintf(
					"%s (%s) requires %s, which is distributed as assets: the go command cannot resolve it, so %s cannot be tidied",
					u.Dir, u.Name, r.Path, u.Dir)}
			}
		}
		mods[i] = u.Name
		planned[u.Name] = u.Version
	}

	if untidyable(ws, units) {
		return pinned, nil
	}

	work, err := os.MkdirTemp(s.tempDir, tidyDirPattern)
	if err != nil {
		return nil, fmt.Errorf("tidy: %w", err)
	}
	defer func() { err = errors.Join(err, removeAll(work)) }()
	if err := checkProxyDir(work); err != nil {
		return nil, err
	}
	env := []string{"GOWORK=off", "GOMODCACHE=" + filepath.Join(work, tidyCache)}
	vars, err := proxyEnv(work, "-mod=mod -modcacherw", mods, s.getenv)
	if err != nil {
		return nil, err
	}
	cache := userCacheProxy(s.getenv)
	for _, v := range vars {
		if seeded, rest, ok := strings.Cut(v.Value, ","); v.Key == "GOPROXY" && ok && cache != "" {
			v.Value = seeded + "," + fileURL(cache) + "," + rest
		}
		env = append(env, v.Key+"="+v.Value)
	}

	tree := filepath.Join(work, tidyTree)
	changes := slices.Clone(pinned)
	var below []gosum.Planned
	for len(units) > 0 {
		n := 1
		for n < len(units) && units[n].Level == units[0].Level {
			n++
		}
		if err := gosum.SeedProxy(work, below, os.DirFS(tree)); err != nil {
			return nil, err
		}
		below = nil
		for _, u := range units[:n] {
			p, err := s.tidyUnit(staged, tree, u, env, planned, &changes)
			if err != nil {
				return nil, err
			}
			below = append(below, p)
		}
		units = units[n:]
	}
	return slices.DeleteFunc(changes, func(c language.Change) bool { return bytes.Equal(c.Before, c.After) }), nil
}

// userCacheProxy returns the download directory of the user's module cache
// (GOMODCACHE, else the first GOPATH entry's pkg/mod, else ~/go/pkg/mod), which
// tidy reads as a proxy so a third-party module is not downloaded again. It
// returns "" when the directory does not exist or cannot appear in a GOPROXY
// entry. The cache is only read: the go command writes to the private one.
func userCacheProxy(getenv func(string) string) string {
	mod := getenv("GOMODCACHE")
	if mod == "" {
		if gopath, _, _ := strings.Cut(getenv("GOPATH"), string(filepath.ListSeparator)); gopath != "" {
			mod = filepath.Join(gopath, "pkg", "mod")
		} else if home, err := os.UserHomeDir(); err == nil {
			mod = filepath.Join(home, "go", "pkg", "mod")
		}
	}
	if mod == "" {
		return ""
	}
	dir := filepath.Join(mod, "cache", "download")
	if info, err := os.Stat(dir); err != nil || !info.IsDir() || checkProxyDir(dir) != nil {
		return ""
	}
	return dir
}

// untidyable reports whether a unit's go.mod carries a replace directive or a
// local path, which the go command cannot resolve from the tidy copy. Such a
// module is left untidied, so the guardrails report it instead.
func untidyable(ws *workspace.Workspace, units []language.Unit) bool {
	releasing := make(map[string]string, len(units))
	for _, u := range units {
		releasing[u.Dir] = u.Version
	}
	for _, v := range guard.Check(*ws, releasing, nil) {
		if v.ID == guard.ReplaceDirective || v.ID == guard.LocalPath {
			return true
		}
	}
	return false
}

// removeAll removes dir and everything under it. A directory the go command
// leaves read-only, such as one of a downloaded toolchain in the module cache,
// cannot be emptied, so each is made writable first; a failure to do so
// surfaces as the removal's own.
func removeAll(dir string) error {
	_ = filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && d.IsDir() {
			_ = os.Chmod(p, 0o700)
		}
		return nil
	})
	return os.RemoveAll(dir)
}

// tidyUnit copies u into tree, runs go mod tidy in it with env, records the
// go.mod and go.sum it leaves in changes and returns u's planned version as
// the proxy serves it to the units above. planned maps each releasing module
// path to its planned version.
func (s *session) tidyUnit(staged fs.FS, tree string, u language.Unit, env []string, planned map[string]string, changes *[]language.Change) (gosum.Planned, error) {
	goMod, goSum := path.Join(u.Dir, "go.mod"), path.Join(u.Dir, "go.sum")
	before, err := copyModule(staged, s.files, *changes, u.Dir, tree, goMod, goSum)
	if err != nil {
		return gosum.Planned{}, fmt.Errorf("tidy %s: %w", u.Dir, err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), tidyTimeout)
	out, err := s.run(ctx, language.Cmd{Dir: filepath.Join(tree, filepath.FromSlash(u.Dir)), Args: []string{"mod", "tidy"}, Env: env})
	cancel()
	if err != nil {
		msg := fmt.Sprintf("go mod tidy in %s failed, so nothing is written: %v", u.Dir, err)
		if out := bytes.TrimSpace(out); len(out) > 0 {
			msg += "\n" + string(out)
		}
		return gosum.Planned{}, &output.Error{Code: CodeTidy, Message: msg}
	}

	mod, err := os.ReadFile(filepath.Join(tree, filepath.FromSlash(goMod)))
	if err != nil {
		return gosum.Planned{}, fmt.Errorf("tidy %s: %w", u.Dir, err)
	}
	*changes = record(*changes, goMod, before[goMod], mod)
	sum, err := os.ReadFile(filepath.Join(tree, filepath.FromSlash(goSum)))
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return gosum.Planned{}, fmt.Errorf("tidy %s: %w", u.Dir, err)
	default:
		if err := checkAddedSums(u, before[goSum], sum, planned); err != nil {
			return gosum.Planned{}, err
		}
		*changes = record(*changes, goSum, before[goSum], sum)
	}
	return gosum.Planned{Path: u.Name, Version: u.Version, Dir: u.Dir, Time: time.Unix(0, 0).UTC(), GoMod: mod}, nil
}

// checkAddedSums refuses a go.sum line tidy adds to u's go.sum for a version
// of a releasing module other than its planned one. The releasing module paths
// are in GONOSUMDB, so the go command checks such a line against neither the
// checksum database nor the base go.sum: only the planned versions, which the
// file proxy serves from the release itself, need no such check. A line the
// base go.sum already holds is one the go command verified the download
// against.
func checkAddedSums(u language.Unit, before, after []byte, planned map[string]string) error {
	had := map[string]bool{}
	for _, line := range strings.Split(string(before), "\n") {
		had[strings.TrimSpace(line)] = true
	}
	for _, line := range strings.Split(string(after), "\n") {
		line = strings.TrimSpace(line)
		f := strings.Fields(line)
		if had[line] || len(f) < 2 {
			continue
		}
		want, ok := planned[f[0]]
		if !ok || strings.TrimSuffix(f[1], "/go.mod") == want {
			continue
		}
		return &output.Error{Code: CodeTidy, Message: fmt.Sprintf(
			"go mod tidy in %s adds %q to its go.sum, a version of the releasing module %s other than its planned %s, which nothing checks against the checksum database, so nothing is written",
			u.Dir, line, f[0], want)}
	}
	return nil
}

// copyModule writes the regular files of the module at dir in staged, with
// changes applied, under tree at the same paths. With files set, only the files
// it lists under dir and those changes write are copied. A nested module and
// the repository's .git are left out. It returns the content it copied of each
// of keep that it found.
func copyModule(staged fs.FS, files func(string) ([]string, error), changes []language.Change, dir, tree string, keep ...string) (map[string][]byte, error) {
	var listed map[string]bool
	if files != nil {
		names, err := files(dir)
		if err != nil {
			return nil, err
		}
		listed = make(map[string]bool, len(names)+len(changes))
		for _, n := range names {
			listed[n] = true
		}
		for _, c := range changes {
			listed[c.File] = true
		}
	}
	copied := func(name string) bool { return listed == nil || listed[name] }
	kept := map[string][]byte{}
	err := fs.WalkDir(staged, dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p != dir && (d.Name() == ".git" || copied(path.Join(p, "go.mod")) && isFile(staged, path.Join(p, "go.mod"))) {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || !copied(p) {
			return nil
		}
		data, err := contentOf(staged, changes, p)
		if err != nil {
			return err
		}
		if slices.Contains(keep, p) {
			kept[p] = data
		}
		dst := filepath.Join(tree, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(dst), 0o750); err != nil {
			return err
		}
		return os.WriteFile(dst, data, 0o600)
	})
	return kept, err
}

// contentOf returns the content of name in staged with changes applied.
func contentOf(staged fs.FS, changes []language.Change, name string) ([]byte, error) {
	for _, c := range changes {
		if c.File == name {
			return c.After, nil
		}
	}
	return fs.ReadFile(staged, name)
}

// isFile reports whether name is a file of fsys.
func isFile(fsys fs.FS, name string) bool {
	info, err := fs.Stat(fsys, name)
	return err == nil && !info.IsDir()
}

// record sets the content changes write to file to after, adding a change
// from before when file has none.
func record(changes []language.Change, file string, before, after []byte) []language.Change {
	for i := range changes {
		if changes[i].File == file {
			changes[i].After = after
			return changes
		}
	}
	return append(changes, language.Change{File: file, Before: before, After: after})
}
