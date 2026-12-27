// Package publish makes the repository agree with its merged release plan: it
// tags every version the plan at HEAD calls for that has no tag yet, on the
// commit that merged the plan, in dependency-level order.
//
// [Determine] decides what there is to tag and refuses a release that is not
// fit to be tagged. It reads the plan from the working tree and everything
// else from git at the release commit, so every decision can be tested
// against a fake git.
package publish

import (
	"cmp"
	"fmt"
	"io/fs"
	"slices"
	"strings"

	"golang.org/x/mod/semver"

	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/forge"
	"github.com/pedromvgomes/toleo/internal/git"
	"github.com/pedromvgomes/toleo/internal/language"
	"github.com/pedromvgomes/toleo/internal/output"
	"github.com/pedromvgomes/toleo/internal/planfile"
	"github.com/pedromvgomes/toleo/internal/platform/githubactions"
	"github.com/pedromvgomes/toleo/internal/version"
	"github.com/pedromvgomes/toleo/internal/workspace"
)

// The codes of the errors [Determine] returns. They are stable, so a command
// passes them on as its error codes.
const (
	// CodePlan is a plan file that does not parse or does not agree with the
	// workspace at the release commit.
	CodePlan = "plan"
	// CodeConfig is a configuration at the release commit that is missing or
	// invalid.
	CodeConfig = "config"
	// CodeWorkspace is a workspace at the release commit that cannot be
	// loaded, validated or ordered.
	CodeWorkspace = "workspace"
	// CodeGit is a git query that fails.
	CodeGit = "git"
	// CodeBranch is a release commit that the release branch does not reach.
	CodeBranch = "branch"
	// CodeDrift is a pending module whose tree at the release commit is not
	// the tree the plan recorded.
	CodeDrift = "drift"
	// CodeGuard is a go.mod at the release commit that violates a guardrail.
	CodeGuard = "guard"
	// CodeTagConflict is a planned tag that exists at a commit other than the
	// release commit.
	CodeTagConflict = "tag-conflict"
	// CodeShipContract is a pending pre-release that the ship workflow at HEAD
	// does not handle.
	CodeShipContract = githubactions.CodeShipContract
)

// DefaultBranch is the branch the release commit must be on when
// [Options.Branch] is empty.
const DefaultBranch = "main"

// Deps are what [Determine] reads the repository through.
type Deps struct {
	// FS is the repository's working tree at HEAD, rooted at the repository
	// root. Only the plan file is read from it.
	FS fs.FS
	// Git is the repository's git.
	Git git.Git
}

// Options configure [Determine].
type Options struct {
	// Branch is the revision the release commit must be reachable from,
	// [DefaultBranch] when empty.
	Branch string
}

// Result is what the plan at HEAD calls for.
type Result struct {
	// Commit is the release commit: the last commit reachable from HEAD that
	// touched the plan file. It is empty when there is no plan file or the
	// plan releases nothing.
	Commit string `json:"commit"`
	// Releases are the plan's releases ordered by level, then path, which is
	// the order they are tagged in. It is empty, never null, when there are
	// none.
	Releases []Release `json:"releases"`
	// Config is the configuration at Commit.
	Config config.Config `json:"-"`
	// Workspace is the workspace at Commit, nil when Commit is empty.
	Workspace *workspace.Workspace `json:"-"`
}

// Release is one planned release and the state of its tag.
type Release struct {
	// Path is the module directory, relative to the repository root.
	Path string `json:"path"`
	// Module is the module path its go.mod declares.
	Module string `json:"module"`
	// Previous is the module's latest version before this release, empty for
	// a first release.
	Previous string `json:"previous"`
	// Version is the version being released.
	Version string `json:"version"`
	// Level is the module's release level.
	Level int `json:"level"`
	// Tag is the full tag name: the module's tag prefix followed by Version.
	Tag string `json:"tag"`
	// Tagged is true when Tag exists, which is always at the release commit:
	// a tag elsewhere is refused with [CodeTagConflict].
	Tagged bool `json:"tagged"`
	// Channel is [version.Stable] or [version.Beta], as Version calls for.
	Channel string `json:"channel"`
	// Latest is true when Version is stable and no tag of the module holds a
	// higher stable version, of any major.
	Latest bool `json:"latest"`
}

// marks is how the GitHub Release of r is presented.
func (r Release) marks() forge.Marks {
	return forge.Marks{Prerelease: r.Channel == version.Beta, Latest: r.Latest}
}

// Pending returns the releases whose tag does not exist yet, in level order.
// The result is nil when nothing is pending.
func (r Result) Pending() []Release {
	var out []Release
	for _, rel := range r.Releases {
		if !rel.Tagged {
			out = append(out, rel)
		}
	}
	return out
}

