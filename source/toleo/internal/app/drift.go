package app

import (
	"slices"

	"github.com/pedromvgomes/toleo/internal/checkcmd"
	"github.com/pedromvgomes/toleo/internal/git"
	"github.com/pedromvgomes/toleo/internal/planfile"
	"github.com/pedromvgomes/toleo/internal/platform/githubactions"
	"github.com/pedromvgomes/toleo/internal/repocmd"
	"github.com/pedromvgomes/toleo/internal/version"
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

// IDShipContract is the id of the check that reports a planned pre-release, or stable version of
// an older line, that the ship workflow does not handle.
const IDShipContract = githubactions.CodeShipContract

// shipContractCheck is the release-branch check that reports the releases of the release plan
// that have no tag yet and are pre-releases, or stable versions of an older line, while the ship
// workflow does not handle channels. A plan that is missing or
// does not parse, and a release of a directory that is not a module, are plan-invalid's findings.
func shipContractCheck() checkcmd.Check {
	return checkcmd.Check{
		ID:      IDShipContract,
		Release: true,
		Run: func(c *checkcmd.Context) ([]checkcmd.Finding, error) {
			f, err := planfile.Read(c.FS)
			if err != nil {
				return nil, nil
			}
			var refused []string
			for _, r := range f.Releases {
				m := c.Workspace.Module(r.Path)
				if m == nil {
					continue
				}
				tags, err := c.Git.Tags(m.Config.TagPrefix)
				if err != nil {
					return nil, err
				}
				if slices.ContainsFunc(tags, func(t git.Tag) bool { return t.Name == m.Config.TagPrefix+r.Version }) {
					continue
				}
				if version.Channel(r.Version) == version.Beta || slices.ContainsFunc(tags, func(t git.Tag) bool {
					return version.StableAbove(t.Name, m.Config.TagPrefix, r.Version)
				}) {
					refused = append(refused, r.Path+" "+r.Version)
				}
			}
			msg, err := githubactions.ShipRefusal(c.FS, refused)
			if msg == "" {
				return nil, err
			}
			return []checkcmd.Finding{{Severity: checkcmd.Error, Message: msg}}, nil
		},
	}
}
