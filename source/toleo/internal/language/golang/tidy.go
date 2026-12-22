package golang

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/gosum"
	"github.com/pedromvgomes/toleo/internal/guard"
	"github.com/pedromvgomes/toleo/internal/language"
	"github.com/pedromvgomes/toleo/internal/output"
	"github.com/pedromvgomes/toleo/internal/workspace"
	"golang.org/x/mod/modfile"
	"golang.org/x/mod/module"
)

const (
	// CodeTidy is the code of the error of a releasing module that go mod tidy
	// cannot tidy: the go command fails, or the module requires a module
	// distributed as assets, which the go command cannot resolve.
	CodeTidy = "tidy"
	// tidyPassTimeout bounds every go mod tidy run of one release together: the
	// first unit downloads the graph cold into the private GOMODCACHE, and the
	// later units reuse it.
	tidyPassTimeout = 20 * time.Minute
	// tidyDirPattern names the temporary directory the modules are tidied in.
	tidyDirPattern = "toleo-tidy-"
	// The directories under the temporary one that hold the copied modules and
	// the module cache. The temporary directory is also the file proxy, whose
	// entries are escaped module paths: their first element holds a dot, so
	// neither name can be one.
	tidyTree  = "tree"
	tidyCache = "modcache"
	// defaultGOSUMDB is the checksum database the go command uses when GOSUMDB
	// names none.
	defaultGOSUMDB = "sum.golang.org"
)

var (
	// urlWithHost matches a URL that has a host, which it captures. A GOPROXY, and
	// the URL GOSUMDB names, can carry a token in its userinfo, path or query, and
	// the go command repeats them in its diagnostics. The match ends before the punctuation that follows
	// a URL in a sentence, such as the colon in front of a status.
	urlWithHost = regexp.MustCompile(`(://)(?:[^/\s"?#]*@)?([^/\s"?#@]*[^/\s"?#@:,)])(?:[^\s"]*[^\s":,)])?`)
	// urlScheme matches the scheme a URL starts with.
	urlScheme = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*://`)
)

// tidy runs go mod tidy in every releasing unit, whether distributed through a
// registry or as assets, level by level, and returns pinned with go.mod and
// go.sum as tidy leaves them. Each unit is copied from staged with pinned
// applied into a temporary directory, so tidy sees the pinned requires and
// nothing is written to the working tree. A unit resolves the planned versions
// of the registry units of the lower levels from a file proxy seeded with them
// as tidied, and every other module from the GOPROXY of the environment. The go
// command resolves no unit distributed as assets, so none is served by the
// proxy, exempted from the checksum database or refused for a GONOPROXY or
// GOPRIVATE pattern. A change that ends where it began is dropped.
//
// Only the files the release commit holds are copied, so an untracked or
// ignored file that imports a package cannot make tidy keep a require that a
// clean checkout of the release does not need.
func (s *session) tidy(staged fs.FS, ws *workspace.Workspace, pinned []language.Change) (_ []language.Change, err error) {
	units := s.units
	assets := guard.Unpinned(*ws)
	for _, u := range units {
		m := ws.Module(u.Dir)
		if m == nil {
			return nil, fmt.Errorf("tidy %s: not a workspace module", u.Dir)
		}
		for _, r := range m.Requires {
			if assets[r.Path] {
				return nil, assetsRequired(u, r.Path)
			}
		}
	}

	if untidyable(ws, units) {
		return pinned, nil
	}

	if err := checkGOPROXY(s.getenv("GOPROXY")); err != nil {
		return nil, err
	}
	work, err := os.MkdirTemp(s.tempDir, tidyDirPattern)
	if err != nil {
		return nil, fmt.Errorf("tidy: %w", err)
	}
	defer func() { err = errors.Join(err, removeAll(work)) }()
	if err := checkProxyDir(work); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), tidyPassTimeout)
	defer cancel()
	gosumdb := s.getenv("GOSUMDB")
	if gosumdb == "" {
		// The go command reads a variable that is unset or empty in the environment
		// from the file go env -w writes, so that value is resolved, checked and
		// passed. When go env fails the default is passed, never an unchecked value.
		// GOTOOLCHAIN=local keeps go env from downloading a toolchain.
		if out, err := s.run(ctx, language.Cmd{Dir: work, Args: []string{"env", "GOSUMDB"}, Env: []string{"GOWORK=off", "GOTOOLCHAIN=local"}}); err == nil {
			gosumdb = strings.TrimSpace(string(out))
		}
	}
	gosumdb = cmp.Or(gosumdb, defaultGOSUMDB)
	if err := checkGOSUMDB(gosumdb); err != nil {
		return nil, err
	}
	var mods []string
	planned := map[string]string{}
	for _, u := range resolvable(units) {
		mods = append(mods, u.Name)
	}
	env := []string{"GOWORK=off", "GOMODCACHE=" + filepath.Join(work, tidyCache), "GOSUMDB=" + gosumdb}
	vars, err := proxyEnv(work, "-mod=mod -modcacherw", mods, s.getenv)
	if err != nil {
		return nil, err
	}
	for _, v := range vars {
		env = append(env, v.Key+"="+v.Value)
	}

	tree := filepath.Join(work, tidyTree)
	changes := slices.Clone(pinned)
	releasing := strings.Join(mods, ",")
	var below []gosum.Planned
	for len(units) > 0 {
		n := 1
		for n < len(units) && units[n].Level == units[0].Level {
			n++
		}
		if err := gosum.SeedProxy(work, below, os.DirFS(tree)); err != nil {
			return nil, err
		}
		for _, p := range below {
			planned[p.Path] = p.Version
		}
		below = nil
		for _, u := range units[:n] {
			p, err := s.tidyUnit(ctx, staged, tree, u, env, planned, assets, releasing, &changes)
			if err != nil {
				return nil, err
			}
			if distribution(u) == config.DistributionRegistry {
				below = append(below, p)
			}
		}
		units = units[n:]
	}
	return slices.DeleteFunc(changes, func(c language.Change) bool { return bytes.Equal(c.Before, c.After) }), nil
}

