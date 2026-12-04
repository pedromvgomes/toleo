package publish

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"golang.org/x/mod/semver"

	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/git"
	"github.com/pedromvgomes/toleo/internal/language"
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
	CodeUsage = language.CodeUsage
	// CodeVerify is a verification that cannot run: no temporary directory,
	// or a go command that succeeds without reporting both hashes.
	CodeVerify = language.CodeVerify
	// CodeUnresolved is a released version that does not resolve from its
	// origin before the timeout.
	CodeUnresolved = language.CodeUnresolved
	// CodeMismatch is a released version whose hashes differ from a go.sum
	// line its release commit holds.
	CodeMismatch = "mismatch"
	// CodeBuild is a released dependent that does not build against the
	// released versions with a clean module cache.
	CodeBuild = language.CodeBuild
)

const (
	// DefaultTimeout is how long [Verify] waits for the released versions to
	// resolve when [VerifyOptions.Timeout] is zero.
	DefaultTimeout = language.DefaultTimeout
	// InitialBackoff is the wait after the first failed resolution.
	InitialBackoff = language.InitialBackoff
	// MinDownload is the least time one download is given, unless the
	// timeout itself is shorter.
	MinDownload = language.MinDownload
)

// GoCmd is one run of the go command.
type GoCmd = language.Cmd

// GoRunner runs the go command and returns its standard output. A run that
// exits non-zero returns its standard output beside an error that carries
// its standard error. A run still going when ctx is done is stopped and
// fails with ctx's error.
type GoRunner = language.CmdRunner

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
type VerifyDeps = language.VerifyDeps

// VerifyOptions configure [Verify].
type VerifyOptions = language.VerifyOptions

// Target is a released version to verify.
type Target struct {
	Release
	// Commit is the release commit the version's tag points to.
	Commit string
	// Workspace is the workspace at Commit and Config its configuration.
	Workspace *workspace.Workspace
	Config    config.Config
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
type Verified = language.Verified

// Verify proves that every target is what a consumer of it gets, through the
// verify stage of the language of each module. A version that does not resolve
// before the timeout fails with [CodeUnresolved], and a release whose hashes
// differ from the lock lines of its release commit is a [CodeMismatch] in
// [Verification.Err]. With o.Build a stage also builds the released dependents
// with a clean module cache and refuses, with [CodeUsage] and before any
// download, a target whose commit is not the HEAD of the working tree.
//
// The verified targets are in the order they were given. A target a stage
// leaves out, as the go stage leaves out a module distributed as assets, is
// not in [Verification.Verified].
func Verify(ctx context.Context, d VerifyDeps, targets []Target, o VerifyOptions) (Verification, error) {
	out := Verification{Verified: []Verified{}, OK: true}
	byTag := map[string]Verified{}
	for _, g := range language.GroupBy(targets, func(t Target) string { return t.Workspace.Module(t.Path).Language() }) {
		stages, err := language.RequireStages(g.Language)
		if err != nil {
			return Verification{}, err
		}
		req := language.VerifyRequest{Options: o, Deps: d}
		for _, t := range g.Items {
			u := t.Workspace.Module(t.Path).Unit(t.Version)
			req.Targets = append(req.Targets, language.Target{
				Unit: u, Tag: t.Tag, Commit: t.Commit, FS: git.FS(d.Git, t.Commit), Config: t.Config,
			})
		}
		verified, err := stages.Verify(ctx, req)
		if err != nil {
			return Verification{}, err
		}
		for _, v := range verified {
			v.Language = g.Language
			byTag[v.Tag] = v
		}
	}
	for _, t := range targets {
		if v, ok := byTag[t.Tag]; ok {
			out.Verified = append(out.Verified, v)
			out.OK = out.OK && v.Matches
		}
	}
	return out, nil
}

// RequireHead fails with [CodeUsage] unless every target's commit is the HEAD
// commit of the working tree. Publishing with --build calls it before any
// tag is pushed, so a refusal leaves nothing released.
func RequireHead(g git.Git, targets []Target) error {
	lt := make([]language.Target, len(targets))
	for i, t := range targets {
		lt[i] = language.Target{Tag: t.Tag, Commit: t.Commit}
	}
	return language.RequireHead(g, lt)
}

// Err is the error that stopped v, else a [CodeMismatch] error naming every
// differing line, or nil when every target matches or v is nil.
func (v *Verification) Err() error {
	if v == nil {
		return nil
	}
	if v.err != nil {
		return v.err
	}
	var problems []string
	for _, r := range v.Verified {
		problems = append(problems, r.Problems...)
	}
	if len(problems) == 0 {
		return nil
	}
	return &output.Error{Code: CodeMismatch, Message: "released versions differ from their release commit: " +
		strings.Join(problems, "; ")}
}

// lines writes one line per target: "verified" with its hashes, or with its
// registry and release commit when its language has no hashes, or "mismatch"
// with every differing line.
func (v *Verification) lines(b *strings.Builder) {
	for _, r := range v.Verified {
		switch {
		case r.Matches && r.Registry != "":
			fmt.Fprintf(b, "verified %s: on %s\n", r.Tag, r.Registry)
		case r.Matches:
			fmt.Fprintf(b, "verified %s: %s %s\n", r.Tag, r.Sum, r.GoModSum)
		default:
			fmt.Fprintf(b, "mismatch %s: %s\n", r.Tag, strings.Join(r.Problems, "; "))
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
	type loadedAt struct {
		cfg config.Config
		ws  *workspace.Workspace
	}
	loaded := map[string]loadedAt{}
	var out []Target
	for _, tag := range tags {
		commit, err := g.ResolveRev(tag)
		if err != nil {
			return nil, gitError(err)
		}
		at, ok := loaded[commit]
		if !ok {
			if at.cfg, at.ws, err = loadAt(g, commit); err != nil {
				return nil, err
			}
			loaded[commit] = at
		}
		ws := at.ws
		m, version := moduleOfTag(ws, tag)
		if m == nil {
			return nil, &output.Error{Code: CodeUsage, Message: fmt.Sprintf("%s names a version of no workspace module at %s", tag, commit)}
		}
		out = append(out, Target{
			Release:   Release{Path: m.Dir, Module: m.Name, Version: version, Tag: tag},
			Commit:    commit,
			Workspace: ws,
			Config:    at.cfg,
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
