package checkcmd

import (
	"fmt"
	"slices"

	"github.com/pedromvgomes/toleo/internal/git"
	"github.com/pedromvgomes/toleo/internal/history"
	"github.com/pedromvgomes/toleo/internal/plan"
	"github.com/pedromvgomes/toleo/internal/planfile"
)

// The stable ids of the release checks.
const (
	IDPlanInvalid       = "plan-invalid"
	IDChangedNotPlanned = "changed-not-planned"
	IDTreeDrift         = "tree-drift"
)

func init() {
	Register(Check{ID: IDPlanInvalid, Release: true, Run: planInvalid})
	Register(Check{ID: IDChangedNotPlanned, Run: changedNotPlanned})
	Register(Check{ID: IDTreeDrift, Release: true, Run: treeDrift})
	Register(Check{ID: IDReleaseGuardrails, Run: releaseGuardrails})
}

// readPlan returns the plan file of c, and false when it is missing or does
// not parse. Those are [planInvalid]'s findings; the checks that compare the
// plan with the repository have nothing to compare without one.
func readPlan(c *Context) (planfile.File, bool) {
	f, err := planfile.Read(c.FS)
	return f, err == nil
}

// planInvalid reports a plan file that is missing, does not parse or does not
// agree with the workspace, one finding per problem.
func planInvalid(c *Context) ([]Finding, error) {
	f, err := planfile.Read(c.FS)
	if err != nil {
		return []Finding{{Severity: Error, Message: err.Error()}}, nil
	}
	// Validate joins its problems with errors.Join, so any error it returns
	// unwraps to the list of them.
	joined, ok := planfile.Validate(f, c.Workspace).(interface{ Unwrap() []error })
	if !ok {
		return nil, nil
	}
	var out []Finding
	for _, e := range joined.Unwrap() {
		out = append(out, Finding{Severity: Error, Message: e.Error()})
	}
	return out, nil
}

// changedNotPlanned reports every module that releases at HEAD, changed or
// cascading, which the plan file neither releases nor skips. On the release
// branch, or with --strict, that is an error; elsewhere the plan is not yet
// expected to cover every change, so it is information. Without a plan file
// there is nothing to compare: off the release branch that is the usual state,
// and on it [planInvalid] reports the missing file.
//
// The commits that touch the plan file do not count, since the commit that writes a plan also
// writes what the release needs outside the modules it releases: the plan itself, lockfiles and
// the ranges of packages that are no modules of their language, all of which can lie in a module the plan rightly
// leaves out. The content of the released modules is held by [treeDrift]. The limit is that a
// change to an unplanned module amended into the commit that writes the plan is not reported.
func changedNotPlanned(c *Context) ([]Finding, error) {
	f, ok := readPlan(c)
	if !ok {
		return nil, nil
	}
	head, err := c.Git.ResolveRev("HEAD")
	var hist history.History
	if err == nil {
		hist, err = history.Collect(c.Git, *c.Workspace, head)
	}
	if err != nil {
		return nil, err
	}
	for i := range hist.Modules {
		hist.Modules[i].Commits = slices.DeleteFunc(hist.Modules[i].Commits, func(commit git.Commit) bool {
			return slices.Contains(commit.Files, planfile.FileName)
		})
	}
	covered := map[string]bool{}
	for _, r := range f.Releases {
		covered[r.Path] = true
	}
	for _, s := range f.Skipped {
		covered[s.Path] = true
	}
	sev := Info
	if c.Release || c.Strict {
		sev = Error
	}
	var out []Finding
	for _, pm := range plan.Compute(*c.Workspace, c.Config, hist).Modules {
		if covered[pm.Dir] || (!pm.Changed && !pm.Cascade) {
			continue
		}
		why := "changed"
		if !pm.Changed {
			why = "cascades from a bump_on dependency"
		}
		out = append(out, Finding{
			Severity: sev,
			Module:   pm.Dir,
			Message:  why + " since its latest release but is neither released nor skipped by " + planfile.FileName,
		})
	}
	return out, nil
}

// treeDrift reports every planned module whose directory's tree at HEAD is not
// the tree the plan recorded: the module changed after it was planned, so the
// release would tag content nobody planned. A release naming a directory that
// is not a workspace module is [planInvalid]'s finding.
func treeDrift(c *Context) ([]Finding, error) {
	f, ok := readPlan(c)
	if !ok {
		return nil, nil
	}
	var out []Finding
	for _, r := range f.Releases {
		if c.Workspace.Module(r.Path) == nil {
			continue
		}
		tree, err := c.Git.TreeHash("HEAD", r.Path)
		if err != nil {
			return nil, err
		}
		if tree != r.Tree {
			out = append(out, Finding{
				Severity: Error,
				Module:   r.Path,
				Message:  fmt.Sprintf("tree %s at HEAD differs from the planned tree %s", tree, r.Tree),
			})
		}
	}
	return out, nil
}
