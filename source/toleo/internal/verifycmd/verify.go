// Package verifycmd implements "toleo verify", the read-only check that the
// repository at HEAD is consistent with its existing tags: every guardrail
// holds, every workspace require names a version that exists as a tag, and it
// says which modules changed since their latest tag and the order a release
// would tag them in. It reads the configuration, the go.mod files and git and
// writes nothing, and it needs no network.
package verifycmd

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"

	"go.vipengele.org/cli/spec"
	"golang.org/x/mod/semver"

	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/git"
	"github.com/pedromvgomes/toleo/internal/history"
	"github.com/pedromvgomes/toleo/internal/language"
	"github.com/pedromvgomes/toleo/internal/output"
	"github.com/pedromvgomes/toleo/internal/plan"
	"github.com/pedromvgomes/toleo/internal/version"
	"github.com/pedromvgomes/toleo/internal/workspace"
)

const (
	// Name is the command's name, and the command of its JSON envelope.
	Name = "verify"
	// CodeConfig is the error code of a configuration that is missing or
	// invalid.
	CodeConfig = "config"
	// CodeWorkspace is the error code of a workspace that cannot be loaded or
	// validated.
	CodeWorkspace = "workspace"
	// CodeGit is the error code of a repository state git cannot report.
	CodeGit = "git"
	// CodeFailed is the error code of a run that found a violation or an
	// unresolved require.
	CodeFailed = "failed"
)

// Result is the data of "toleo verify" in its JSON envelope.
type Result struct {
	// Violations are the guardrail violations at HEAD, sorted by module. It is
	// empty, never null, when there are none.
	Violations []Violation `json:"violations"`
	// Requires lists every require of a workspace module on another workspace
	// module, ordered by module directory and then by the required module.
	Requires []Require `json:"requires"`
	// Modules are ordered by directory.
	Modules []Module `json:"modules"`
	// Order is the dependency levels of the modules a plain release would tag: those
	// that changed, cascade or are promoted from a beta. Levels with no such module are left out.
	Order [][]string `json:"order"`
	// OK is true when there is no violation and every require is resolved.
	OK bool `json:"ok"`
}

// Violation is one guardrail violation of a module's go.mod at HEAD.
type Violation struct {
	// ID is the stable id of the violated guardrail.
	ID string `json:"id"`
	// Module is the directory of the module whose go.mod violates.
	Module string `json:"module"`
	Detail string `json:"detail"`
}

// Require is one require of a workspace module on another.
type Require struct {
	// Module is the directory of the requiring module.
	Module string `json:"module"`
	// Requires is the directory of the required module.
	Requires string `json:"requires"`
	// Version is the version the go.mod requires.
	Version string `json:"version"`
	// Resolved is true when Version exists as a tag of the required module.
	Resolved bool `json:"resolved"`
}

// Module is one module's tag state.
type Module struct {
	// Path is the module's directory relative to the repository root.
	Path string `json:"path"`
	// Tag is the module's latest tag, empty when it has none.
	Tag string `json:"tag"`
	// ChangedSinceTag is true when the module's tree at HEAD differs from its
	// tree at Tag. A module with no tag has no released tree to equal, so it
	// counts as changed.
	ChangedSinceTag bool `json:"changed_since_tag"`
}

// Deps are the seams of the command.
type Deps struct {
	// Git returns the git of the repository in dir. Nil means the git binary.
	Git func(dir string) git.Git
}

