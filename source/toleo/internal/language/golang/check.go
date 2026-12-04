package golang

import (
	"github.com/pedromvgomes/toleo/internal/guard"
	"github.com/pedromvgomes/toleo/internal/language"
	"github.com/pedromvgomes/toleo/internal/workspace"
)

// IDWorkspace is the id of the violation reported when the tree the guardrails
// are asked about cannot be loaded as a workspace.
const IDWorkspace = "workspace-unreadable"

// Check judges the go.mod of every Go unit of req against the release
// guardrails. A unit with a version releases as it in this plan, and the
// requires of the other units are judged against it; a unit without one is
// judged as if it alone were tagged now.
func (Stages) Check(req language.CheckRequest) []language.Violation {
	units := supported(req.Units)
	if len(units) == 0 {
		return nil
	}
	ws, err := workspace.Load(req.FS, req.Config)
	if err != nil {
		return []language.Violation{{ID: IDWorkspace, Module: units[0].Dir, Detail: err.Error()}}
	}
	releasing := map[string]string{}
	for _, u := range units {
		releasing[u.Dir] = u.Version
	}
	var out []language.Violation
	for _, v := range guard.CheckUnpinned(*ws, releasing, req.Tags, guard.Unpinned(*ws)) {
		out = append(out, language.Violation(v))
	}
	return out
}
