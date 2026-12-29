// Package release prepares a release: it decides, with the person running toleo, which
// modules release, at which versions and with which notes, and hands those decisions to a
// writer that applies them to the working tree.
//
// [Prepare] computes the plan at HEAD, asks the [prompt.Prompter] to select the modules, to
// confirm each version and to edit each module's notes, and recomputes the bump_on cascade
// from what actually releases. A module whose requirement on a releasing sibling excludes the
// new version joins the release. A version that enters a new major version of 2 or higher
// migrates the module to the path of that major, with its dependents, once the prompter
// confirms it. It reads the repository only through [Deps], so every
// decision can be tested against a fake git and a scripted prompter.
package release

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/mod/modfile"
	"golang.org/x/mod/semver"

	"github.com/pedromvgomes/toleo/internal/commits"
	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/git"
	"github.com/pedromvgomes/toleo/internal/guard"
	"github.com/pedromvgomes/toleo/internal/history"
	"github.com/pedromvgomes/toleo/internal/language"
	"github.com/pedromvgomes/toleo/internal/major"
	"github.com/pedromvgomes/toleo/internal/notes"
	"github.com/pedromvgomes/toleo/internal/plan"
	"github.com/pedromvgomes/toleo/internal/planfile"
	"github.com/pedromvgomes/toleo/internal/platform/githubactions"
	"github.com/pedromvgomes/toleo/internal/prompt"
	"github.com/pedromvgomes/toleo/internal/version"
	"github.com/pedromvgomes/toleo/internal/workspace"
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
	// StepMigrate is a major-version migration that is declined or cannot be computed.
	StepMigrate = "migrate"
	// StepWrite is a failure of [Deps.Write].
	StepWrite = "write"
	// StepForce is a module named to be forced that is not a workspace module.
	StepForce = "force"
	// StepShipContract is a pre-release, or a stable version of an older line, that the ship
	// workflow does not handle, or a ship workflow that cannot be read.
	StepShipContract = githubactions.CodeShipContract
)

// DefaultSkipReason is the reason recorded for a deselected changed, cascading or promoting module that
// [Options.SkipReasons] gives none.
const DefaultSkipReason = "deselected when preparing the release"

// WithdrawnSkipReason is the reason recorded for a selected module that changed or cascades and
// does not release because the bump_on dependency that cascaded to it does not release.
const WithdrawnSkipReason = "its bump_on dependency does not release"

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
	// SkipReasons maps the directory of a module to why it is left out of the
	// release when it is deselected. A deselected module without an entry is recorded with
	// [DefaultSkipReason].
	SkipReasons map[string]string
	// Beta releases in the beta channel: every releasing module gets a pre-release version,
	// and a confirmed stable one is refused with the step [CodeUsage].
	Beta bool
	// Force lists the directories of the modules that release whether or not they changed.
	// A forced module is always part of the release: the prompter is not asked whether to
	// select it.
	Force []string
}

// Prepared is everything a writer needs: the decisions and the configuration and workspace
// they were made against.
type Prepared struct {
	Config config.Config
	// Workspace is the workspace as the migrations leave it: a migrated module carries its
	// new path, and its dependents require that path.
	Workspace *workspace.Workspace
	Result    Result
	// Migrations are the file changes of every major-version migration, one per file, in the
	// order the files were first changed. Before is the file's working-tree content and After
	// its content once every migration is applied.
	Migrations []major.Change
}

// Result is the decisions of one [Prepare].
type Result struct {
	// Head is the SHA of the commit the release is prepared at.
	Head string
	// Releases are the modules that release, ordered by level, then directory. It is empty
	// when nothing releases.
	Releases []Release
	// Skipped are the modules that do not release although they changed, cascade or are
	// promoted, ordered by directory.
	Skipped []planfile.Skip
	// Unreleased are the direct dependents of a forced module that do not release with it,
	// so they still require the version it replaces, ordered by dependent, then by forced
	// module.
	Unreleased []Dependent
	// UpdatedRanges are the requirements that exclude a released version and belong to
	// packages that are no modules of their language: the release updates their ranges and does not release
	// them. They are ordered by package, then by required module.
	UpdatedRanges []Dependent
	// UnmetRequirements are the requirements of installed packages that the release
	// leaves on a version they exclude, ordered as UpdatedRanges. Version is empty for a
	// specifier that is no version range.
	UnmetRequirements []Dependent
}