// checkGOPROXY refuses a GOPROXY entry that is not redactable, read as the go
// command reads it: one with a dot, colon or slash that is neither a URL nor an
// absolute path is an https URL. The go command quotes an entry that is not
// redactable as it is, credentials included, as it does the URL of GOSUMDB. The error names the entry by its position alone, since the entry and
// the parse error both hold the credentials.
func checkGOPROXY(goproxy string) error {
	for i, entry := range strings.Split(strings.ReplaceAll(goproxy, "|", ","), ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" || entry == "direct" || entry == "off" {
			continue
		}
		if strings.ContainsAny(entry, ".:/") && !strings.Contains(entry, ":/") {
			entry = "https://" + entry
		}
		if !redactable(entry) {
			return &output.Error{Code: language.CodeUsage, Message: fmt.Sprintf(
				"GOPROXY entry %d is not a valid URL with a scheme and a host: percent-encode any / ? # or @ in its credentials or path", i+1)}
		}
	}
	return nil
}

// checkGOSUMDB refuses a GOSUMDB whose URL, its second field, is not
// redactable. The first field is a verifier key, whose base64 may hold a /, and
// is not a URL. The error holds neither the value nor the parse error, since
// both hold the credentials.
func checkGOSUMDB(gosumdb string) error {
	if f := strings.Fields(gosumdb); len(f) > 1 && !redactable(f[1]) {
		return &output.Error{Code: language.CodeUsage, Message: "the URL in GOSUMDB is not a valid URL with a scheme and a host: percent-encode any / ? # or @ in its credentials or path"}
	}
	return nil
}

// redactable reports whether s is a URL with a scheme:// prefix and a host, or
// a file URL, that holds no @ past its host, as one with an unescaped delimiter
// in its credentials does. urlWithHost cannot tell the credentials of any other
// value from its host.
func redactable(s string) bool {
	u, err := url.Parse(s)
	scheme := urlScheme.FindString(s)
	if err != nil || scheme == "" || u.Hostname() == "" && u.Scheme != "file" {
		return false
	}
	rest := s[len(scheme):]
	end := strings.IndexAny(rest, "/?#")
	return end < 0 || !strings.Contains(rest[end:], "@")
}

