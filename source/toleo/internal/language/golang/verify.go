package golang

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/git"
	"github.com/pedromvgomes/toleo/internal/gosum"
	"github.com/pedromvgomes/toleo/internal/language"
	"github.com/pedromvgomes/toleo/internal/output"
	"github.com/pedromvgomes/toleo/internal/workspace"
)

// verifyModule is the module path of the temporary module versions are
// downloaded in. The .invalid domain never resolves, so it names nothing a
// download could reach.
const verifyModule = "toleo.invalid/verify"

// download is the part of the JSON object `go mod download -json` prints that
// Verify reads.
type download struct {
	Error    string
	Sum      string
	GoModSum string
}

// Verify proves that every target resolved from a registry is what a consumer
// of it gets. A target of a module distributed as assets is left out before
// anything runs: the go command does not resolve it from a registry, so it is
// neither verified nor built.
//
// Each target is downloaded with `go mod download -json` from its origin
// alone (GOPROXY=direct), skipping the checksum database for it, in a
// temporary module outside any workspace and with an empty module cache, so
// nothing local stands in for the network. A version that does not resolve is
// retried after [language.InitialBackoff], doubling each time, until the
// timeout, counted from the start of the run, passes; it then fails with
// [language.CodeUnresolved]. Each download is stopped when the timeout
// passes, or after [language.MinDownload] when less is left, but never runs
// longer than the timeout; a download stopped counts as a failed attempt.
// The last attempt starts as the timeout passes, so a run that never
// resolves ends at most one download, the lesser of [language.MinDownload]
// and the timeout, after it.
//
// Once a download resolves, the hashes of the version are computed from its
// release commit as the go command computes them: the module's directory and
// the root LICENSE are archived with git in Options.Dir, the module zip is
// built from that archive, and go.mod is hashed as git stores it. A
// downloaded hash that differs from the computed one makes the target not
// match, whether or not any module depends on it; a mismatch is a release
// that differs from its commit, not one still propagating, so it is never
// retried. The downloaded hashes are also compared with the go.sum lines of
// the version in every workspace module that depends on the target, read at
// the release commit; a dependent whose go.sum has no line for the version is
// not compared, and a differing line makes the target not match. Each
// difference is described in the target's Problems.
//
// With Options.Build, once every target matches, every target that requires
// another target is built with `go build ./...` in its directory of the
// working tree, outside any workspace, from its origin alone and with a new
// empty module cache of its own; a failing build, or one still running once
// the timeout has passed since it started, fails with [language.CodeBuild].
// The working tree is what gets built, so Options.Build refuses, with
// [language.CodeUsage] and before any download, a target whose commit is not
// the HEAD of the working tree: building today's code against the dependency
// graph of an older tag would report on a release that was never made.
//
// Every go run stops when ctx is done.
func (Stages) Verify(ctx context.Context, req language.VerifyRequest) ([]language.Verified, error) {
	d, o := req.Deps, req.Options
	targets := slices.DeleteFunc(slices.Clone(req.Targets), func(t language.Target) bool {
		return distribution(t.Unit) != config.DistributionRegistry
	})
	if len(targets) == 0 {
		return nil, nil
	}
	if o.Build {
		if err := language.RequireHead(d.Git, targets); err != nil {
			return nil, err
		}
	}
	root, err := d.TempDir()
	if err != nil {
		return nil, &output.Error{Code: language.CodeVerify, Message: fmt.Sprintf("create a temporary module: %v", err)}
	}
	defer func() { _ = os.RemoveAll(root) }()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module "+verifyModule+"\n"), 0o600); err != nil {
		return nil, &output.Error{Code: language.CodeVerify, Message: fmt.Sprintf("create a temporary module: %v", err)}
	}

	timeout := cmp.Or(o.Timeout, language.DefaultTimeout)
	deadline := d.Now().Add(timeout)
	loaded := map[string]*workspace.Workspace{}
	workspaces := make([]*workspace.Workspace, len(targets))
	var out []language.Verified
	allMatch := true
	for i, t := range targets {
		ws, ok := loaded[t.Commit]
		if !ok {
			if ws, err = workspace.Load(t.FS, t.Config); err != nil {
				return nil, fmt.Errorf("load the workspace at %s: %w", t.Commit, err)
			}
			loaded[t.Commit] = ws
		}
		workspaces[i] = ws
		got, err := resolve(ctx, d, root, t, deadline, timeout)
		if err != nil {
			return nil, err
		}
		own, err := computed(d, o.Dir, root, t)
		if err != nil {
			return nil, err
		}
		problems := differs(t, own, got)
		lines, err := compare(d.Git, ws, t, got)
		if err != nil {
			return nil, err
		}
		problems = append(problems, lines...)
		out = append(out, language.Verified{
			Tag: t.Tag, Sum: got.Sum, GoModSum: got.GoModSum, Matches: len(problems) == 0, Problems: problems,
		})
		allMatch = allMatch && len(problems) == 0
	}
	if !o.Build || !allMatch {
		return out, nil
	}
	if err := build(ctx, d, targets, workspaces, o.Dir, timeout); err != nil {
		return nil, err
	}
	return out, nil
}