// Dependent is a requirement of a package on a module of the workspace.
type Dependent struct {
	// Dir is the directory of the package that requires.
	Dir string
	// Requires is the directory of the required module.
	Requires string
	// Version is the required version: in [Result.Unreleased] the version of the forced
	// module, and otherwise the specifier as the manifest writes it.
	Version string
}

// Release is one module's confirmed release.
type Release struct {
	// Dir is the module's directory, relative to the repository root.
	Dir string
	// Module is the module path its go.mod declares in the release: the new path of a
	// module that migrates.
	Module string
	// MigratedFrom is the module path before the release's major-version migration, and
	// empty when the release keeps its path.
	MigratedFrom string
	// Previous is the module's latest released version, empty for a first release.
	Previous string
	// Suggested is the version toleo proposed.
	Suggested string
	// Version is the version the prompter confirmed.
	Version string
	// Level is the module's release level in the workspace.
	Level int
	// Reason is [planfile.ReasonChanged] for a module with commits of its own,
	// [planfile.ReasonCascade] for one released because a bump_on dependency releases,
	// [planfile.ReasonPromotion] for one released to make its beta stable,
	// [planfile.ReasonOverride] for one released only because it was forced, or for a module
	// on a beta given another pre-release without changes, and
	// [planfile.ReasonJoined] for one released only because it joined.
	Reason string
	// Joined are the module's requirements that exclude the version a sibling releases as,
	// which make the module join the release, ordered by required module, then specifier.
	Joined []Dependent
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
// and every module that changed, is promoted, or that a bump_on dependency's release cascades
// to, and that does not release is recorded as skipped, whether it was deselected or lost its cascade.
//
// In the beta channel, [Options.Beta], every module that releases does so as a pre-release, and
// the ship workflow check of [StepShipContract] runs on the suggested versions before the first
// question. In the stable channel every module on a beta is a candidate too, which releases it as
// stable, and is recorded as skipped when it is deselected.
//
// The selected modules are then visited in level order. A changed module releases. A
// cascade module releases only when a module its bump_on names releases in this run, so
// deselecting a dependency withdraws the cascade it caused, and the modules that cascade
// does not reach are recorded as skipped, since the plan must cover every module that
// changed, cascades or is promoted at HEAD.
//
// A module the plan does not release, whose bump_on names one that releases only because it
// joins or requires a migrated module, cascades too. The prompter is asked to select it alone,
// when its level is reached, and it is recorded as skipped when it is deselected.
//
// A module joins the release when a requirement of its on a releasing module does not admit
// that module's version, as its language judges it through [language.Admits]. It releases
// whether or not it changed, was selected or names the sibling in bump_on, and is never
// recorded as skipped. Level order makes joining transitive. Packages that are no modules of their language do not release:
// the requirements of theirs that exclude a released version are listed in
// [Result.UpdatedRanges].
//
// The suggested version of a releasing module is the plan's target. It becomes a pre-release in
// the beta channel, when a sibling it joins releases as one, or when a requirement of its, once pinned to a sibling's pre-release, needs
// one, as its language judges it through [language.RequiresPrerelease]: the guardrails refuse a
// stable version there.
//
// Each releasing module's version is confirmed,
// starting from the suggestion, and must exceed its previous version without
// entering a new major version of 2 or higher unless the module migrates to it. Its notes are
// then edited, starting from notes generated from its commits and the releasing workspace
// modules it requires. The commits of a stable version are those since the module's last
// stable version, and those of a pre-release the ones since its latest release.
//
// A version whose major is 2 or higher and differs from the major of the module path is a
// major-version migration. The prompter confirms it, through ConfirmMigration when it has
// one, so a scripted prompter can require --migrate; a declined migration aborts the
// release. The module's go.mod then declares the path of the new major, and every module
// requiring it requires and imports that path. Those dependents release, at least as a patch
// and whether or not they were selected, since their files change in the release.
//
// A pre-release, or a stable version below a tagged stable version of its module, is refused at
// [StepShipContract], before anything is written, while the ship workflow does not handle
// channels.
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
	ws, err := loadWorkspace(deps.FS, cfg)
	if err != nil {
		return Result{}, err
	}
	head, err := deps.Git.ResolveRev("HEAD")
	var hist history.History
	if err == nil {
		hist, err = history.Collect(deps.Git, *ws, head)
	}
	if err != nil {
		return Result{}, &Error{Step: StepGit, Err: err}
	}

	force, err := checkForce(ws, opts.Force)
	if err != nil {
		return Result{}, err
	}

	channel := version.Stable
	if opts.Beta {
		channel = version.Beta
	}
	p := plan.ComputeForced(*ws, cfg, hist, channel, force)
	res := Result{Head: p.Head}
	modules := byLevel(p)
	var candidates []plan.Module
	for _, m := range modules {
		if m.Bump != version.None {
			candidates = append(candidates, m)
		}
	}
	if len(candidates) == 0 {
		return res, nil
	}
	if opts.Beta {
		// A ship workflow that cannot take the pre-releases makes every answer wasted.
		suggestions := make([]Release, len(candidates))
		for i, c := range candidates {
			suggestions[i] = Release{Dir: c.Dir, Version: c.Next}
		}
		if err := checkShip(deps, ws, suggestions); err != nil {
			return Result{}, err
		}
	}

	var dirs []string
	for _, c := range candidates {
		if !c.Forced {
			dirs = append(dirs, c.Dir)
		}
	}
	var chosen []string
	if len(dirs) > 0 {
		if chosen, err = deps.Prompter.SelectModules(SelectTitle, dirs, dirs); err != nil {
			return Result{}, &Error{Step: StepPrompt, Err: err}
		}
	}

	d := newDecider(deps, cfg, ws)
	d.beta = opts.Beta
	if res.Releases, res.Skipped, err = d.decideAll(modules, chosen, opts.SkipReasons); err != nil {
		return Result{}, err
	}
	slices.SortFunc(res.Skipped, func(a, b planfile.Skip) int { return cmp.Compare(a.Path, b.Path) })
	res.Unreleased = d.unreleased(force)
	if res.UpdatedRanges, res.UnmetRequirements, err = d.excludedRequires(res.Head, res.Releases); err != nil {
		return Result{}, err
	}
	if err := checkShip(deps, d.ws, res.Releases); err != nil {
		return Result{}, err
	}

	if len(res.Releases) == 0 || deps.Write == nil {
		return res, nil
	}
	if err := deps.Write(Prepared{Config: cfg, Workspace: d.ws, Result: res, Migrations: d.changes}); err != nil {
		return Result{}, &Error{Step: StepWrite, Err: err}
	}
	return res, nil
}