// assetsRequired is the error of u requiring the module at path, which is
// distributed as assets.
func assetsRequired(u language.Unit, path string) error {
	return &output.Error{Code: CodeTidy, Message: fmt.Sprintf(
		"%s (%s) requires %s, which is distributed as assets: the go command cannot resolve it, so %s cannot be tidied",
		u.Dir, u.Name, path, u.Dir)}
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
// cannot be emptied, so each gains the owner's permissions first, through a
// root that keeps a symbolic link from reaching outside dir; a failure to do
// so surfaces as the removal's own.
func removeAll(dir string) error {
	if root, err := os.OpenRoot(dir); err == nil {
		_ = fs.WalkDir(root.FS(), ".", func(p string, d fs.DirEntry, err error) error {
			if err == nil && d.IsDir() {
				if info, err := d.Info(); err == nil {
					_ = root.Chmod(p, info.Mode().Perm()|0o700)
				}
			}
			return nil
		})
		_ = root.Close()
	}
	return os.RemoveAll(dir)
}

// tidyUnit copies u into tree, runs go mod tidy in it with env, records the
// go.mod and go.sum it leaves in changes and returns u's planned version as
// a file proxy serves it. planned maps the path of each releasing module the
// proxy serves to the planned version it serves, assets holds the paths of the modules
// distributed as assets, which the tidied go.mod must not require, and releasing
// is the GONOSUMDB pattern list naming the planned ones.
//
// The copied go.sum has no line of a planned version. The base of a release
// written before holds such lines with the hashes of the release commit's zips,
// which take in the repository's root LICENSE, while the file proxy's zips do
// not, so the go command would report a checksum mismatch.
func (s *session) tidyUnit(ctx context.Context, staged fs.FS, tree string, u language.Unit, env []string, planned map[string]string, assets map[string]bool, releasing string, changes *[]language.Change) (gosum.Planned, error) {
	goMod, goSum := path.Join(u.Dir, "go.mod"), path.Join(u.Dir, "go.sum")
	before, err := copyModule(staged, s.files, *changes, u.Dir, tree, goMod, goSum)
	if sum, ok := before[goSum]; err == nil && ok {
		err = os.WriteFile(filepath.Join(tree, filepath.FromSlash(goSum)), withoutPlanned(sum, planned), 0o600)
	}
	if err != nil {
		return gosum.Planned{}, fmt.Errorf("tidy %s: %w", u.Dir, err)
	}

	out, err := s.run(ctx, language.Cmd{Dir: filepath.Join(tree, filepath.FromSlash(u.Dir)), Args: []string{"mod", "tidy"}, Env: env})
	if err != nil {
		msg := fmt.Sprintf("go mod tidy in %s failed, so nothing is written: %v", u.Dir, err)
		if out := bytes.TrimSpace(out); len(out) > 0 {
			msg += "\n" + string(out)
		}
		if diag := string(out) + err.Error(); strings.Contains(diag, "checksum mismatch") && strings.Contains(diag, "checksum database") {
			msg += "\nA released version whose files differ from the checksum database cannot be fixed in place: when that module is part of this workspace, release it again with --force, together with every module that requires it; a module outside it needs a version its publisher has fixed"
		}
		return gosum.Planned{}, &output.Error{Code: CodeTidy, Message: urlWithHost.ReplaceAllString(msg, "${1}${2}/[redacted]")}
	}

	tidied := os.DirFS(tree)
	mod, err := fs.ReadFile(tidied, goMod)
	if err != nil {
		return gosum.Planned{}, fmt.Errorf("tidy %s: %w", u.Dir, err)
	}
	parsed, err := modfile.Parse(goMod, mod, nil)
	if err != nil {
		return gosum.Planned{}, fmt.Errorf("tidy %s: %w", u.Dir, err)
	}
	for _, r := range parsed.Require {
		if assets[r.Mod.Path] {
			return gosum.Planned{}, assetsRequired(u, r.Mod.Path)
		}
	}
	*changes = record(*changes, goMod, before[goMod], mod)
	sum, err := fs.ReadFile(tidied, goSum)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return gosum.Planned{}, fmt.Errorf("tidy %s: %w", u.Dir, err)
	default:
		if err := checkAddedSums(u, before[goSum], sum, planned, releasing); err != nil {
			return gosum.Planned{}, err
		}
		*changes = record(*changes, goSum, before[goSum], sum)
		if !bytes.Equal(withoutPlanned(sum, planned), sum) {
			s.sums[u.Dir] = sum
		}
	}
	return gosum.Planned{Path: u.Name, Version: u.Version, Dir: u.Dir, Time: time.Unix(0, 0).UTC(), GoMod: mod}, nil
}

