// Package release prepares a release: it decides, with the person running modyard, which
// modules release, at which versions and with which notes, and hands those decisions to a
// writer that applies them to the working tree.
//
// [Prepare] computes the plan at HEAD, asks the [prompt.Prompter] to select the modules, to
// confirm each version and to edit each module's notes, and recomputes the bump_on cascade
// from what actually releases. It reads the repository only through [Deps], so every
// decision can be tested against a fake git and a scripted prompter.
package release

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"time"

	"github.com/vipengele/modyard/internal/commits"
	"github.com/vipengele/modyard/internal/config"
	"github.com/vipengele/modyard/internal/git"
	"github.com/vipengele/modyard/internal/history"
	"github.com/vipengele/modyard/internal/notes"
	"github.com/vipengele/modyard/internal/plan"
	"github.com/vipengele/modyard/internal/planfile"
	"github.com/vipengele/modyard/internal/prompt"
	"github.com/vipengele/modyard/internal/version"
	"github.com/vipengele/modyard/internal/workspace"
)

// The steps an [Error] names. They are stable, so a command can use them as error codes.
const (
	// StepDirty is a working tree with uncommitted changes.
	StepDirty = "dirty"
	// StepConfig is a configuration that is missing or invalid.
	StepConfig = "config"
	// StepWorkspace is a workspace that cannot be loaded or ordered: an unreadable go.mod, a
	// bump_on entry that is not a dependency, or a dependency cycle.
	StepWorkspace = "workspace"
	// StepGit is a git query that fails.
	StepGit = "git"
	// StepPrompt is a question the prompter cannot answer.
	StepPrompt = "prompt"
	// StepVersion is a confirmed version that is not an acceptable successor.
	StepVersion = "version"
	// StepWrite is a failure of [Deps.Write].
	StepWrite = "write"
)

// DefaultSkipReason is the reason recorded for a deselected changed module that
// [Options.SkipReasons] gives none.
const DefaultSkipReason = "deselected when preparing the release"

// SelectTitle is the title of the module selection question.
const SelectTitle = "Modules to release"

// untaggedBase is the version an untagged module's confirmed version is validated against
// and a scripted bump keyword applies to.
const untaggedBase = "v0.0.0"

// ErrDirty is the error of an [Error] at [StepDirty]. A release commits what it writes, so
// uncommitted changes would be carried into the release or lost from it.
var ErrDirty = errors.New("the working tree has uncommitted changes: commit or stash them before preparing a release")

// Error is a failure of [Prepare], classified by the step that failed.
type Error struct {
	// Step is one of the Step constants.
	Step string
	Err  error
}

// Error returns the message of the underlying error.
func (e *Error) Error() string { return e.Err.Error() }

// Unwrap returns the underlying error.
func (e *Error) Unwrap() error { return e.Err }

// Deps are what [Prepare] reads the repository through and asks its questions with.
type Deps struct {
	// FS is the repository's working tree, rooted at the repository root.
	FS fs.FS
	// Git is the repository's git.
	Git git.Git
	// Prompter asks the selection, version and notes questions.
	Prompter prompt.Prompter
	// Now is the time the release notes are dated with, in UTC.
	Now func() time.Time
	// Write applies the decisions to the working tree. Prepare calls it once, after every
	// question is answered, and only when at least one module releases; a nil Write makes
	// Prepare decide without writing.
	Write func(Prepared) error
}

// Options are the answers Prepare needs that the prompter does not ask for.
type Options struct {
	// SkipReasons maps the directory of a changed module to why it is left out of the
	// release when it is deselected. A deselected module without an entry is recorded with
	// [DefaultSkipReason].
	SkipReasons map[string]string
}

// Prepared is everything a writer needs: the decisions and the configuration and workspace
// they were made against.
type Prepared struct {
	Config    config.Config
	Workspace *workspace.Workspace
	Result    Result
}

// Result is the decisions of one [Prepare].
type Result struct {
	// Head is the SHA of the commit the release is prepared at.
	Head string
	// Releases are the modules that release, ordered by level, then directory. It is empty
	// when nothing releases.
	Releases []Release
	// Skipped are the changed modules deselected from the release, ordered by directory.
	Skipped []planfile.Skip
}