// checkShip refuses the releases that are not the newest stable version of their module (the
// pre-releases, and the stable versions of an older line) when the ship workflow does not handle
// channels, as [githubactions.ShipRefusal] decides. A failure is an [*Error].
func checkShip(deps Deps, ws *workspace.Workspace, releases []Release) error {
	var refused []string
	for _, r := range releases {
		older := version.Channel(r.Version) == version.Beta
		if !older {
			prefix := ws.Module(r.Dir).Config.TagPrefix
			tags, err := deps.Git.Tags(prefix)
			if err != nil {
				return &Error{Step: StepGit, Err: err}
			}
			older = slices.ContainsFunc(tags, func(t git.Tag) bool { return version.StableAbove(t.Name, prefix, r.Version) })
		}
		if older {
			refused = append(refused, r.Dir+" "+r.Version)
		}
	}
	msg, err := githubactions.ShipRefusal(deps.FS, refused)
	if msg != "" {
		err = errors.New(msg)
	}
	if err != nil {
		return &Error{Step: StepShipContract, Err: err}
	}
	return nil
}

// loadWorkspace loads the workspace cfg configures from fsys and checks it can be released: its
// bump_on entries name dependencies and its modules have release levels. A failure is a
// [StepWorkspace] error.
func loadWorkspace(fsys fs.FS, cfg config.Config) (*workspace.Workspace, error) {
	ws, err := workspace.Load(fsys, cfg)
	if err == nil {
		err = ws.Validate()
	}
	if err == nil {
		_, err = ws.Levels()
	}
	if err != nil {
		return nil, &Error{Step: StepWorkspace, Err: err}
	}
	return ws, nil
}

