package publish

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"golang.org/x/mod/semver"

	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/git"
	"github.com/pedromvgomes/toleo/internal/output"
	"github.com/pedromvgomes/toleo/internal/workspace"
)

// The codes of the errors [Verify] and the verification flags return.
const (
	// CodeUsage is a command line publish cannot act on: --verify with
	// --verify-only, --tags without --verify-only, --verify-only without
	// --tags, --build without verifying, --build for a tag whose commit is not
	// HEAD, a --timeout that is not a positive duration, or a tag that names no
	// workspace module.
	CodeUsage = "usage"
	// CodeVerify is a verification that cannot run: no temporary directory,
	// or a go command that succeeds without reporting both hashes.
	CodeVerify = "verify"
	// CodeUnresolved is a released version that does not resolve from its
	// origin before the timeout.
	CodeUnresolved = "unresolved"
	// CodeMismatch is a released version whose hashes differ from a go.sum
	// line its release commit holds.
	CodeMismatch = "mismatch"
	// CodeBuild is a released dependent that does not build against the
	// released versions with a clean module cache.
	CodeBuild = "build"
)

const (
	// DefaultTimeout is how long [Verify] waits for the released versions to
	// resolve when [VerifyOptions.Timeout] is zero.
	DefaultTimeout = 5 * time.Minute
	// InitialBackoff is the wait after the first failed resolution. Each
	// further wait doubles, bounded by the time left before the timeout.
	InitialBackoff = 2 * time.Second
	// MinDownload is the least time one download is given, unless the
	// timeout itself is shorter. A download is otherwise stopped when the
	// timeout passes, and the last attempt, made as it passes, would have no
	// time to answer. No download runs longer than the timeout.
	MinDownload = 10 * time.Second
)

// verifyModule is the module path of the temporary module versions are
// downloaded in. The .invalid domain never resolves, so it names nothing a
// download could reach.
const verifyModule = "toleo.invalid/verify"

// GoCmd is one run of the go command.
type GoCmd struct {
	// Dir is the working directory of the run.
	Dir string
	// Args are the arguments after "go".
	Args []string
	// Env holds "KEY=value" entries that override toleo's own environment.
	Env []string
}

// GoRunner runs the go command and returns its standard output. A run that
// exits non-zero returns its standard output beside an error that carries
// its standard error. A run still going when ctx is done is stopped and
// fails with ctx's error.
type GoRunner func(ctx context.Context, c GoCmd) ([]byte, error)

// goWaitDelay is how long [RunGo] waits, once the go command exits or is
// killed, for the processes it started to release its output. Without it a
// child holding the output open would keep the run waiting.
const goWaitDelay = 5 * time.Second