// resolve downloads t in the temporary module at root until it resolves or
// deadline passes. Each download runs until deadline, or for
// [language.MinDownload] when less is left, and for no longer than timeout.
func resolve(ctx context.Context, d language.VerifyDeps, root string, t language.Target, deadline time.Time, timeout time.Duration) (download, error) {
	c := language.Cmd{
		Dir:  root,
		Args: []string{"mod", "download", "-json", t.Name + "@" + t.Version},
		Env: []string{
			"GOWORK=off",
			"GOFLAGS=-mod=mod -modcacherw",
			"GOPROXY=direct",
			"GONOSUMDB=" + t.Name,
			"GOMODCACHE=" + filepath.Join(root, "cache"),
		},
	}
	wait := language.InitialBackoff
	for {
		attempt, cancel := context.WithTimeout(ctx, min(max(deadline.Sub(d.Now()), language.MinDownload), timeout))
		stdout, err := d.Run(attempt, c)
		cancel()
		if err == nil {
			var got download
			if err := json.Unmarshal(stdout, &got); err != nil || got.Sum == "" || got.GoModSum == "" {
				return download{}, &output.Error{Code: language.CodeVerify, Message: fmt.Sprintf(
					"go mod download reported no hashes for %s@%s: %s", t.Name, t.Version, strings.TrimSpace(string(stdout)))}
			}
			return got, nil
		}
		left := deadline.Sub(d.Now())
		if left <= 0 {
			return download{}, &output.Error{Code: language.CodeUnresolved, Message: fmt.Sprintf(
				"%s@%s (%s) did not resolve from its origin within %s: %s", t.Name, t.Version, t.Tag, timeout, reason(stdout, err))}
		}
		d.Sleep(min(wait, left))
		wait *= 2
	}
}

// reason is why a download failed: the error `go mod download -json` reports
// in its output, or the failure of the run when it reports none.
func reason(stdout []byte, err error) string {
	var got download
	if json.Unmarshal(stdout, &got) == nil && got.Error != "" {
		return got.Error
	}
	return err.Error()
}

// computed returns the go.sum hashes of t's version as the go command
// computes them from its release commit. The commit is archived with git in
// dir, the repository root, holding only t's directory; the root LICENSE the
// go command adds to a module that has none is read as the commit stores it,
// and the module zip is written in scratch.
func computed(d language.VerifyDeps, dir, scratch string, t language.Target) (gosum.Entry, error) {
	var paths []string
	if t.Dir != "." { // [lydite:exclude_from_mutation][paths only narrows the archive; the module zip is built from t.Dir alone, so the hashes are the same with the whole tree]
		paths = []string{t.Dir}
	}
	name := path.Join(t.Dir, "go.mod")
	goMod, err := d.Git.ShowFile(t.Commit, name)
	if err != nil {
		return gosum.Entry{}, &output.Error{Code: language.CodeGit, Message: fmt.Sprintf("read %s at %s: %v", name, t.Commit, err)}
	}
	tree, err := gosum.ArchiveWithRunner(d.RunGit, dir, t.Commit, paths...)
	if err != nil {
		return gosum.Entry{}, &output.Error{Code: language.CodeGit, Message: fmt.Sprintf("archive %s at %s: %v", t.Dir, t.Commit, err)}
	}
	var license []byte
	if t.Dir != "." {
		if _, err := fs.Stat(tree, path.Join(t.Dir, "LICENSE")); err != nil {
			if license, err = rootLicenseAt(d.Git, t.Commit); err != nil {
				return gosum.Entry{}, err
			}
		}
	}
	e, err := moduleHashes(tree, goMod, license, t.Unit, func(name string, data []byte) (string, error) {
		p := filepath.Join(scratch, name)
		return p, os.WriteFile(p, data, 0o600)
	})
	if err != nil {
		return gosum.Entry{}, &output.Error{Code: language.CodeVerify, Message: fmt.Sprintf("compute the hashes of %s@%s: %v", t.Name, t.Version, err)}
	}
	return e, nil
}