// Command returns the "verify" command, run in the working directory of its
// invocation.
func Command(d Deps) *spec.Command {
	return &spec.Command{
		Name:    Name,
		Summary: "Verify the repository against its existing tags",
		Description: "Check every module's go.mod against the guardrails and its workspace requires\n" +
			"against the existing tags, report the modules changed since their latest tag and\n" +
			"the order a release would tag them in.\n" +
			"Exit non-zero on a violation or a require that names no tag.",
		Flags: []spec.Flag{output.JSONFlag},
		Run: func(_ context.Context, inv *spec.Invocation) error {
			p := output.PrinterFor(inv)
			dir := workDir(inv)
			newGit := d.Git
			if newGit == nil {
				newGit = func(dir string) git.Git { return git.New(dir) }
			}
			res, err := build(os.DirFS(dir), newGit(dir))
			if err != nil {
				return p.PrintError(Name, err)
			}
			if err := p.Print(Name, res, res.human); err != nil {
				return err
			}
			if !res.OK {
				return &output.Error{Code: CodeFailed, Message: "verify found problems"}
			}
			return nil
		},
	}
}

// workDir is the directory of the invocation, the working directory of the
// process when the environment names none.
func workDir(inv *spec.Invocation) string {
	if inv.Env.WorkDir == "" {
		return "."
	}
	return inv.Env.WorkDir
}

// build loads the workspace of fsys and judges it against the tags of g.
func build(fsys fs.FS, g git.Git) (Result, error) {
	cfg, err := config.Load(fsys)
	if err != nil {
		return Result{}, &output.Error{Code: CodeConfig, Message: err.Error()}
	}
	ws, err := workspace.Load(fsys, cfg)
	if err == nil {
		err = ws.Validate()
	}
	var levels [][]*workspace.Module
	if err == nil {
		levels, err = ws.Levels()
	}
	if err != nil {
		return Result{}, &output.Error{Code: CodeWorkspace, Message: err.Error()}
	}
	res, err := inspect(fsys, cfg, ws, levels, g)
	var coded *output.Error
	if err != nil && !errors.As(err, &coded) {
		return Result{}, &output.Error{Code: CodeGit, Message: err.Error()}
	}
	if err != nil {
		return Result{}, err
	}
	return res, nil
}

// inspect gathers the tags and the history of every module and assembles the
// result.
func inspect(fsys fs.FS, cfg config.Config, ws *workspace.Workspace, levels [][]*workspace.Module, g git.Git) (Result, error) {
	head, err := g.ResolveRev("HEAD")
	if err != nil {
		return Result{}, err
	}
	hist, err := history.Collect(g, *ws, head)
	if err != nil {
		return Result{}, err
	}
	tags := map[string][]string{}
	for _, m := range ws.Modules {
		if tags[m.Dir], err = versions(g, m.Config.TagPrefix); err != nil {
			return Result{}, err
		}
	}
	p := plan.Compute(*ws, cfg, hist)

	res := Result{Violations: []Violation{}, Requires: []Require{}, Modules: []Module{}, Order: [][]string{}}
	if res.Violations, err = violations(fsys, cfg, ws, tags); err != nil {
		return Result{}, &output.Error{Code: CodeWorkspace, Message: err.Error()}
	}
	res.Requires = requires(ws, tags)
	for i, pm := range p.Modules {
		m := Module{Path: pm.Dir, Tag: hist.Modules[i].Latest.Name, ChangedSinceTag: true}
		if m.Tag != "" {
			if m.ChangedSinceTag, err = changedSince(g, head, hist.Modules[i]); err != nil {
				return Result{}, err
			}
		}
		res.Modules = append(res.Modules, m)
	}
	res.Order = order(levels, p)
	res.OK = len(res.Violations) == 0
	for _, r := range res.Requires {
		res.OK = res.OK && r.Resolved
	}
	return res, nil
}

// versions returns the versions of the tags named prefix followed by a canonical
// semantic version, as history does. A tag carrying build metadata, such as
// +incompatible, is not a release version.
func versions(g git.Git, prefix string) ([]string, error) {
	tags, err := g.Tags(prefix)
	if err != nil {
		return nil, err
	}
	out := []string{}
	for _, t := range tags {
		if v := strings.TrimPrefix(t.Name, prefix); semver.IsValid(v) && semver.Canonical(v) == v {
			out = append(out, v)
		}
	}
	return out, nil
}

