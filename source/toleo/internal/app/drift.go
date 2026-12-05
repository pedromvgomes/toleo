package app

import (
	"github.com/pedromvgomes/toleo/internal/checkcmd"
	"github.com/pedromvgomes/toleo/internal/repocmd"
)

// IDPipelineDrift is the id of the check that reports a release pipeline that no longer matches
// .toleo.yaml and its modules.
const IDPipelineDrift = "pipeline-drift"

// pipelineDriftCheck is the release-branch check that renders the pipeline as "toleo repo check"
// does, from the same inputs, and reports each file that is drifted, missing or outdated as an
// error naming it. A pipeline that cannot be rendered at all is an error of the check, not drift.
func pipelineDriftCheck(d repocmd.Deps) checkcmd.Check {
	return checkcmd.Check{
		ID:      IDPipelineDrift,
		Release: true,
		Run: func(c *checkcmd.Context) ([]checkcmd.Finding, error) {
			results, err := d.Drift(c.Dir, c.LookupEnv, c.FS, c.Config, c.Workspace)
			if err != nil {
				return nil, err
			}
			var out []checkcmd.Finding
			for _, r := range results {
				if msg := r.Problem(); msg != "" {
					out = append(out, checkcmd.Finding{Severity: checkcmd.Error, Message: msg})
				}
			}
			return out, nil
		},
	}
}
