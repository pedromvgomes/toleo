package golang

import (
	"cmp"
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/mod/module"

	"github.com/pedromvgomes/toleo/internal/git"
	"github.com/pedromvgomes/toleo/internal/gosum"
	"github.com/pedromvgomes/toleo/internal/language"
	"github.com/pedromvgomes/toleo/internal/output"
)

const (
	// DefaultGOPROXY is the GOPROXY the planned versions are placed in front
	// of when the environment sets none, the go command's own default.
	DefaultGOPROXY = "https://proxy.golang.org,direct"
	// RunnerTempVar names the temporary directory of a GitHub Actions runner.
	RunnerTempVar = "RUNNER_TEMP"
	// proxyDirName is the proxy directory under RUNNER_TEMP, and the prefix of
	// a temporary one.
	proxyDirName = "toleo-proxy"
)

// Resolve returns the environment a Go build runs in so that it resolves the
// planned versions as their consumers will: GOWORK=off, which leaves any
// go.work unused, and, when a planned version is resolved from a registry,
// GOFLAGS, GOPROXY and GONOSUMDB, with a file-based module proxy seeded with
// those versions. A module distributed as assets is not resolved by the go
// command, so no version of it is served.
//
// The planned versions are built from HEAD: the zip from its tree as git
// archives it, the .mod from its go.mod blob and the .info time from its
// commit time. The proxy directory is req.Dir, else $RUNNER_TEMP/toleo-proxy,
// else a new temporary directory.
func (Stages) Resolve(req language.ResolveRequest) ([]language.EnvVar, error) {
	vars := []language.EnvVar{{Key: "GOWORK", Value: "off"}}
	units := resolvable(req.Units)
	if len(units) == 0 {
		return vars, nil
	}
	g := git.NewWithRunner(req.Root, req.Deps.Run)
	head, err := g.ResolveRev("HEAD")
	if err != nil {
		return nil, err
	}
	planned, err := plannedVersions(g, req.Root, req.Deps.Run, head, units)
	if err != nil {
		return nil, err
	}
	var mods, names []string
	served := make([]language.Served, len(planned))
	for i, p := range planned {
		files, err := proxyFiles(p.Path, p.Version)
		if err != nil {
			return nil, fmt.Errorf("proxy files of %s@%s: %w", p.Path, p.Version, err)
		}
		served[i] = language.Served{Name: p.Path, Version: p.Version, Dir: p.Dir, Files: files}
		mods = append(mods, p.Path)
		names = append(names, p.Path+"@"+p.Version)
	}

	getenv := req.Getenv
	target, err := proxyDir(req.Deps, req.Dir, req.Root, getenv(RunnerTempVar))
	if err != nil {
		return nil, err
	}
	dir := target.dir
	if strings.ContainsAny(dir, ",|") {
		return nil, &output.Error{Code: language.CodeUsage, Message: fmt.Sprintf("proxy directory %s: a comma or a pipe cannot appear in a GOPROXY entry", dir)}
	}
	created := false
	if err := req.Effects.Do("create "+dir, func() error {
		dir, err = target.create()
		created = err == nil
		return err
	}); err != nil {
		return nil, fmt.Errorf("create proxy directory: %w", err)
	}
	err = req.Effects.Do(fmt.Sprintf("seed %s with %s", dir, strings.Join(names, ", ")), func() error {
		tree, err := gosum.ArchiveWithRunner(req.Deps.Run, req.Root, head)
		if err != nil {
			return err
		}
		return gosum.SeedProxy(dir, planned, tree)
	})
	if err != nil {
		return nil, err
	}
	for _, s := range served {
		req.Serve(s, dir)
	}

	slices.Sort(mods)
	vars = append(vars, language.EnvVar{Key: "GOFLAGS", Value: "-mod=mod"})
	if created || req.Dir != "" || getenv(RunnerTempVar) != "" {
		vars = append(vars, language.EnvVar{Key: "GOPROXY", Value: fileURL(dir) + "," + cmp.Or(getenv("GOPROXY"), DefaultGOPROXY)})
	}
	return append(vars, language.EnvVar{Key: "GONOSUMDB", Value: strings.Join(slices.Compact(mods), ",")}), nil
}

// plannedVersions returns the planned versions of units as the commit head of
// the repository g at root holds them.
func plannedVersions(g git.Git, root string, run git.Runner, head string, units []language.Unit) ([]gosum.Planned, error) {
	out, err := run(root, "show", "-s", "--format=%ct", "--end-of-options", head)
	if err != nil {
		return nil, fmt.Errorf("commit time of %s: %w", head, err)
	}
	secs, err := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64)
	if err != nil {
		return nil, fmt.Errorf("commit time of %s: %w", head, err)
	}
	at := time.Unix(secs, 0).UTC()
	planned := make([]gosum.Planned, len(units))
	for i, u := range units {
		goMod, err := g.ShowFile(head, path.Join(u.Dir, "go.mod"))
		if err != nil {
			return nil, err
		}
		planned[i] = gosum.Planned{Path: u.Name, Version: u.Version, Dir: u.Dir, Time: at, GoMod: goMod}
	}
	return planned, nil
}

// proxyTarget is the proxy directory and the function that creates it,
// returning the directory it created.
type proxyTarget struct {
	dir    string
	create func() (string, error)
}

// proxyDir returns the proxy directory. It is flag when that is set, resolved
// against workDir, then <runnerTemp>/toleo-proxy when runnerTemp is set, and
// otherwise a new temporary directory, reported before its creation by its
// pattern.
func proxyDir(d language.ResolveDeps, flag, workDir, runnerTemp string) (proxyTarget, error) {
	var dir string
	switch {
	case flag != "":
		dir = flag
		if !filepath.IsAbs(dir) {
			var err error
			if dir, err = d.Abs(filepath.Join(workDir, dir)); err != nil {
				return proxyTarget{}, fmt.Errorf("proxy directory %s: %w", flag, err)
			}
		}
	case runnerTemp != "":
		dir = filepath.Join(runnerTemp, proxyDirName)
	default:
		return proxyTarget{
			dir:    filepath.Join(d.TempDir(), proxyDirName+"-*"),
			create: func() (string, error) { return d.MkdirTemp("", proxyDirName+"-") },
		}, nil
	}
	return proxyTarget{dir: dir, create: func() (string, error) { return dir, d.MkdirAll(dir, 0o750) }}, nil
}

// proxyFiles returns the files a file-based module proxy serves the module
// path at version from, relative to the proxy directory, in the order
// [gosum.SeedProxy] writes them.
func proxyFiles(path, version string) ([]string, error) {
	escPath, err := module.EscapePath(path)
	if err != nil {
		return nil, err
	}
	escVersion, err := module.EscapeVersion(version)
	if err != nil {
		return nil, err
	}
	at := escPath + "/@v/"
	return []string{at + escVersion + ".info", at + escVersion + ".mod", at + escVersion + ".zip", at + "list"}, nil
}

// fileURL returns the file URL of the absolute directory dir, as GOPROXY takes
// it. A Windows path such as C:\proxy gains the slash that roots it in the URL.
func fileURL(dir string) string {
	p := filepath.ToSlash(dir)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return "file://" + p
}