// violations runs the guardrails of each module's language over every module on its own,
// sorted by module, ID and detail. No module's dependency is releasing, so a require on a
// workspace module passes only when it names an existing tag.
func violations(fsys fs.FS, cfg config.Config, ws *workspace.Workspace, tags map[string][]string) ([]Violation, error) {
	var units []language.Unit
	for _, m := range ws.Modules {
		units = append(units, m.Unit(""))
	}
	out := []Violation{}
	for _, g := range language.GroupBy(units, func(u language.Unit) string { return u.Language }) {
		stages, err := language.RequireStages(g.Language)
		if err != nil {
			return nil, err
		}
		for _, v := range stages.Check(language.CheckRequest{FS: fsys, Config: cfg, Units: g.Items, Tags: tags}) {
			out = append(out, Violation(v))
		}
	}
	slices.SortFunc(out, func(a, b Violation) int {
		return cmp.Or(cmp.Compare(a.Module, b.Module), cmp.Compare(a.ID, b.ID), cmp.Compare(a.Detail, b.Detail))
	})
	return out, nil
}

// requires lists every exact require between workspace modules, with whether its
// version is a tag of the required module, sorted by module and then required
// module.
func requires(ws *workspace.Workspace, tags map[string][]string) []Require {
	out := []Require{}
	for _, m := range ws.Modules {
		linked := map[string]*workspace.Module{}
		for _, dep := range ws.Dependencies(m) {
			linked[dep.Name] = dep
		}
		for _, r := range m.Requires {
			dep, ok := linked[r.Path]
			if !ok || !r.Exact {
				continue
			}
			out = append(out, Require{Module: m.Dir, Requires: dep.Dir, Version: r.Version, Resolved: slices.Contains(tags[dep.Dir], r.Version)})
		}
	}
	slices.SortFunc(out, func(a, b Require) int {
		return cmp.Or(cmp.Compare(a.Module, b.Module), cmp.Compare(a.Requires, b.Requires))
	})
	return out
}

// changedSince reports whether the tree of the module of hm differs between
// head and its latest tag.
func changedSince(g git.Git, head string, hm history.Module) (changed bool, err error) {
	var now, then string
	if now, err = g.TreeHash(head, hm.Dir); err != nil {
		return
	}
	if then, err = g.TreeHash(hm.Latest.Commit, hm.Dir); err != nil {
		return
	}
	return now != then, nil
}

// order is the dependency levels restricted to the modules that release in p, without the levels that leave empty.
func order(levels [][]*workspace.Module, p plan.Plan) [][]string {
	releasing := map[string]bool{}
	for _, pm := range p.Modules {
		releasing[pm.Dir] = pm.Bump != version.None
	}
	out := [][]string{}
	for _, level := range levels {
		var dirs []string
		for _, m := range level {
			if releasing[m.Dir] {
				dirs = append(dirs, m.Dir)
			}
		}
		if len(dirs) > 0 {
			out = append(out, dirs)
		}
	}
	return out
}

// human prints the problems, then the modules that changed since their tag and
// the release order.
func (r Result) human(w io.Writer) error {
	var b strings.Builder
	for _, v := range r.Violations {
		fmt.Fprintf(&b, "violation [%s] %s: %s\n", v.ID, v.Module, v.Detail)
	}
	for _, q := range r.Requires {
		if !q.Resolved {
			fmt.Fprintf(&b, "unresolved %s requires %s %s: no such tag\n", q.Module, q.Requires, q.Version)
		}
	}
	for _, m := range r.Modules {
		if m.ChangedSinceTag {
			fmt.Fprintf(&b, "changed since tag: %s\n", m.Path)
		}
	}
	for i, level := range r.Order {
		fmt.Fprintf(&b, "release level %d: %s\n", i, strings.Join(level, ", "))
	}
	if r.OK {
		b.WriteString("ok\n")
	}
	_, err := io.WriteString(w, b.String())
	return err
}