// byLevel returns the modules of p ordered by level, then directory.
func byLevel(p plan.Plan) []plan.Module {
	out := slices.Clone(p.Modules)
	slices.SortStableFunc(out, func(a, b plan.Module) int { return cmp.Compare(a.Level, b.Level) })
	return out
}

// migrationConfirmer is a [prompt.Prompter] that confirms a major-version migration knowing
// which module migrates, as [prompt.Scripted] does to answer from --migrate.
type migrationConfirmer interface {
	ConfirmMigration(module, question string) (bool, error)
}

// decider confirms the releases of one Prepare. Modules are decided in level order, so
// every workspace dependency of a module is decided before it, and a migration has
// rewritten a dependent's files before the dependent is decided.
type decider struct {
	deps Deps
	cfg  config.Config
	// beta is [Options.Beta].
	beta bool
	// ws is the workspace as the migrations decided so far leave it, read from fsys.
	ws *workspace.Workspace
	// fsys is the working tree with the migrations decided so far applied.
	fsys overlay
	// releasing maps the directory of each module decided to release to its version.
	releasing map[string]string
	// forced maps the directory of each dependent of a migrated module to why it releases.
	forced map[string][]string
	// changes are the migrations' file changes, one per file; at indexes them by file.
	changes []major.Change
	at      map[string]int
	date    string
}

func newDecider(deps Deps, cfg config.Config, ws *workspace.Workspace) *decider {
	return &decider{
		deps:      deps,
		cfg:       cfg,
		ws:        ws,
		fsys:      overlay{FS: deps.FS, files: map[string][]byte{}},
		releasing: map[string]string{},
		forced:    map[string][]string{},
		at:        map[string]int{},
		date:      deps.Now().UTC().Format(time.DateOnly),
	}
}

// decideAll visits modules, which are ordered by level, and returns the releases of those that
// are selected, forced or joined, and the modules that changed, cascade or are promoted and do
// not release.
// chosen are the directories the prompter selected, and skipReasons is [Options.SkipReasons].
func (d *decider) decideAll(modules []plan.Module, chosen []string, skipReasons map[string]string) ([]Release, []planfile.Skip, error) {
	var releases []Release
	var skipped []planfile.Skip
	for _, c := range modules {
		_, forced := d.forced[c.Dir]
		joined, err := d.joins(c.Dir)
		if err != nil {
			return nil, nil, err
		}
		if c.Bump == version.None && len(joined) == 0 && !forced {
			// The plan is computed before any module joins or migrates, so it lacks the cascades
			// of the modules that release only because of that.
			if len(d.cascadeFrom(d.ws.Module(c.Dir))) == 0 {
				continue
			}
			c.Cascade = true
			late, err := d.deps.Prompter.SelectModules(SelectTitle, []string{c.Dir}, []string{c.Dir})
			if err != nil {
				return nil, nil, &Error{Step: StepPrompt, Err: err}
			}
			chosen = append(chosen, late...)
		}
		switch {
		case len(joined) > 0, forced, c.Forced:
		case !slices.Contains(chosen, c.Dir):
			if c.Changed || c.Cascade || c.Promotes {
				skipped = append(skipped, planfile.Skip{Path: c.Dir, Reason: cmp.Or(skipReasons[c.Dir], DefaultSkipReason)})
			}
			continue
		}
		rel, ok, err := d.decide(c, joined)
		if err != nil {
			return nil, nil, err
		}
		switch {
		case ok:
			releases = append(releases, rel)
		case c.Changed || c.Cascade:
			skipped = append(skipped, planfile.Skip{Path: c.Dir, Reason: cmp.Or(skipReasons[c.Dir], WithdrawnSkipReason)})
		}
	}
	return releases, skipped, nil
}

// cascadeFrom describes, for each module m's bump_on names that is decided to release, why it
// makes m release.
func (d *decider) cascadeFrom(m *workspace.Module) []string {
	var out []string
	for _, dep := range d.ws.BumpOn(m) {
		if v, ok := d.releasing[dep.Dir]; ok {
			out = append(out, fmt.Sprintf("bump_on %s, releasing as %s", dep.Dir, v))
		}
	}
	return out
}