// Determine reads the plan at HEAD and decides which of its releases still
// need a tag. A missing plan file or a plan that releases nothing has nothing
// to release, and so does a plan whose every tag exists at the release commit.
//
// Otherwise it refuses, with an [*output.Error] carrying one of the Code
// constants, a release commit that o.Branch does not reach; a plan that does
// not agree with the workspace at the release commit; a planned tag that
// exists at another commit; and, when anything is pending, any pending module
// whose tree at the release commit differs from the plan's, naming every such
// module, and any guardrail violation of the planned versions at the release
// commit. A single refusal refuses the whole release.
func Determine(d Deps, o Options) (Result, error) {
	f, err := planfile.Read(d.FS)
	if planfile.IsNoPlan(err) {
		return Result{Releases: []Release{}}, nil
	}
	if err != nil {
		return Result{}, &output.Error{Code: CodePlan, Message: err.Error()}
	}
	if len(f.Releases) == 0 {
		return Result{Releases: []Release{}}, nil
	}

	commit, err := d.Git.LastCommitTouching(planfile.FileName, "HEAD")
	if err != nil {
		return Result{}, gitError(err)
	}
	branch := cmp.Or(o.Branch, DefaultBranch)
	onBranch, err := d.Git.IsAncestor(commit, branch)
	if err != nil {
		return Result{}, gitError(err)
	}
	if !onBranch {
		return Result{}, &output.Error{Code: CodeBranch, Message: fmt.Sprintf(
			"the release commit %s is not on %s: publish runs on %s after the release pull request merges", commit, branch, branch)}
	}

	cfg, ws, err := loadAt(d.Git, commit)
	if err != nil {
		return Result{}, err
	}
	if err := planfile.Validate(f, ws); err != nil {
		return Result{}, &output.Error{Code: CodePlan, Message: fmt.Sprintf("%s at %s: %v", planfile.FileName, commit, err)}
	}
	tags, err := allTags(d.Git, ws)
	if err != nil {
		return Result{}, gitError(err)
	}

	res := Result{Commit: commit, Releases: releases(f, ws, tags), Config: cfg, Workspace: ws}
	if err := conflicts(res, tags); err != nil {
		return Result{}, err
	}
	pending := res.Pending()
	if len(pending) == 0 {
		return res, nil
	}
	if err := drift(d.Git, commit, f, pending); err != nil {
		return Result{}, err
	}
	if err := guardrails(d.Git, commit, cfg, f, ws, tags); err != nil {
		return Result{}, err
	}
	return res, nil
}

// checkShip refuses the pre-releases of pending when the ship workflow does
// not handle channels, as [githubactions.ShipRefusal] decides. The workflow is
// read at HEAD, not at the release commit, so a later commit that fixes it
// lets the pipeline run again.
func checkShip(g git.Git, pending []Release) error {
	var betas []string
	for _, r := range pending {
		if r.Channel == version.Beta {
			betas = append(betas, r.Path+" "+r.Version)
		}
	}
	msg, err := githubactions.ShipRefusal(git.FS(g, "HEAD"), betas)
	if err != nil {
		return gitError(err)
	}
	if msg != "" {
		return &output.Error{Code: CodeShipContract, Message: msg}
	}
	return nil
}

// gitError gives a failing git query its code.
func gitError(err error) error {
	return &output.Error{Code: CodeGit, Message: err.Error()}
}

// loadAt loads the configuration and the workspace as commit holds them.
func loadAt(g git.Git, commit string) (config.Config, *workspace.Workspace, error) {
	data, err := g.ShowFile(commit, config.FileName)
	if err != nil {
		return config.Config{}, nil, &output.Error{Code: CodeConfig, Message: fmt.Sprintf("read %s at %s: %v", config.FileName, commit, err)}
	}
	cfg, err := config.Parse(data)
	if err != nil {
		return config.Config{}, nil, &output.Error{Code: CodeConfig, Message: err.Error()}
	}
	ws, err := workspace.Load(git.FS(g, commit), cfg)
	if err == nil {
		err = ws.Validate()
	}
	if err == nil {
		_, err = ws.Levels()
	}
	if err != nil {
		return config.Config{}, nil, &output.Error{Code: CodeWorkspace, Message: err.Error()}
	}
	return cfg, ws, nil
}

// allTags returns, per module directory, the module's tags.
func allTags(g git.Git, ws *workspace.Workspace) (map[string][]git.Tag, error) {
	out := map[string][]git.Tag{}
	for _, m := range ws.Modules {
		found, err := g.Tags(m.Config.TagPrefix)
		if err != nil {
			return nil, err
		}
		out[m.Dir] = found
	}
	return out, nil
}

