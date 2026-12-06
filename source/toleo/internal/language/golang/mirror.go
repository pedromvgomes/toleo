package golang

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing/fstest"

	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/git"
	"github.com/pedromvgomes/toleo/internal/gosum"
	"github.com/pedromvgomes/toleo/internal/language"
	"github.com/pedromvgomes/toleo/internal/output"
	"github.com/pedromvgomes/toleo/internal/planfile"
	"github.com/pedromvgomes/toleo/internal/workspace"
)

// The codes of the errors "toleo go mirror export" returns.
const (
	// CodeUsage is a command line export cannot act on: a missing flag, an
	// --out that is not an empty directory, or a module that is not a Go
	// module of the workspace resolved from a registry, or sits at the root.
	CodeUsage = language.CodeUsage
	// CodeGit is a git query that fails.
	CodeGit = language.CodeGit
	// CodePlan is a release plan that is missing, does not parse or does not
	// agree with the configuration and workspace at the release commit.
	CodePlan = "plan"
	// CodeDrift is a module whose files at the release commit are not the ones
	// the plan hashed: its tree differs from the plan's, or the archive
	// converts its go.mod.
	CodeDrift = "drift"
)

// Export is the data of "toleo go mirror export" in its JSON envelope.
type Export struct {
	// Path is the module directory, relative to the repository root.
	Path string `json:"path"`
	// Module is the module path.
	Module string `json:"module"`
	// Version is the planned version, empty when Released is false.
	Version string `json:"version"`
	// Commit is the release commit: the last commit that touched the plan.
	Commit string `json:"commit"`
	// Out is the directory the files are written to.
	Out string `json:"out"`
	// Released is true when the plan releases the module. Nothing is written
	// when it is false.
	Released bool `json:"released"`
	// DryRun is true when nothing was written.
	DryRun bool `json:"dry_run"`
	// Sum is the h1: hash of the module zip, the hash of the
	// "<module> <version>" go.sum line. It is empty when Released is false.
	Sum string `json:"sum"`
	// GoModSum is the h1: hash of go.mod as git stores it, the hash of the
	// "<module> <version>/go.mod" go.sum line. It is empty when Released is
	// false.
	GoModSum string `json:"gomod_sum"`
}

// exportOptions configure [export].
type exportOptions struct {
	// Dir is any directory of the repository; git archives in it.
	Dir string
	// Module is the module directory, relative to the repository root. It is
	// cleaned and may carry a leading "./" or a trailing "/".
	Module string
	// Out is the directory the files are written to, which is empty or does
	// not exist.
	Out string
	// Commit is the release commit, a revision. When empty, the release commit
	// is the last commit reachable from HEAD that touched the plan.
	Commit string
	// Effects writes the files, or in a dry run reports the write.
	Effects output.Effects
}

// export writes into o.Out the files of the module zip of the planned release
// of the module in o.Module, and returns the go.sum hashes of the version.
//
// The release commit is o.Commit when it is given, else the last commit
// reachable from HEAD that touched the plan; neither HEAD nor a branch has to
// be it, since a mirror is pushed after the release is tagged. Only o.Commit
// reaches a release a later one has overwritten in the plan, as a ship step
// retried after another release merged needs. Everything is read from git at that commit: the plan,
// the configuration, the workspace, and the module's files, archived with git
// as the go command archives them. The module directory's tree there must be
// the tree the plan recorded, whether or not the version is tagged yet, and
// the archived go.mod must be the blob git stores: the go.mod hash is of the
// blob, and a mirror without the repository's .gitattributes reproduces only
// the archived bytes.
//
// The zip is unpacked into o.Out without its "<module>@<version>/" prefix
// and without file modes. A write that fails part way removes every file and
// directory export created. A module the plan does not release is no error:
// nothing is written and Released is false, unless o.Commit names the release
// commit: a plan that does not release the module there is a [CodePlan] error,
// since the caller asked for that release.
func export(g git.Git, run git.Runner, o exportOptions) (Export, error) {
	if o.Module == "" || o.Out == "" {
		return Export{}, &output.Error{Code: CodeUsage, Message: "--module and --out are both required"}
	}
	dir := path.Clean(strings.TrimPrefix(filepath.ToSlash(o.Module), "./"))
	if dir == "." {
		return Export{}, &output.Error{Code: CodeUsage, Message: "--module names the repository root: a module at the root holds the release plan, " +
			"so its tree never matches the one the plan records"}
	}
	if err := emptyOut(o.Out); err != nil {
		return Export{}, err
	}
	commit, f, ws, err := releasePlan(g, o.Commit)
	if err != nil {
		return Export{}, err
	}
	m := ws.Module(dir)
	switch {
	case m == nil:
		return Export{}, &output.Error{Code: CodeUsage, Message: fmt.Sprintf("--module names %s, which is not a module of the workspace", o.Module)}
	case m.Language() != config.LanguageGo:
		return Export{}, &output.Error{Code: CodeUsage, Message: fmt.Sprintf("%s is a %s module: only a Go module has a mirror", m.Dir, m.Language())}
	case distribution(m.Unit("")) != config.DistributionRegistry:
		return Export{}, &output.Error{Code: CodeUsage, Message: fmt.Sprintf(
			"%s is distributed as %s: only a module the go command resolves has a mirror", m.Dir, distribution(m.Unit("")))}
	}
	_, dry := o.Effects.(*output.DryRun)
	rep := Export{Path: m.Dir, Module: m.Name, Commit: commit, Out: o.Out, DryRun: dry}
	i := slices.IndexFunc(f.Releases, func(r planfile.Release) bool { return r.Path == m.Dir })
	if i < 0 {
		if o.Commit != "" {
			return Export{}, &output.Error{Code: CodePlan, Message: fmt.Sprintf("%s at %s does not release %s", planfile.FileName, commit, m.Dir)}
		}
		return rep, nil
	}
	r := f.Releases[i]
	rep.Version, rep.Released = r.Version, true

	tree, err := g.TreeHash(commit, m.Dir)
	if err != nil {
		return Export{}, &output.Error{Code: CodeGit, Message: fmt.Sprintf("read the tree of %s at %s: %v", m.Dir, commit, err)}
	}
	if tree != r.Tree {
		return Export{}, &output.Error{Code: CodeDrift, Message: fmt.Sprintf(
			"%s has tree %s at the release commit %s, the plan recorded %s", m.Dir, tree, commit, r.Tree)}
	}
	zipData, e, err := moduleZip(g, run, o.Dir, commit, m.Unit(r.Version))
	if err != nil {
		return Export{}, err
	}
	rep.Sum, rep.GoModSum = e.ZipHash, e.ModHash
	prefix := r.Module + "@" + r.Version + "/"
	err = o.Effects.Do(fmt.Sprintf("write the files of %s@%s to %s", r.Module, r.Version, o.Out), func() error {
		return unpack(zipData, prefix, o.Out)
	})
	if err != nil {
		return Export{}, err
	}
	return rep, nil
}