// checkForce returns the sorted, distinct directories of force, or a [StepForce] error naming
// the first that is not a module of ws.
func checkForce(ws *workspace.Workspace, force []string) ([]string, error) {
	out := slices.Clone(force)
	slices.Sort(out)
	out = slices.Compact(out)
	for _, dir := range out {
		if ws.Module(dir) == nil {
			return nil, &Error{Step: StepForce, Err: fmt.Errorf("--force %s: not a module of the workspace", dir)}
		}
	}
	return out, nil
}

// joins returns the requirements of the module in dir that exclude the version a module
// decided to release releases as, ordered by required module, then specifier.
func (d *decider) joins(dir string) ([]Dependent, error) {
	m := d.ws.Module(dir)
	var out []Dependent
	for _, dep := range d.ws.Dependencies(m) {
		v, ok := d.releasing[dep.Dir]
		if !ok {
			continue
		}
		for _, r := range m.Requires {
			if r.Path != dep.Name {
				continue
			}
			admits, err := language.Admits(m.Language(), d.fsys, dir,
				language.Require{Name: r.Path, Version: r.Version, Indirect: r.Indirect, Exact: r.Exact}, v)
			if err != nil {
				return nil, &Error{Step: StepWorkspace, Err: err}
			}
			if admits {
				continue
			}
			spec := r.Version
			if r.Exact {
				// A loader reports an exact version in tag form, and the manifest has no v.
				spec = strings.TrimPrefix(spec, "v")
			}
			out = append(out, Dependent{Dir: dir, Requires: dep.Dir, Version: spec})
		}
	}
	return sortDependents(out), nil
}

// requiresPrerelease reports whether a requirement of m on a module decided to release as a
// pre-release needs a pre-release once it is pinned. A release leaves a requirement on a
// [guard.Unpinned] module at its version, so none of those counts.
func (d *decider) requiresPrerelease(m *workspace.Module) (bool, error) {
	unpinned := guard.Unpinned(*d.ws)
	for _, dep := range d.ws.Dependencies(m) {
		v := d.releasing[dep.Dir]
		if version.Channel(v) != version.Beta || unpinned[dep.Name] {
			continue
		}
		for _, r := range m.Requires {
			if r.Path != dep.Name {
				continue
			}
			needs, err := language.RequiresPrerelease(m.Language(), d.fsys, m.Dir,
				language.Require{Name: r.Path, Version: r.Version, Indirect: r.Indirect, Exact: r.Exact}, v)
			if err != nil {
				return needs, &Error{Step: StepWorkspace, Err: err}
			}
			if needs {
				return true, nil
			}
		}
	}
	return false, nil
}

// excludedRequires returns the requirements which exclude a version of releases: updated are those of
// packages that are no modules of their language, of which only the packages whose manifest head tracks are
// listed, and unmet those of installed packages.
func (d *decider) excludedRequires(head string, releases []Release) (updated, unmet []Dependent, err error) {
	languages := map[string]bool{}
	for _, r := range releases {
		languages[d.ws.Module(r.Dir).Language()] = true
	}
	tracked, err := trackedAt(d.deps.Git, head)
	if err != nil {
		return nil, nil, &Error{Step: StepGit, Err: err}
	}
	for _, l := range slices.Sorted(maps.Keys(languages)) {
		excluded, err := language.ExcludedRequires(l, d.fsys, d.cfg.Modules, d.releasing, tracked)
		if err != nil {
			return nil, nil, &Error{Step: StepWorkspace, Err: err}
		}
		for _, e := range excluded {
			dep := Dependent{Dir: e.Dir, Requires: e.Requires, Version: e.Version}
			if e.Installed {
				unmet = append(unmet, dep)
			} else {
				updated = append(updated, dep)
			}
		}
	}
	return sortDependents(updated), sortDependents(unmet), nil
}

// sortDependents orders ds by package, required module and version, and drops duplicates.
func sortDependents(ds []Dependent) []Dependent {
	slices.SortFunc(ds, func(a, b Dependent) int {
		return cmp.Or(cmp.Compare(a.Dir, b.Dir), cmp.Compare(a.Requires, b.Requires), cmp.Compare(a.Version, b.Version))
	})
	return slices.Compact(ds)
}