// RunGo is the [GoRunner] of the go binary found on PATH. The binary is
// always the one PATH names "go", run without a shell, so c.Args reach it as
// arguments and never as a command line.
func RunGo(ctx context.Context, c GoCmd) ([]byte, error) {
	bin, err := exec.LookPath("go")
	if err != nil {
		return nil, err
	}
	var stdout, stderr bytes.Buffer
	cmd := new(exec.Cmd)
	cmd.Path = bin
	cmd.Args = append([]string{"go"}, c.Args...)
	cmd.Dir = c.Dir
	cmd.Env = append(os.Environ(), c.Env...)
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	cmd.WaitDelay = goWaitDelay
	// A run is not started once ctx is done, and is killed when ctx is done
	// while it runs.
	err = ctx.Err()
	if err == nil {
		err = cmd.Start()
	}
	if err == nil {
		stop := context.AfterFunc(ctx, func() { _ = cmd.Process.Kill() })
		err = cmd.Wait()
		stop()
	}
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			err = ctxErr
		}
		return stdout.Bytes(), fmt.Errorf("go %s: %w: %s", strings.Join(c.Args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return stdout.Bytes(), nil
}

// TempDir creates a new empty directory under the system's temporary
// directory.
func TempDir() (string, error) {
	return os.MkdirTemp("", "toleo-verify-")
}

// VerifyDeps are the process boundaries [Verify] reaches through.
type VerifyDeps struct {
	// Git is the repository's git. The go.sum files are read from it at each
	// target's release commit.
	Git git.Git
	// Go runs the go command.
	Go GoRunner
	// Now is the current time and Sleep waits; together they pace the
	// retries.
	Now   func() time.Time
	Sleep func(time.Duration)
	// TempDir creates a new empty directory, which Verify removes when done.
	TempDir func() (string, error)
}

// VerifyOptions configure [Verify].
type VerifyOptions struct {
	// Timeout bounds how long the run waits for the targets to resolve, how
	// long each download may run, and how long each build of Build may run;
	// [DefaultTimeout] when zero.
	Timeout time.Duration
	// Build builds every released dependent with a clean module cache once
	// every target matches.
	Build bool
	// Dir is the repository root in the working tree, where the released
	// dependents are built.
	Dir string
}

// Target is a released version to verify.
type Target struct {
	Release
	// Commit is the release commit the version's tag points to.
	Commit string
	// Workspace is the workspace at Commit.
	Workspace *workspace.Workspace
}

// Verification is what [Verify] found, and the data of
// "toleo publish --verify-only" in its JSON envelope.
type Verification struct {
	// Verified are the targets in the order they were given. It is empty,
	// never null, when there were none.
	Verified []Verified `json:"verified"`
	// OK is true when every target matches.
	OK bool `json:"ok"`
	// Error is why the verification could not finish, such as a version that
	// never resolved or a dependent that does not build. It is omitted when
	// the verification finished, matching or not.
	Error *output.ErrorBody `json:"error,omitempty"`
	// err is the error Error describes.
	err error
}

// failedVerification is the verification that err stopped: nothing verified,
// not OK, and err recorded for [Verification.Err] and the JSON data.
func failedVerification(err error) Verification {
	body := output.ErrorBody{Message: err.Error(), Code: output.CodeInternal}
	var coded *output.Error
	if errors.As(err, &coded) {
		body.Code = coded.Code
	}
	return Verification{Verified: []Verified{}, Error: &body, err: err}
}

// Verified is one released version as its origin serves it.
type Verified struct {
	Tag string `json:"tag"`
	// Sum is the hash of the module zip, the hash of a "<module> <version>"
	// go.sum line.
	Sum string `json:"sum"`
	// GoModSum is the hash of the go.mod, the hash of a
	// "<module> <version>/go.mod" go.sum line.
	GoModSum string `json:"gomod_sum"`
	// Matches is true when every go.sum line of the version in a workspace
	// dependent at the release commit holds these hashes.
	Matches bool `json:"matches"`
	// problems describe each differing go.sum line.
	problems []string
}

// download is the part of the JSON object `go mod download -json` prints that
// Verify reads.
type download struct {
	Error    string
	Sum      string
	GoModSum string
}

// Verify proves that every target is what a consumer of it gets. Each is
// downloaded with `go mod download -json` from its origin alone
// (GOPROXY=direct), skipping the checksum database for it, in a temporary
// module outside any workspace and with an empty module cache, so nothing
// local stands in for the network. A version that does not resolve is
// retried after [InitialBackoff], doubling each time, until the timeout,
// counted from the start of the run, passes; it then fails with
// [CodeUnresolved]. Each download is stopped when the timeout passes, or
// after [MinDownload] when less is left, but never runs longer than the
// timeout; a download stopped counts as a failed attempt. The last attempt
// starts as the timeout passes, so a run that never resolves ends at most
// one download, the lesser of [MinDownload] and the timeout, after it.
//
// The hashes the download reports are compared with the go.sum lines of the
// version in every workspace module that depends on the target, read at the
// target's release commit. A dependent whose go.sum has no line for the
// version is not compared. A differing hash marks the target as not matching,
// which [Verification.Err] reports.
//
// With o.Build, once every target matches, every target that requires
// another target is built with `go build ./...` in its directory of the
// working tree, outside any workspace, from its origin alone and with a new
// empty module cache of its own; a failing build, or one still running once
// the timeout has passed since it started, fails with [CodeBuild].
// The working tree is what gets built, so o.Build refuses, with [CodeUsage]
// and before any download, a target whose commit is not the HEAD of the
// working tree: building today's code against the dependency graph of an
// older tag would report on a release that was never made.
//
// A target of a module distributed as assets (see [config.Module]) is left out:
// the go command does not resolve it from a registry, so it is neither verified
// nor built, and it does not appear in [Verification.Verified].
//
// Every go run stops when ctx is done.
func Verify(ctx context.Context, d VerifyDeps, targets []Target, o VerifyOptions) (Verification, error) {
	out := Verification{Verified: []Verified{}, OK: true}
	targets = slices.DeleteFunc(slices.Clone(targets), func(t Target) bool {
		return t.Workspace.Module(t.Path).Config.Distribution == config.DistributionAssets
	})
	if len(targets) == 0 {
		return out, nil
	}
	if o.Build {
		if err := RequireHead(d.Git, targets); err != nil {
			return Verification{}, err
		}
	}
	root, err := d.TempDir()
	if err != nil {
		return Verification{}, &output.Error{Code: CodeVerify, Message: fmt.Sprintf("create a temporary module: %v", err)}
	}
	defer func() { _ = os.RemoveAll(root) }()
	if err := os.WriteFile(filepath.Join(root, "go.mod"), []byte("module "+verifyModule+"\n"), 0o600); err != nil {
		return Verification{}, &output.Error{Code: CodeVerify, Message: fmt.Sprintf("create a temporary module: %v", err)}
	}

	timeout := cmp.Or(o.Timeout, DefaultTimeout)
	deadline := d.Now().Add(timeout)
	for _, t := range targets {
		got, err := resolve(ctx, d, root, t, deadline, timeout)
		if err != nil {
			return Verification{}, err
		}
		problems, err := compare(d.Git, t, got)
		if err != nil {
			return Verification{}, err
		}
		out.Verified = append(out.Verified, Verified{
			Tag: t.Tag, Sum: got.Sum, GoModSum: got.GoModSum, Matches: len(problems) == 0, problems: problems,
		})
		out.OK = out.OK && len(problems) == 0
	}
	if !o.Build || !out.OK {
		return out, nil
	}
	if err := build(ctx, d, targets, o.Dir, timeout); err != nil {
		return Verification{}, err
	}
	return out, nil
}

// RequireHead fails with [CodeUsage] unless every target's commit is the HEAD
// commit of the working tree. Publishing with --build calls it before any
// tag is pushed, so a refusal leaves nothing released.
func RequireHead(g git.Git, targets []Target) error {
	head, err := g.ResolveRev("HEAD")
	if err != nil {
		return &output.Error{Code: CodeGit, Message: fmt.Sprintf("resolve HEAD: %v", err)}
	}
	for _, t := range targets {
		if t.Commit != head {
			return &output.Error{Code: CodeUsage, Message: fmt.Sprintf(
				"--build builds the working tree, which is at %s, not %s, the commit of %s; check out that commit or verify without --build",
				head, t.Commit, t.Tag)}
		}
	}
	return nil
}

// resolve downloads t in the temporary module at root until it resolves or
// deadline passes. Each download runs until deadline, or for [MinDownload]
// when less is left, and for no longer than timeout.
func resolve(ctx context.Context, d VerifyDeps, root string, t Target, deadline time.Time, timeout time.Duration) (download, error) {
	c := GoCmd{
		Dir:  root,
		Args: []string{"mod", "download", "-json", t.Module + "@" + t.Version},
		Env: []string{
			"GOWORK=off",
			"GOFLAGS=-mod=mod -modcacherw",
			"GOPROXY=direct",
			"GONOSUMDB=" + t.Module,
			"GOMODCACHE=" + filepath.Join(root, "cache"),
		},
	}
	wait := InitialBackoff
	for {
		attempt, cancel := context.WithTimeout(ctx, min(max(deadline.Sub(d.Now()), MinDownload), timeout))
		stdout, err := d.Go(attempt, c)
		cancel()
		if err == nil {
			var got download
			if err := json.Unmarshal(stdout, &got); err != nil || got.Sum == "" || got.GoModSum == "" {
				return download{}, &output.Error{Code: CodeVerify, Message: fmt.Sprintf(
					"go mod download reported no hashes for %s@%s: %s", t.Module, t.Version, strings.TrimSpace(string(stdout)))}
			}
			return got, nil
		}
		left := deadline.Sub(d.Now())
		if left <= 0 {
			return download{}, &output.Error{Code: CodeUnresolved, Message: fmt.Sprintf(
				"%s@%s (%s) did not resolve from its origin within %s: %s", t.Module, t.Version, t.Tag, timeout, reason(stdout, err))}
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

// compare describes every go.sum line of t's version in a workspace dependent
// of t at its release commit whose hash differs from got.
func compare(g git.Git, t Target, got download) ([]string, error) {
	var problems []string
	for _, dep := range t.Workspace.Dependents(t.Workspace.Module(t.Path)) {
		name := path.Join(dep.Dir, "go.sum")
		data, err := g.ShowFile(t.Commit, name)
		if err != nil {
			return nil, &output.Error{Code: CodeGit, Message: fmt.Sprintf("read %s at %s: %v", name, t.Commit, err)}
		}
		for _, line := range strings.Split(string(data), "\n") {
			f := strings.Fields(line)
			if len(f) != 3 || f[0] != t.Module {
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
				problems = append(problems, fmt.Sprintf("%s %s: %s has %s, the origin serves %s", t.Module, f[1], name, f[2], want))
			}
		}
	}
	return problems, nil
}

// build builds every target that requires another target, each with a new
// empty module cache and stopped once timeout has passed since it started.
func build(ctx context.Context, d VerifyDeps, targets []Target, dir string, timeout time.Duration) error {
	released := map[string]bool{}
	var modules []string
	for _, t := range targets {
		released[t.Module] = true
		modules = append(modules, t.Module)
	}
	slices.Sort(modules)
	modules = slices.Compact(modules)
	isReleased := func(m *workspace.Module) bool { return released[m.Path] }
	for _, t := range targets {
		if !slices.ContainsFunc(t.Workspace.Dependencies(t.Workspace.Module(t.Path)), isReleased) {
			continue
		}
		if err := buildOne(ctx, d, filepath.Join(dir, filepath.FromSlash(t.Path)), t.Path, modules, timeout); err != nil {
			return err
		}
	}
	return nil
}

// buildOne builds the module in moduleDir, the directory of the module at
// rel, from origins alone with a new empty module cache, skipping the
// checksum database for modules, and stops it once timeout has passed.
func buildOne(ctx context.Context, d VerifyDeps, moduleDir, rel string, modules []string, timeout time.Duration) error {
	cache, err := d.TempDir()
	if err != nil {
		return &output.Error{Code: CodeVerify, Message: fmt.Sprintf("create a module cache: %v", err)}
	}
	defer func() { _ = os.RemoveAll(cache) }()
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	_, err = d.Go(ctx, GoCmd{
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
		return &output.Error{Code: CodeBuild, Message: fmt.Sprintf("%s does not build against the released versions: %v", rel, err)}
	}
	return nil
}

// Err is the error that stopped v, else a [CodeMismatch] error naming every
// differing go.sum line, or nil when every target matches or v is nil.
func (v *Verification) Err() error {
	if v == nil {
		return nil
	}
	if v.err != nil {
		return v.err
	}
	var problems []string
	for _, r := range v.Verified {
		problems = append(problems, r.problems...)
	}
	if len(problems) == 0 {
		return nil
	}
	return &output.Error{Code: CodeMismatch, Message: "released versions differ from the go.sum lines of their release commit: " +
		strings.Join(problems, "; ")}
}

// lines writes one line per target: "verified" with its hashes, or
// "mismatch" with every differing go.sum line.
func (v *Verification) lines(b *strings.Builder) {
	for _, r := range v.Verified {
		if r.Matches {
			fmt.Fprintf(b, "verified %s: %s %s\n", r.Tag, r.Sum, r.GoModSum)
		} else {
			fmt.Fprintf(b, "mismatch %s: %s\n", r.Tag, strings.Join(r.problems, "; "))
		}
	}
}

// human prints one line per target.
func (v *Verification) human(w io.Writer) error {
	var b strings.Builder
	v.lines(&b)
	_, err := io.WriteString(w, b.String())
	return err
}

// targetsOf returns the target of every tag, at the commit the tag points
// to.
func targetsOf(g git.Git, tags []string) ([]Target, error) {
	loaded := map[string]*workspace.Workspace{}
	var out []Target
	for _, tag := range tags {
		commit, err := g.ResolveRev(tag)
		if err != nil {
			return nil, gitError(err)
		}
		ws, ok := loaded[commit]
		if !ok {
			if _, ws, err = loadAt(g, commit); err != nil {
				return nil, err
			}
			loaded[commit] = ws
		}
		m, version := moduleOfTag(ws, tag)
		if m == nil {
			return nil, &output.Error{Code: CodeUsage, Message: fmt.Sprintf("%s names a version of no workspace module at %s", tag, commit)}
		}
		out = append(out, Target{
			Release:   Release{Path: m.Dir, Module: m.Path, Version: version, Tag: tag},
			Commit:    commit,
			Workspace: ws,
		})
	}
	return out, nil
}

// moduleOfTag returns the module of ws whose tag prefix leaves a canonical
// semantic version of tag, and that version, or nil when there is none. At
// most one prefix can: a tag prefix is empty or ends in "/", so of two
// prefixes of the same tag, what the shorter leaves holds the "/" that ends
// the longer, which a version never does.
func moduleOfTag(ws *workspace.Workspace, tag string) (*workspace.Module, string) {
	for _, m := range ws.Modules {
		v, ok := strings.CutPrefix(tag, m.Config.TagPrefix)
		if ok && semver.IsValid(v) && semver.Canonical(v) == v {
			return m, v
		}
	}
	return nil, ""
}