// emptyOut refuses an out that exists and is not an empty directory.
func emptyOut(out string) error {
	entries, err := os.ReadDir(out)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil
	case err != nil:
		return &output.Error{Code: CodeUsage, Message: fmt.Sprintf("--out %s is not a directory export can write to: %v", out, err)}
	case len(entries) > 0:
		return &output.Error{Code: CodeUsage, Message: fmt.Sprintf("--out %s is not empty", out)}
	}
	return nil
}

// releasePlan returns the release commit, the plan it holds, and the
// workspace at it, the plan checked against the workspace. The release commit
// is the last commit that touched the plan at HEAD, or at commit when it is
// not empty; commit must itself be that commit, so a later commit that leaves
// the plan alone, and changes a file the module zip takes from outside the
// module, is refused. It is returned as a full revision.
func releasePlan(g git.Git, commit string) (string, planfile.File, *workspace.Workspace, error) {
	rev := "HEAD"
	if commit != "" {
		resolved, err := g.ResolveRev(commit)
		if err != nil {
			return "", planfile.File{}, nil, &output.Error{Code: CodeGit, Message: fmt.Sprintf("resolve --commit %s: %v", commit, err)}
		}
		rev = resolved
	}
	files, err := g.ListTree(rev, path.Dir(planfile.FileName))
	if err != nil {
		return "", planfile.File{}, nil, &output.Error{Code: CodeGit, Message: fmt.Sprintf("look for %s at %s: %v", planfile.FileName, rev, err)}
	}
	if !slices.Contains(files, planfile.FileName) {
		return "", planfile.File{}, nil, &output.Error{Code: CodePlan, Message: fmt.Sprintf("%s has no %s: there is no release to export", rev, planfile.FileName)}
	}
	last, err := g.LastCommitTouching(planfile.FileName, rev)
	var shallow *git.ShallowError
	if commit != "" && errors.As(err, &shallow) {
		return "", planfile.File{}, nil, &output.Error{Code: CodeGit, Message: fmt.Sprintf(
			"the history that shows whether --commit %s changed the plan is cut off by a shallow checkout: fetch more history, at least one commit behind the release commit", commit)}
	}
	if err != nil {
		return "", planfile.File{}, nil, &output.Error{Code: CodeGit, Message: fmt.Sprintf("find the release commit: %v", err)}
	}
	if commit != "" && last != rev {
		return "", planfile.File{}, nil, &output.Error{Code: CodePlan, Message: fmt.Sprintf(
			"--commit %s is not a release commit: the plan was last changed at %s", commit, last)}
	}
	commit = last
	read := func(name string) ([]byte, error) {
		data, err := g.ShowFile(commit, name)
		if err != nil {
			return nil, &output.Error{Code: CodeGit, Message: fmt.Sprintf("read %s at %s: %v", name, commit, err)}
		}
		return data, nil
	}
	data, err := read(planfile.FileName)
	if err != nil {
		return "", planfile.File{}, nil, err
	}
	f, err := planfile.Read(fstest.MapFS{planfile.FileName: {Data: data}})
	if err != nil {
		return "", planfile.File{}, nil, &output.Error{Code: CodePlan, Message: fmt.Sprintf("%v at %s", err, commit)}
	}
	if data, err = read(config.FileName); err != nil {
		return "", planfile.File{}, nil, err
	}
	cfg, err := config.Parse(data)
	if err != nil {
		return "", planfile.File{}, nil, &output.Error{Code: CodePlan, Message: fmt.Sprintf("%s at the release commit %s: %v", config.FileName, commit, err)}
	}
	ws, err := workspace.Load(git.FS(g, commit), cfg)
	if err == nil {
		err = planfile.Validate(f, ws)
	}
	if err != nil {
		return "", planfile.File{}, nil, &output.Error{Code: CodePlan, Message: fmt.Sprintf("%s at %s: %v", planfile.FileName, commit, err)}
	}
	return commit, f, ws, nil
}