// decide confirms the version and notes of the module pm, which is selected, forced or
// joined by the requirements of joined, and reports false when it has no reason to release.
// A joined module and a dependent of a migrated module always have one.
func (d *decider) decide(pm plan.Module, joined []Dependent) (Release, bool, error) {
	m := d.ws.Module(pm.Dir)
	cascadeFrom := d.cascadeFrom(m)
	suggested, err := d.suggest(pm, m, joined, len(cascadeFrom) > 0)
	if err != nil {
		return Release{}, false, err
	}
	rel := Release{Dir: pm.Dir, Module: m.Name, Previous: pm.Current, Suggested: suggested, Level: pm.Level, Joined: joined}
	if rel.Reason = d.releaseReason(pm, joined, len(cascadeFrom) > 0); rel.Reason == "" {
		return Release{}, false, nil
	}

	v, err := d.confirmVersion(pm, m, suggested, d.promptReasons(pm, joined, cascadeFrom))
	if err != nil {
		return Release{}, false, err
	}
	// A valid version's major is "v" followed by digits.
	to, _ := strconv.Atoi(strings.TrimPrefix(semver.Major(v), "v"))
	// An untagged module's path is held to the same rule: a first release at v2.0.0 of a
	// path without a /v2 suffix migrates it. A module whose name pins no major never
	// migrates.
	if pinned := m.Major(); pinned != 0 && to >= 2 && to != pinned {
		if err := d.migrate(m, v, to); err != nil {
			return Release{}, false, err
		}
		m = d.ws.Module(pm.Dir)
		rel.MigratedFrom, rel.Module = rel.Module, m.Name
	}
	// A module on a beta is promoted only by a stable version.
	promotes := pm.Promotes && version.Channel(v) == version.Stable
	if rel.Reason == planfile.ReasonPromotion && !promotes {
		rel.Reason = planfile.ReasonOverride
		if len(joined) > 0 {
			rel.Reason = planfile.ReasonJoined
		}
	}
	rel.Version = v
	d.releasing[pm.Dir] = v

	section := d.notesSection(pm, m, v, promotes)
	if rel.Notes, err = d.deps.Prompter.EditNotes(pm.Dir, v, section.String()); err != nil {
		return Release{}, false, &Error{Step: StepPrompt, Err: err}
	}
	return rel, true, nil
}

// releaseReason is why pm releases, as the plan file records it, or empty when it does not.
// cascades tells whether a dependency it bumps on releases.
func (d *decider) releaseReason(pm plan.Module, joined []Dependent, cascades bool) string {
	_, forced := d.forced[pm.Dir]
	switch {
	case pm.Changed:
		return planfile.ReasonChanged
	case cascades || forced:
		return planfile.ReasonCascade
	case pm.Promotes:
		return planfile.ReasonPromotion
	case pm.Forced:
		return planfile.ReasonOverride
	case len(joined) > 0:
		return planfile.ReasonJoined
	}
	return ""
}

// promptReasons lists what the version prompt shows for why pm releases.
func (d *decider) promptReasons(pm plan.Module, joined []Dependent, cascadeFrom []string) []string {
	// A plain release covers everything since the last stable version, a beta only what is
	// new since the latest release.
	listed := pm.SinceStable
	if d.beta {
		listed = pm.Commits
	}
	var reasons []string
	for _, c := range listed {
		reasons = append(reasons, c.Subject)
	}
	if pm.Promotes {
		reasons = append(reasons, "promotes "+pm.Current)
	}
	reasons = append(reasons, cascadeFrom...)
	reasons = append(reasons, d.forced[pm.Dir]...)
	for _, j := range joined {
		reasons = append(reasons, joinSentence(j.Dir, j.Requires, j.Version, d.releasing[j.Requires]))
	}
	if pm.Forced {
		reasons = append(reasons, "forced with --force")
	}
	return reasons
}

