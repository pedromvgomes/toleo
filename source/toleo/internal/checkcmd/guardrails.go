package checkcmd

import (
	goversion "go/version"
	"strings"

	"github.com/pedromvgomes/toleo/internal/language"
	"github.com/pedromvgomes/toleo/internal/planfile"
	"github.com/pedromvgomes/toleo/internal/workspace"
)

// IDReleaseGuardrails names the check that runs the release guardrails of each
// language. Its findings carry the ID of the violation instead.
const IDReleaseGuardrails = "release-guardrails"

// goDirectiveLowerID is the id of the guardrail that [IDGoDirectiveLower] also
// reports.
const goDirectiveLowerID = "go-directive-lower"

// releaseGuardrails runs the check stage of every language over the
// workspace's manifests, as an error-severity finding per violation with the
// violation's ID, module and detail. On the release branch the releasing
// modules are those of the plan file, at their planned versions; a missing or
// unreadable plan is the plan check's finding, so there is nothing to judge.
// Elsewhere every module is judged as if it alone were tagged now, so a require
// is checked against the tags that exist and none is planned.
//
// A go-directive-lower violation is reported only where the built-in
// go-directive-lower check would not: that check judges a require at error
// severity when both go directives are valid, so a second finding would
// repeat it, but it skips a module without a go directive, which the guard
// judges as go 1.16.
func releaseGuardrails(c *Context) ([]Finding, error) {
	tags, err := tagVersions(c)
	if err != nil {
		return nil, err
	}
	var violations []language.Violation
	if c.Release {
		f, err := planfile.Read(c.FS)
		if err != nil {
			return nil, nil
		}
		var units []language.Unit
		for _, r := range f.Releases {
			m := c.Workspace.Module(r.Path)
			if m == nil {
				continue
			}
			u := m.Unit(r.Version)
			u.Level = r.Level
			units = append(units, u)
		}
		violations, err = check(c, units, tags)
		if err != nil {
			return nil, err
		}
	} else {
		var units []language.Unit
		for _, m := range c.Workspace.Modules {
			units = append(units, m.Unit(""))
		}
		if violations, err = check(c, units, tags); err != nil {
			return nil, err
		}
	}
	var out []Finding
	for _, v := range violations {
		if v.ID == goDirectiveLowerID && builtInReports(c.Workspace, v) {
			continue
		}
		out = append(out, Finding{ID: v.ID, Severity: Error, Module: v.Module, Message: v.Detail})
	}
	return out, nil
}

// check runs the check stage of the language of each of units.
func check(c *Context, units []language.Unit, tags map[string][]string) ([]language.Violation, error) {
	var out []language.Violation
	for _, g := range language.GroupBy(units, func(u language.Unit) string { return u.Language }) {
		stages, err := language.RequireStages(g.Language)
		if err != nil {
			return nil, err
		}
		out = append(out, stages.Check(language.CheckRequest{FS: c.FS, Config: c.Config, Units: g.Items, Tags: tags})...)
	}
	return out, nil
}

// builtInReports reports whether the built-in go-directive-lower check
// reports v: its module and the workspace module the violation names both
// carry a valid go directive.
func builtInReports(ws *workspace.Workspace, v language.Violation) bool {
	for _, e := range ws.Edges {
		if e.Dependent.Dir == v.Module && strings.HasSuffix(v.Detail, " of "+e.Dependency.Name) &&
			goversion.IsValid("go"+e.Dependent.GoVersion) && goversion.IsValid("go"+e.Dependency.GoVersion) {
			return true
		}
	}
	return false
}

// tagVersions returns, per module directory, the versions the module is
// tagged at.
func tagVersions(c *Context) (map[string][]string, error) {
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