// withoutPlanned returns sum without the lines, of a module zip or a go.mod, that
// name a module of planned at its planned version. Every other line is kept byte
// for byte.
func withoutPlanned(sum []byte, planned map[string]string) []byte {
	lines := slices.DeleteFunc(strings.Split(string(sum), "\n"), func(line string) bool {
		f := strings.Fields(line)
		if len(f) < 2 {
			return false
		}
		version, ok := planned[f[0]]
		return ok && strings.TrimSuffix(f[1], "/go.mod") == version
	})
	return []byte(strings.Join(lines, "\n"))
}

// checkAddedSums refuses a go.sum line tidy adds to u's go.sum for a version
// of a releasing module other than its planned one, or for any module under a
// releasing module's path. releasing is the pattern list GONOSUMDB holds, and
// the go command matches it by path prefix, so it checks such a line against
// neither the checksum database nor the base go.sum: only the versions in
// planned, which the file proxy serves from the release itself, need no such
// check. A releasing module outside planned is not ordered below u, so any
// version of it comes from elsewhere. A line the base go.sum already holds is one the go command verified
// the download against.
func checkAddedSums(u language.Unit, before, after []byte, planned map[string]string, releasing string) error {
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
		if !ok {
			if !module.MatchPrefixPatterns(releasing, f[0]) {
				continue
			}
			if slices.Contains(strings.Split(releasing, ","), f[0]) {
				return &output.Error{Code: CodeTidy, Message: fmt.Sprintf(
					"go mod tidy in %s adds %q to its go.sum: %s imports the releasing module %s, which its go.mod did not require, so it was not ordered below %s and its planned version was not served; add the require to the go.mod of %s on the base branch and release again",
					u.Dir, line, u.Dir, f[0], u.Dir, u.Dir)}
			}
			return &output.Error{Code: CodeTidy, Message: fmt.Sprintf(
				"go mod tidy in %s adds %q to its go.sum: %s sits under the path of a releasing module, so the checksum database is not consulted for it and nothing is written; release %s as well, or commit that go.sum line, verified against the checksum database, to its go.sum on the base branch first",
				u.Dir, line, f[0], f[0])}
		}
		if strings.TrimSuffix(f[1], "/go.mod") == want {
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
// it lists under dir and those changes write are copied, and a directory that
// holds none of them, such as an ignored node_modules, is not read. A nested
// module and the repository's .git are left out. It returns the content it copied of each
// of keep that it found.
func copyModule(staged fs.FS, files func(string) ([]string, error), changes []language.Change, dir, tree string, keep ...string) (map[string][]byte, error) {
	// dirs holds every directory above a listed file.
	var listed, dirs map[string]bool
	if files != nil {
		names, err := files(dir)
		if err != nil {
			return nil, err
		}
		listed = make(map[string]bool, len(names))
		for _, n := range names {
			listed[n] = true
		}
		for _, c := range changes {
			listed[c.File] = true
		}
		dirs = map[string]bool{}
		for n := range listed {
			for d := path.Dir(n); !dirs[d]; d = path.Dir(d) {
				dirs[d] = true
			}
		}
	}
	copied := func(name string) bool { return listed == nil || listed[name] }
	kept := map[string][]byte{}
	err := fs.WalkDir(staged, dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p != dir && (listed != nil && !dirs[p] || d.Name() == ".git" || copied(path.Join(p, "go.mod")) && isFile(staged, path.Join(p, "go.mod"))) {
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