// confirmVersion asks for the version of pm, whose module is m, and returns the answer once it is
// one the module can take.
func (d *decider) confirmVersion(pm plan.Module, m *workspace.Module, suggested string, reasons []string) (string, error) {
	current := cmp.Or(pm.Current, untaggedBase)
	v, err := d.deps.Prompter.ConfirmVersion(pm.Dir, prompt.Version{
		Current:   current,
		Stable:    cmp.Or(pm.Stable, untaggedBase),
		Floor:     version.Core(pm.Current),
		Suggested: suggested,
		Beta:      d.beta,
	}, reasons)
	if err != nil {
		return "", &Error{Step: StepPrompt, Err: err}
	}
	if err := version.Validate(current, v); err != nil {
		return "", &Error{Step: StepVersion, Err: fmt.Errorf("version of %s: %w", pm.Dir, err)}
	}
	if d.beta && version.Channel(v) != version.Beta {
		return "", &Error{Step: CodeUsage, Err: fmt.Errorf(
			"version of %s: %s is stable and --beta releases pre-releases only: pass one such as %s, or release without --beta",
			pm.Dir, v, suggested)}
	}
	// History leaves out some tags, such as a pre-release of another branch, so one passes the checks
	// above, and publishing the merged plan would refuse it as a whole.
	tag := m.Config.TagPrefix + v
	tags, err := d.deps.Git.Tags(m.Config.TagPrefix)
	if err != nil {
		return "", &Error{Step: StepGit, Err: err}
	}
	if slices.ContainsFunc(tags, func(t git.Tag) bool { return t.Name == tag }) {
		return "", &Error{Step: StepVersion, Err: fmt.Errorf(
			"version of %s: %s is already tagged: pass --bump %s=<version> with a version that is free",
			pm.Dir, tag, pm.Dir)}
	}
	return v, nil
}

// notesSection builds the notes of pm at v, whose module is m. promotes tells whether v promotes
// the module from a beta.
func (d *decider) notesSection(pm plan.Module, m *workspace.Module, v string, promotes bool) notes.Section {
	// The notes of a stable version list everything since the last stable one, those of a
	// pre-release, even of a promotable module, what is new since the latest release.
	listed := pm.SinceStable
	if version.Channel(v) == version.Beta {
		listed = pm.Commits
	}
	msgs := make([]commits.Message, len(listed))
	shas := make([]string, len(listed))
	for i, c := range listed {
		msgs[i] = commits.Parse(c.Subject, c.Body)
		shas[i] = c.SHA
	}
	section := notes.Generate(v, d.date, msgs, shas)
	if pm.Forced && !pm.Changed && !promotes {
		line := "- Forced release"
		if pm.Current != "" {
			line += "; no changes since " + pm.Current
		}
		section.Other = append(section.Other, line)
	}
	for _, dep := range d.ws.Dependencies(m) {
		if dv, ok := d.releasing[dep.Dir]; ok {
			section.Other = append(section.Other, "- Require "+dep.Name+" "+dv)
		}
	}
	empty := len(slices.Concat(section.Breaking, section.Features, section.Fixes, section.Other)) == 0
	// Only a module on a beta releases with nothing to list: any other has commits, a forced
	// release line or a requirement line.
	if empty && pm.Promotes {
		line := "- No changes since " + pm.Current
		if promotes {
			line = "- Promotes " + pm.Current
			if pm.Stable != "" {
				line += "; no changes since " + pm.Stable
			}
		}
		section.Other = append(section.Other, line)
	}
	return section
}

// suggest returns the version proposed for pm, whose module is m and which the requirements of
// joined make join the release and which cascaded reports a bump_on dependency's release
// cascades to: the plan's target, or its next pre-release.
func (d *decider) suggest(pm plan.Module, m *workspace.Module, joined []Dependent, cascaded bool) (string, error) {
	target := pm.Target
	// A module never released that only a migration makes release is suggested a patch of
	// nothing rather than its initial version.
	if pm.Current == "" && pm.Next == "" && len(joined) == 0 && !cascaded {
		target = "v0.0.1"
	}
	beta := d.beta || slices.ContainsFunc(joined, func(j Dependent) bool { return version.Channel(d.releasing[j.Requires]) == version.Beta })
	var err error
	if !beta {
		beta, err = d.requiresPrerelease(m)
	}
	if beta {
		return version.NextBeta(pm.Current, target), err
	}
	return target, err
}

