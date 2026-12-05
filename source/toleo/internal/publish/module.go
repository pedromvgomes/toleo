package publish

import (
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/pedromvgomes/toleo/internal/output"
)

// CodeRequirement is a --module run whose module has a transitive requirement
// in the plan with no tag: the module is not published before what it
// requires is.
const CodeRequirement = "requirement-untagged"

// forModule narrows res to the planned release of the module in directory dir,
// which is cleaned and may carry a leading "./" or a trailing "/". A module
// the plan does not release leaves no releases, since there is nothing to do
// for it. A dir that names no workspace module is a usage error. A result
// without a workspace, one whose plan releases nothing, is returned as it is.
//
// It refuses with [CodeRequirement], in a dry run too, while a transitive
// requirement of the module that the plan releases has no tag, and names the
// tag of every such requirement.
func (r Result) forModule(dir string) (Result, error) {
	if r.Workspace == nil {
		return r, nil
	}
	clean := path.Clean(strings.TrimPrefix(dir, "./"))
	m := r.Workspace.Module(clean)
	if m == nil {
		return Result{}, &output.Error{Code: CodeUsage, Message: fmt.Sprintf("--module names %s, which is not a module of the workspace", dir)}
	}
	i := slices.IndexFunc(r.Releases, func(rel Release) bool { return rel.Path == m.Dir })
	if i < 0 {
		r.Releases = []Release{}
		return r, nil
	}
	required := map[string]bool{}
	for _, req := range r.Workspace.Requirements(m) {
		required[req.Dir] = true
	}
	var untagged []string
	for _, rel := range r.Releases {
		if required[rel.Path] && !rel.Tagged {
			untagged = append(untagged, rel.Tag)
		}
	}
	if len(untagged) > 0 {
		return Result{}, &output.Error{Code: CodeRequirement, Message: fmt.Sprintf(
			"%s requires %s, which has no tag yet: publish %s first",
			m.Dir, strings.Join(untagged, ", "), strings.Join(untagged, ", "))}
	}
	r.Releases = []Release{r.Releases[i]}
	return r, nil
}