// moduleZip returns the module zip of u at commit, archived with git run in
// dir, and its go.sum hashes. It refuses with [CodeDrift] a go.mod the
// archive does not hold as git stores it.
func moduleZip(g git.Git, run git.Runner, dir, commit string, u language.Unit) ([]byte, gosum.Entry, error) {
	scratch, err := os.MkdirTemp("", "toleo-mirror-")
	if err != nil {
		return nil, gosum.Entry{}, fmt.Errorf("create a scratch directory: %w", err)
	}
	defer func() { _ = os.RemoveAll(scratch) }()
	name := path.Join(u.Dir, "go.mod")
	goMod, err := g.ShowFile(commit, name)
	if err != nil {
		return nil, gosum.Entry{}, &output.Error{Code: CodeGit, Message: fmt.Sprintf("read %s at %s: %v", name, commit, err)}
	}
	tree, err := gosum.ArchiveWithRunner(run, dir, commit, u.Dir)
	if err != nil {
		return nil, gosum.Entry{}, &output.Error{Code: CodeGit, Message: fmt.Sprintf("archive %s at %s: %v", u.Dir, commit, err)}
	}
	if archived, _ := fs.ReadFile(tree, name); !bytes.Equal(archived, goMod) {
		return nil, gosum.Entry{}, &output.Error{Code: CodeDrift, Message: fmt.Sprintf(
			"git archive converts %s at %s, by the attributes of .gitattributes: its hash is of the file git stores, "+
				"which a mirror without those attributes cannot reproduce", name, commit)}
	}
	var license []byte
	if _, err := fs.Stat(tree, path.Join(u.Dir, "LICENSE")); err != nil {
		if license, err = rootLicenseAt(g, commit); err != nil {
			return nil, gosum.Entry{}, err
		}
	}
	var zipData []byte
	e, err := moduleHashes(tree, goMod, license, u, func(name string, data []byte) (string, error) {
		zipData = data
		p := filepath.Join(scratch, name)
		return p, os.WriteFile(p, data, 0o600)
	})
	if err != nil {
		return nil, gosum.Entry{}, fmt.Errorf("build the module zip of %s@%s: %w", u.Name, u.Version, err)
	}
	return zipData, e, nil
}

// unpack writes every file of the zip in data, named with prefix, into out
// without the prefix, creating out when it does not exist. An entry that is
// not under prefix, or whose name would leave out, is refused. When any write
// fails, everything unpack created is removed: out is left empty, or not
// there when unpack created it.
func unpack(data []byte, prefix, out string) (err error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return fmt.Errorf("read the module zip: %w", err)
	}
	top := ""
	for p := out; p != filepath.Dir(p); p = filepath.Dir(p) {
		if _, err := os.Lstat(p); err == nil {
			break
		}
		top = p
	}
	defer func() {
		if err != nil {
			clean(out, top)
		}
	}()
	// #nosec G301 -- the mirror's files are committed and read by everyone.
	if err := os.MkdirAll(out, 0o755); err != nil {
		return fmt.Errorf("create %s: %w", out, err)
	}
	for _, zf := range zr.File {
		rel, ok := strings.CutPrefix(zf.Name, prefix)
		if !ok || !filepath.IsLocal(filepath.FromSlash(rel)) {
			return fmt.Errorf("the module zip holds %s, which is not a file under %s", zf.Name, out)
		}
		if err := unpackFile(zf, filepath.Join(out, filepath.FromSlash(rel))); err != nil {
			return fmt.Errorf("write %s: %w", rel, err)
		}
	}
	return nil
}

// unpackFile writes the content of zf to name, a file that must not exist,
// creating its directories.
func unpackFile(zf *zip.File, name string) error {
	rc, err := zf.Open()
	if err != nil {
		return err
	}
	data, err := io.ReadAll(rc)
	_ = rc.Close()
	if err != nil {
		return err
	}
	// #nosec G301 -- the mirror's files are committed and read by everyone.
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		return err
	}
	// #nosec G302 G304 -- name is under --out, and the mirror's files are read by everyone.
	f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	return errors.Join(err, f.Close())
}

// clean removes what unpack created: top, the outermost directory it
// created, or every entry of out when out existed.
func clean(out, top string) {
	if top != "" {
		_ = os.RemoveAll(top)
		return
	}
	entries, _ := os.ReadDir(out)
	for _, e := range entries {
		_ = os.RemoveAll(filepath.Join(out, e.Name()))
	}
}