// rootLicenseAt returns the root LICENSE as commit stores it, nil when the
// commit has none.
func rootLicenseAt(g git.Git, commit string) ([]byte, error) {
	files, err := g.ListTree(commit, "LICENSE")
	if err != nil {
		return nil, &output.Error{Code: language.CodeGit, Message: fmt.Sprintf("list LICENSE at %s: %v", commit, err)}
	}
	if !slices.Contains(files, "LICENSE") {
		return nil, nil
	}
	data, err := g.ShowFile(commit, "LICENSE")
	if err != nil {
		return nil, &output.Error{Code: language.CodeGit, Message: fmt.Sprintf("read LICENSE at %s: %v", commit, err)}
	}
	return data, nil
}

// differs describes each hash of t's version the origin serves that differs
// from the one its release commit gives.
func differs(t language.Target, own gosum.Entry, got download) []string {
	var problems []string
	for _, h := range []struct{ key, want, got string }{
		{t.Version, own.ZipHash, got.Sum},
		{t.Version + "/go.mod", own.ModHash, got.GoModSum},
	} {
		if h.got != h.want {
			problems = append(problems, fmt.Sprintf("%s %s: the release commit %s gives %s, the origin serves %s", t.Name, h.key, t.Commit, h.want, h.got))
		}
	}
	return problems
}

// compare describes every go.sum line of t's version in a workspace dependent
// of t at its release commit whose hash differs from got.
func compare(g git.Git, ws *workspace.Workspace, t language.Target, got download) ([]string, error) {
	var problems []string
	for _, dep := range ws.Dependents(ws.Module(t.Dir)) {
		name := path.Join(dep.Dir, "go.sum")
		data, err := g.ShowFile(t.Commit, name)
		if err != nil {
			return nil, &output.Error{Code: language.CodeGit, Message: fmt.Sprintf("read %s at %s: %v", name, t.Commit, err)}
		}
		for _, line := range strings.Split(string(data), "\n") {
			f := strings.Fields(line)
			if len(f) != 3 || f[0] != t.Name {
				continue
			}
			want := ""
			switch f[1] {
			case t.Version:
				want = got.Sum
			case t.Version + "/go.mod":
				want = got.GoModSum
			default:
				continue
			}
			if f[2] != want {
				problems = append(problems, fmt.Sprintf("%s %s: %s has %s, the origin serves %s", t.Name, f[1], name, f[2], want))
			}
		}
	}
	return problems, nil
}

// build builds every target that requires another target, each with a new
// empty module cache and stopped once timeout has passed since it started.
// workspaces holds the workspace of each target at its commit.
func build(ctx context.Context, d language.VerifyDeps, targets []language.Target, workspaces []*workspace.Workspace, dir string, timeout time.Duration) error {
	released := map[string]bool{}
	var modules []string
	for _, t := range targets {
		released[t.Name] = true
		modules = append(modules, t.Name)
	}
	slices.Sort(modules)
	modules = slices.Compact(modules)
	isReleased := func(m *workspace.Module) bool { return released[m.Name] }
	for i, t := range targets {
		ws := workspaces[i]
		if !slices.ContainsFunc(ws.Dependencies(ws.Module(t.Dir)), isReleased) {
			continue
		}
		if err := buildOne(ctx, d, filepath.Join(dir, filepath.FromSlash(t.Dir)), t.Dir, modules, timeout); err != nil {
			return err
		}
	}
	return nil
}

// buildOne builds the module in moduleDir, the directory of the module at
// rel, from origins alone with a new empty module cache, skipping the
// checksum database for modules, and stops it once timeout has passed.
func buildOne(ctx context.Context, d language.VerifyDeps, moduleDir, rel string, modules []string, timeout time.Duration) error {
	cache, err := d.TempDir()
	if err != nil {
		return &output.Error{Code: language.CodeVerify, Message: fmt.Sprintf("create a module cache: %v", err)}
	}
	defer func() { _ = os.RemoveAll(cache) }()
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	_, err = d.Run(ctx, language.Cmd{
		Dir:  moduleDir,
		Args: []string{"build", "./..."},
		Env: []string{
			"GOWORK=off",
			"GOFLAGS=-mod=readonly -modcacherw",
			"GOPROXY=direct",
			"GONOSUMDB=" + strings.Join(modules, ","),
			"GOMODCACHE=" + cache,
		},
	})
	if err != nil {
		return &output.Error{Code: language.CodeBuild, Message: fmt.Sprintf("%s does not build against the released versions: %v", rel, err)}
	}
	return nil
}
