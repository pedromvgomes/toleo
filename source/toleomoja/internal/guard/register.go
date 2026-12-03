package guard

import (
	goversion "go/version"
	"strings"
	"sync"

	"github.com/toleomoja/toleomoja/internal/checkcmd"
	"github.com/toleomoja/toleomoja/internal/planfile"
	"github.com/toleomoja/toleomoja/internal/workspace"
)

// CheckID names the check [Register] adds. Its findings carry the ID of the
// violation instead.
const CheckID = "release-guardrails"

var registerOnce sync.Once

// Register adds the guardrails to "toleomoja check" as an error-severity check,
// once however often it is called. Each [Violation] is one finding with the
// violation's ID, module and detail. [GoDirectiveLower] is reported only where
// the built-in go-directive-lower check of "toleomoja check" would not: that
// check judges a require at error severity when both go directives are valid,
// so a second finding would repeat it, but it skips a module without a go
// directive, which the guard judges as go 1.16.
func Register() {
	registerOnce.Do(func() {
		checkcmd.Register(checkcmd.Check{ID: CheckID, Run: run})
	})
}

// run judges the workspace's go.mod files. On the release branch the
// releasing modules are those of the plan file, at their planned versions; a
// missing or unreadable plan is the plan check's finding, so there is nothing
// to judge. Elsewhere every module is judged as if it alone were tagged now,
// so a require is checked against the tags that exist and none is planned.
func run(c *checkcmd.Context) ([]checkcmd.Finding, error) {
	tags, err := tagVersions(c)
	if err != nil {
		return nil, err
	}
	var violations []Violation
	if c.Release {
		f, err := planfile.Read(c.FS)
		if err != nil {
			return nil, nil
		}
		releasing := map[string]string{}
		for _, r := range f.Releases {
			releasing[r.Path] = r.Version
		}
		violations = CheckUnpinned(*c.Workspace, releasing, tags, Unpinned(*c.Workspace))
	} else {
		for _, m := range c.Workspace.Modules {
			violations = append(violations, Check(*c.Workspace, map[string]string{m.Dir: ""}, tags)...)
		}
	}
	var out []checkcmd.Finding
	for _, v := range violations {
		if v.ID == GoDirectiveLower && builtInReports(c.Workspace, v) {
			continue
		}
		out = append(out, checkcmd.Finding{ID: v.ID, Severity: checkcmd.Error, Module: v.Module, Message: v.Detail})
	}
	return out, nil
}

// builtInReports reports whether the built-in go-directive-lower check
// reports v: its module and the workspace module the violation names both
// carry a valid go directive.
func builtInReports(ws *workspace.Workspace, v Violation) bool {
	for _, e := range ws.Edges {
		if e.Dependent.Dir == v.Module && strings.HasSuffix(v.Detail, " of "+e.Dependency.Path) &&
			goversion.IsValid("go"+e.Dependent.GoVersion) && goversion.IsValid("go"+e.Dependency.GoVersion) {
			return true
		}
	}
	return false
}

// tagVersions returns, per module directory, the versions the module is
// tagged at.
func tagVersions(c *checkcmd.Context) (map[string][]string, error) {
	tags := map[string][]string{}
	for _, m := range c.Workspace.Modules {
		found, err := c.Git.Tags(m.Config.TagPrefix)
		if err != nil {
			return nil, err
		}
		for _, t := range found {
			tags[m.Dir] = append(tags[m.Dir], strings.TrimPrefix(t.Name, m.Config.TagPrefix))
		}
	}
	return tags, nil
}