// releases returns the releases of f in level order, each marked tagged when
// its tag exists. f is valid against ws, so every release names a module of
// ws.
func releases(f planfile.File, ws *workspace.Workspace, tags map[string][]git.Tag) []Release {
	prefix := func(dir string) string { return ws.Module(dir).Config.TagPrefix }
	var names []string
	for _, found := range tags {
		for _, t := range found {
			names = append(names, t.Name)
		}
	}
	pending := map[string]bool{}
	for _, r := range planfile.Pending(f, names, prefix) {
		pending[r.Path] = true
	}
	out := []Release{}
	for _, r := range f.Releases {
		channel := version.Channel(r.Version)
		out = append(out, Release{
			Channel:  channel,
			Latest:   channel == version.Stable && !stableAbove(tags[r.Path], prefix(r.Path), r.Version),
			Path:     r.Path,
			Module:   r.Module,
			Previous: r.Previous,
			Version:  r.Version,
			Level:    r.Level,
			Tag:      prefix(r.Path) + r.Version,
			Tagged:   !pending[r.Path],
		})
	}
	slices.SortStableFunc(out, func(a, b Release) int {
		return cmp.Or(cmp.Compare(a.Level, b.Level), cmp.Compare(a.Path, b.Path))
	})
	return out
}

// stableAbove reports whether tags, those of the module with tag prefix prefix,
// hold a stable version higher than v. A tag counts only when what follows the
// prefix is a canonical semantic version, which floating tags such as "v1" and
// the tags of a module nested under the prefix are not.
func stableAbove(tags []git.Tag, prefix, v string) bool {
	return slices.ContainsFunc(tags, func(t git.Tag) bool {
		have := strings.TrimPrefix(t.Name, prefix)
		return semver.IsValid(have) && semver.Canonical(have) == have &&
			version.Channel(have) == version.Stable && semver.Compare(have, v) > 0
	})
}

// conflicts refuses every tagged release of res whose tag points at a commit
// other than the release commit: that version was released from other content
// than the plan's.
func conflicts(res Result, tags map[string][]git.Tag) error {
	var problems []string
	for _, r := range res.Releases {
		if !r.Tagged {
			continue
		}
		i := slices.IndexFunc(tags[r.Path], func(t git.Tag) bool { return t.Name == r.Tag })
		if at := tags[r.Path][i].Commit; at != res.Commit {
			problems = append(problems, fmt.Sprintf("%s exists at %s", r.Tag, at))
		}
	}
	if len(problems) > 0 {
		return &output.Error{Code: CodeTagConflict, Message: fmt.Sprintf(
			"tags exist at a commit other than the release commit %s: %s", res.Commit, strings.Join(problems, "; "))}
	}
	return nil
}

// drift refuses the release when any pending module's tree at commit is not
// the tree f recorded for it, naming every such module.
func drift(g git.Git, commit string, f planfile.File, pending []Release) error {
	planned := map[string]string{}
	for _, r := range f.Releases {
		planned[r.Path] = r.Tree
	}
	var problems []string
	for _, r := range pending {
		tree, err := g.TreeHash(commit, r.Path)
		if err != nil {
			return gitError(err)
		}
		if tree != planned[r.Path] {
			problems = append(problems, fmt.Sprintf("%s has tree %s, the plan recorded %s", r.Path, tree, planned[r.Path]))
		}
	}
	if len(problems) > 0 {
		return &output.Error{Code: CodeDrift, Message: fmt.Sprintf(
			"modules changed after they were planned, so nothing is tagged: %s", strings.Join(problems, "; "))}
	}
	return nil
}

// guardrails refuses the release when a manifest of a planned module violates a
// guardrail, judged by the check stage of its language with the plan's versions as the
// releasing ones. The manifests are read at commit.
func guardrails(g git.Git, commit string, cfg config.Config, f planfile.File, ws *workspace.Workspace, tags map[string][]git.Tag) error {
	versions := map[string][]string{}
	for _, m := range ws.Modules {
		for _, t := range tags[m.Dir] {
			versions[m.Dir] = append(versions[m.Dir], strings.TrimPrefix(t.Name, m.Config.TagPrefix))
		}
	}
	var units []language.Unit
	for _, r := range f.Releases {
		u := ws.Module(r.Path).Unit(r.Version)
		u.Name, u.Level = r.Module, r.Level
		units = append(units, u)
	}
	var violations []language.Violation
	for _, grp := range language.GroupBy(units, func(u language.Unit) string { return u.Language }) {
		stages, err := language.RequireStages(grp.Language)
		if err != nil {
			return err
		}
		violations = append(violations, stages.Check(language.CheckRequest{FS: git.FS(g, commit), Config: cfg, Units: grp.Items, Tags: versions})...)
	}
	if len(violations) == 0 {
		return nil
	}
	problems := make([]string, len(violations))
	for i, v := range violations {
		problems[i] = fmt.Sprintf("[%s] %s: %s", v.ID, v.Module, v.Detail)
	}
	return &output.Error{Code: CodeGuard, Message: "guardrails fail, so nothing is tagged: " + strings.Join(problems, "; ")}
}