// Release is one module's confirmed release.
type Release struct {
	// Dir is the module's directory, relative to the repository root.
	Dir string
	// Module is the module path its go.mod declares.
	Module string
	// Previous is the module's latest released version, empty for a first release.
	Previous string
	// Suggested is the version modyard proposed.
	Suggested string
	// Version is the version the prompter confirmed.
	Version string
	// Level is the module's release level in the workspace.
	Level int
	// Reason is [planfile.ReasonChanged] for a module with commits of its own and
	// [planfile.ReasonCascade] for one released because a bump_on dependency releases.
	Reason string
	// Notes are the module's release notes as the prompter returned them.
	Notes string
}

// File returns the plan file of r. Tree hashes are left empty: they depend on the files the
// writer produces.
func (r Result) File() planfile.File {
	f := planfile.File{Version: planfile.SchemaVersion, Skipped: r.Skipped}
	for _, rel := range r.Releases {
		f.Releases = append(f.Releases, planfile.Release{
			Path:     rel.Dir,
			Module:   rel.Module,
			Previous: rel.Previous,
			Version:  rel.Version,
			Level:    rel.Level,
			Reason:   rel.Reason,
		})
	}
	return f
}

// Prepare decides the release at HEAD and passes it to deps.Write.
//
// The candidates are the modules the plan releases: those with commits of their own and
// those a bump_on dependency cascades to. With no candidate, Prepare returns a Result
// without releases and asks nothing. Otherwise the prompter selects among the candidates,
// and every deselected changed module is recorded as skipped.
//
// The selected modules are then visited in level order. A changed module releases. A
// cascade module releases only when a module its bump_on names releases in this run, so
// deselecting a dependency withdraws the cascade it caused; a deselected cascade module does
// not release and is not recorded as skipped. Each releasing module's version is confirmed,
// starting from the plan's suggestion, and must exceed its previous version without
// entering a new major version of 2 or higher, which changes the module path. Its notes are
// then edited, starting from notes generated from its commits and the releasing workspace
// modules it requires.
//
// A working tree with uncommitted changes is refused with [ErrDirty]. Every error is an
// [*Error].
func Prepare(deps Deps, opts Options) (Result, error) {
	clean, err := deps.Git.StatusClean()
	if err != nil {
		return Result{}, &Error{Step: StepGit, Err: err}
	}
	if !clean {
		return Result{}, &Error{Step: StepDirty, Err: ErrDirty}
	}

	cfg, err := config.Load(deps.FS)
	if err != nil {
		return Result{}, &Error{Step: StepConfig, Err: err}
	}
	ws, err := workspace.Load(deps.FS, cfg)
	if err == nil {
		err = ws.Validate()
	}
	if err == nil {
		_, err = ws.Levels()
	}
	if err != nil {
		return Result{}, &Error{Step: StepWorkspace, Err: err}
	}
	head, err := deps.Git.ResolveRev("HEAD")
	var hist history.History
	if err == nil {
		hist, err = history.Collect(deps.Git, *ws, head)
	}
	if err != nil {
		return Result{}, &Error{Step: StepGit, Err: err}
	}

	p := plan.Compute(*ws, cfg, hist)
	res := Result{Head: p.Head}
	candidates := candidatesOf(p)
	if len(candidates) == 0 {
		return res, nil
	}

	dirs := make([]string, len(candidates))
	for i, c := range candidates {
		dirs[i] = c.Dir
	}
	chosen, err := deps.Prompter.SelectModules(SelectTitle, dirs, dirs)
	if err != nil {
		return Result{}, &Error{Step: StepPrompt, Err: err}
	}

	d := decider{deps: deps, ws: ws, releasing: map[string]string{}, date: deps.Now().UTC().Format(time.DateOnly)}
	for _, c := range candidates {
		if !slices.Contains(chosen, c.Dir) {
			if c.Changed {
				res.Skipped = append(res.Skipped, planfile.Skip{Path: c.Dir, Reason: cmp.Or(opts.SkipReasons[c.Dir], DefaultSkipReason)})
			}
			continue
		}
		rel, ok, err := d.decide(c)
		if err != nil {
			return Result{}, err
		}
		if ok {
			res.Releases = append(res.Releases, rel)
		}
	}
	slices.SortFunc(res.Skipped, func(a, b planfile.Skip) int { return cmp.Compare(a.Path, b.Path) })

	if len(res.Releases) == 0 || deps.Write == nil {
		return res, nil
	}
	if err := deps.Write(Prepared{Config: cfg, Workspace: ws, Result: res}); err != nil {
		return Result{}, &Error{Step: StepWrite, Err: err}
	}
	return res, nil
}

