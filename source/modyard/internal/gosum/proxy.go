package gosum

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/mod/module"
	"golang.org/x/mod/semver"
)

// Planned is a module release that has no tag yet: the module's path and the version it is
// to get, Dir, its slash-separated directory in the tree ("." for the repository root),
// and Time, the commit time recorded in the version's .info.
type Planned struct {
	Path, Version, Dir string
	Time               time.Time
}

// SeedProxy lays out dir as a file-based module proxy serving every release, for
// GOPROXY=file://<dir>. fsys is the repository tree at the commit, as Archive returns it.
//
// A release is four files under "<escaped module path>/@v/": "<version>.zip", built by
// ModuleZip, "<version>.mod", the go.mod at the release's Dir, "<version>.info", holding
// the version and Time in UTC, and "list", which gains the version and keeps every version
// it already holds, one per line in semver order and without duplicates. Seeding the same
// releases twice leaves the same bytes. Each file is written only once the release's go.mod
// and zip have been read, so a release that fails to build leaves nothing of its own behind.
// "list" is written last: a version is named in it only once its other three files exist.
func SeedProxy(dir string, releases []Planned, fsys fs.FS) error {
	for _, r := range releases {
		if err := seedRelease(dir, r, fsys); err != nil {
			return fmt.Errorf("seed proxy with %s@%s: %w", r.Path, r.Version, err)
		}
	}
	return nil
}

func seedRelease(dir string, r Planned, fsys fs.FS) error {
	escPath, err := module.EscapePath(r.Path)
	if err != nil {
		return err
	}
	escVersion, err := module.EscapeVersion(r.Version)
	if err != nil {
		return err
	}
	goMod, err := fs.ReadFile(fsys, path.Join(r.Dir, "go.mod"))
	if err != nil {
		return err
	}
	var zipData bytes.Buffer
	if err := ModuleZip(fsys, r.Dir, r.Path, r.Version, &zipData); err != nil {
		return err
	}
	versions := filepath.Join(dir, filepath.FromSlash(escPath), "@v")
	if err := os.MkdirAll(versions, 0o750); err != nil {
		return err
	}
	list, err := mergeList(filepath.Join(versions, "list"), r.Version)
	if err != nil {
		return err
	}
	info := fmt.Sprintf("{\"Version\":%q,\"Time\":%q}", r.Version, r.Time.UTC().Format(time.RFC3339))
	for _, f := range []struct {
		name string
		data []byte
	}{
		{escVersion + ".info", []byte(info)},
		{escVersion + ".mod", goMod},
		{escVersion + ".zip", zipData.Bytes()},
		{"list", list},
	} {
		if err := os.WriteFile(filepath.Join(versions, f.name), f.data, 0o600); err != nil {
			return err
		}
	}
	return nil
}

// mergeList returns the content of the version list at listPath with version added: the
// versions in semver order, one per line, each once. A list that does not exist is empty.
func mergeList(listPath, version string) ([]byte, error) {
	existing, err := os.ReadFile(listPath)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	seen := map[string]bool{version: true}
	versions := []string{version}
	for _, v := range strings.Fields(string(existing)) {
		if !seen[v] {
			seen[v] = true
			versions = append(versions, v)
		}
	}
	semver.Sort(versions)
	return []byte(strings.Join(versions, "\n") + "\n"), nil
}
