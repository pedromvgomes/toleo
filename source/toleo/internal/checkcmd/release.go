package checkcmd

import (
	"fmt"
	"slices"

	"github.com/pedromvgomes/toleo/internal/git"
	"github.com/pedromvgomes/toleo/internal/history"
	"github.com/pedromvgomes/toleo/internal/plan"
	"github.com/pedromvgomes/toleo/internal/planfile"
	"github.com/pedromvgomes/toleo/internal/version"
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

// changedNotPlanned reports every module that releases at HEAD, changed,
// cascading or on a beta, which the plan file neither releases nor skips. A plan
// that releases a pre-release is a beta's, which promotes nothing, so a module
// on a beta releases under it only when changed or cascading. On the release
// branch, or with --strict, that is an error; elsewhere the plan is not yet
// expected to cover every change, so it is information. Without a plan file
// there is nothing to compare: off the release branch that is the usual state,
// and on it [planInvalid] reports the missing file.
//
// For a module the plan releases, the commits that touch the plan file do not count: they hold
// what the release itself wrote in the module, which would cascade from a module that only
// joined, and [treeDrift] holds its content. For every other module
// [history.LeaveOutReleaseWrites] decides which of their files count.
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
	covered := map[string]bool{}
	channel := version.Stable
	for _, r := range f.Releases {
		covered[r.Path] = true
		if version.Channel(r.Version) == version.Beta {
			channel = version.Beta
		}
	}
	for i, hm := range hist.Modules {
		if covered[hm.Dir] {
			hist.Modules[i].Commits = slices.DeleteFunc(hm.Commits, func(commit git.Commit) bool {
				return hist.ReleaseWrites[commit.SHA] != nil
			})
		}
	}
	for _, s := range f.Skipped {
		covered[s.Path] = true
	}
	sev := Info
	if c.Release || c.Strict {
		sev = Error
	}
	var out []Finding
	for _, pm := range plan.ComputeForced(*c.Workspace, c.Config, hist, channel, nil).Modules {
		if covered[pm.Dir] || pm.Bump == version.None {
			continue
		}
		why := "changed since its latest release"
		switch {
		case pm.Changed:
		case pm.Cascade:
			why = "cascades from a bump_on dependency since its latest release"
		default:
			why = "is on a beta (" + pm.Current + ")"
		}
		out = append(out, Finding{
			Severity: sev,
			Module:   pm.Dir,
			Message:  why + " but is neither released nor skipped by " + planfile.FileName,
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
