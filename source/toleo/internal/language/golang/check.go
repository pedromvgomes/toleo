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
// guardrails. The units with a version release together as those versions in
// this plan, and their requires are judged against them; each unit without
// one is judged as if it alone were tagged now. The tree is loaded once.
func (Stages) Check(req language.CheckRequest) []language.Violation {
	units := supported(req.Units)
	if len(units) == 0 {
		return nil
	}
	ws, err := workspace.Load(req.FS, req.Config)
	if err != nil {
		return []language.Violation{{ID: IDWorkspace, Module: units[0].Dir, Detail: err.Error()}}
	}
	unpinned := guard.Unpinned(*ws)
	releasing := map[string]string{}
	var out []language.Violation
	judge := func(releasing map[string]string) {
		for _, v := range guard.CheckUnpinned(*ws, releasing, req.Tags, unpinned) {
			out = append(out, language.Violation(v))
		}
	}
	for _, u := range units {
		if u.Version == "" {
			judge(map[string]string{u.Dir: ""})
			continue
		}
		releasing[u.Dir] = u.Version
	}
	if len(releasing) > 0 {
		judge(releasing)
	}
	return out
}