// unreleased returns the direct dependents of the forced modules, which always release, that
// do not release themselves, with the version of the forced module each one requires.
func (d *decider) unreleased(forced []string) []Dependent {
	var out []Dependent
	for _, dir := range forced {
		m := d.ws.Module(dir)
		for _, dep := range d.ws.DirectDependents(m) {
			if _, ok := d.releasing[dep.Dir]; ok {
				continue
			}
			for _, r := range dep.Requires {
				if r.Path == m.Name && r.Exact {
					out = append(out, Dependent{Dir: dep.Dir, Requires: dir, Version: r.Version})
				}
			}
		}
	}
	return sortDependents(out)
}

// migrate confirms and applies the migration of m to major version to, which its release at
// v enters. The migrated files join d.changes and d.fsys, d.ws is reloaded from them, and
// every module requiring m is forced to release.
func (d *decider) migrate(m *workspace.Module, v string, to int) error {
	dependents := d.ws.DirectDependents(m)
	question := fmt.Sprintf("migrate %s to /v%d and update %d dependents?", m.Dir, to, len(dependents))
	confirm := d.deps.Prompter.Confirm
	if mc, ok := d.deps.Prompter.(migrationConfirmer); ok {
		confirm = func(q string) (bool, error) { return mc.ConfirmMigration(m.Dir, q) }
	}
	ok, err := confirm(question)
	if err != nil {
		return &Error{Step: StepPrompt, Err: err}
	}
	if !ok {
		return &Error{Step: StepMigrate, Err: fmt.Errorf(
			"version of %s: %s enters major version %d, which changes the module path %s, and the migration was declined",
			m.Dir, v, to, m.Name)}
	}

	changes, err := major.Migrate(d.fsys, d.ws, m.Dir, to)
	var ws *workspace.Workspace
	if err == nil {
		pinMigrated(changes, v)
		for _, c := range changes {
			d.record(c)
		}
		ws, err = workspace.Load(d.fsys, d.cfg)
	}
	if err != nil {
		return &Error{Step: StepMigrate, Err: fmt.Errorf("migrate %s to major version %d: %w", m.Dir, to, err)}
	}
	d.ws = ws
	newPath := ws.Module(m.Dir).Name
	for _, dep := range dependents {
		d.forced[dep.Dir] = append(d.forced[dep.Dir], fmt.Sprintf("requires %s, migrated from %s to release as %s", newPath, m.Name, v))
	}
	return nil
}

// pinMigrated sets every require of the migrated module's new path in the go.mod files of
// changes to v, the version the migrated module releases as. [major.Migrate] keeps the
// version each dependent required, whose major disagrees with the new path, so its go.mod
// does not parse until the version is set. The migrated module's go.mod comes first in
// changes and declares the new path. A go.mod that still does not parse is left as it is,
// for loading the workspace to report.
func pinMigrated(changes []major.Change, v string) {
	newPath := modfile.ModulePath(changes[0].After)
	fix := func(p, ver string) (string, error) {
		if p == newPath {
			return v, nil
		}
		return ver, nil
	}
	for i, c := range changes {
		if path.Base(c.File) != "go.mod" {
			continue
		}
		if f, err := modfile.Parse(c.File, c.After, fix); err == nil {
			changes[i].After = modfile.Format(f.Syntax)
		}
	}
}

// record adds c to the migrations' changes. A file an earlier migration changed keeps its
// working-tree content as Before and takes c's content as After.
func (d *decider) record(c major.Change) {
	d.fsys.files[c.File] = c.After
	if i, ok := d.at[c.File]; ok {
		d.changes[i].After = c.After
		return
	}
	d.at[c.File] = len(d.changes)
	d.changes = append(d.changes, c)
}

// overlay is a working tree whose files read as files maps them, and as the working tree
// holds them otherwise. Directory listings are the working tree's: the files it maps exist
// there.
type overlay struct {
	fs.FS
	files map[string][]byte
}

// ReadFile returns the content files maps name to, or its content in the working tree.
func (o overlay) ReadFile(name string) ([]byte, error) {
	if data, ok := o.files[name]; ok {
		return bytes.Clone(data), nil
	}
	return fs.ReadFile(o.FS, name)
}