// candidatesOf returns the modules p releases, ordered by level, then directory.
func candidatesOf(p plan.Plan) []plan.Module {
	var out []plan.Module
	for _, m := range p.Modules {
		if m.Bump != version.None {
			out = append(out, m)
		}
	}
	slices.SortStableFunc(out, func(a, b plan.Module) int { return cmp.Compare(a.Level, b.Level) })
	return out
}

// decider confirms the releases of one Prepare. Modules are decided in level order, so
// every workspace dependency of a module is decided before it.
type decider struct {
	deps Deps
	ws   *workspace.Workspace
	// releasing maps the directory of each module decided to release to its version.
	releasing map[string]string
	date      string
}

// decide confirms the version and notes of the selected module pm, and reports false when
// it has no reason to release.
func (d *decider) decide(pm plan.Module) (Release, bool, error) {
	m := d.ws.Module(pm.Dir)
	var cascadeFrom []string
	for _, dep := range d.ws.BumpOn(m) {
		if v, ok := d.releasing[dep.Dir]; ok {
			cascadeFrom = append(cascadeFrom, fmt.Sprintf("bump_on %s, releasing as %s", dep.Dir, v))
		}
	}
	rel := Release{Dir: pm.Dir, Module: m.Path, Previous: pm.Current, Suggested: pm.Next, Level: pm.Level}
	switch {
	case pm.Changed:
		rel.Reason = planfile.ReasonChanged
	case len(cascadeFrom) > 0:
		rel.Reason = planfile.ReasonCascade
	default:
		return Release{}, false, nil
	}

	reasons := make([]string, 0, len(pm.Commits)+len(cascadeFrom))
	msgs := make([]commits.Message, len(pm.Commits))
	shas := make([]string, len(pm.Commits))
	for i, c := range pm.Commits {
		reasons = append(reasons, c.Subject)
		msgs[i] = commits.Parse(c.Subject, c.Body)
		shas[i] = c.SHA
	}
	reasons = append(reasons, cascadeFrom...)

	current := cmp.Or(pm.Current, untaggedBase)
	v, err := d.deps.Prompter.ConfirmVersion(pm.Dir, current, pm.Next, reasons)
	if err != nil {
		return Release{}, false, &Error{Step: StepPrompt, Err: err}
	}
	if err := version.Validate(current, v); err != nil {
		return Release{}, false, &Error{Step: StepVersion, Err: fmt.Errorf("version of %s: %w", pm.Dir, err)}
	}
	// An untagged module's path carries no /vN suffix either, so its first release is held
	// to the same major-version rule as any other.
	if version.NeedsMigration(current, v) {
		from := current
		if pm.Current == "" {
			from += " (untagged)"
		}
		return Release{}, false, &Error{Step: StepVersion, Err: fmt.Errorf(
			"version of %s: %s enters a new major version from %s, which changes the module path %s",
			pm.Dir, v, from, m.Path)}
	}
	rel.Version = v
	d.releasing[pm.Dir] = v

	section := notes.Generate(v, d.date, msgs, shas)
	for _, dep := range d.ws.Dependencies(m) {
		if dv, ok := d.releasing[dep.Dir]; ok {
			section.Other = append(section.Other, "- Require "+dep.Path+" "+dv)
		}
	}
	if rel.Notes, err = d.deps.Prompter.EditNotes(pm.Dir, v, section.String()); err != nil {
		return Release{}, false, &Error{Step: StepPrompt, Err: err}
	}
	return rel, true, nil
}
