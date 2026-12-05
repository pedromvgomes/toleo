# 0021. Build before tag, draft releases, one-shot module versions

Status: accepted, superseded in part by [0022](0022-a-polyglot-release-pipeline-for-any-forge-and-ci.md): the tool is no longer Go-only, and by [0028](0028-the-release-pipeline-is-a-job-chain-per-module-over-two-seams.md): the per-module phases of `publish`.

Date: 2026-12-03

## Context

Tagging first and building afterwards leaves a window in which a GitHub Release is visible with no
artifacts, and a build that fails leaves a tag that cannot be taken back. Repositories that ship
binaries or packages need the build to succeed before anything is tagged, and the Release to appear
only once what it announces exists. [ADR 0002](0002-release-pr-carries-final-go-mod.md) and
[ADR 0019](0019-go-sum-before-tag.md) already make the release pull request carry the final `go.mod`
and `go.sum` of every module it releases.

## Decision

- **The pipeline is plan, build, tag, ship, announce.**
  - `plan` (`toleo publish --plan`) lists the planned versions whose tag does not exist
    (`pending`) and the tagged ones whose Release is a draft or missing (`unfinished`), each with its
    release commit.
  - `build` is the repository's, credential-free, and runs at the release commit. The planned
    versions of other workspace modules resolve through the proxy `toleo init --release` seeds.
    It uploads one artifact laid out `<tag>/<files>`.
  - `tag` (`toleo publish --assets`) tags in dependency order, pushes atomically and gives every
    tag a draft Release with its files attached.
  - `ship` is the repository's, idempotent, and holds its credentials.
  - `announce` (`toleo publish --finalize --verify`) publishes the Releases, moves the floating
    tags and verifies the versions.
- **No tiers, no derived release commits.** `go.mod` and `go.sum` are precomputed by the release pull
  request, so every module is built and tagged once, on the merge commit. A per-tier flow that
  releases a level, rewrites the next level's requires and commits again is not supported.
- **Recovery is a sweep.** Every run starts from `publish --plan`; re-running the workflow, or
  dispatching it on the default branch, rebuilds what is pending or unfinished and finishes it.
- **toleo is a Go release tool.** A manifest that is not a `go.mod` is stamped by the repository's
  own build from the planned version in the plan entry; toleo writes no version files.
- **`toleo repo sync` generates the pipeline** with gt's split between managed and scaffold files:
  `toleo.yml` is rendered and kept from drifting, and `toleo-build.yml` and `toleo-ship.yml`
  are created once and belong to the repository. The workflow starts only when
  `.toleo/release.yaml` changes, and on `workflow_dispatch` for recovery.

## Alternatives considered

- **Tag, then build.** Rejected: it leaves a window where a Release has no artifacts and orphans a
  tag whenever the build fails.
- **Tiered releases.** Rejected: they exist to give a dependent a published version to resolve, which
  the seeded proxy and the precomputed `go.sum` already provide, at the cost of derived commits on
  the default branch.
- **toleo stamping version files.** Rejected: formats are open-ended, and the repository's build
  already knows its own.
- **Running toleo on every pull request.** Rejected: it spends a runner on pull requests that
  release nothing; the path filter on the plan starts the workflow only where there is something to
  do.
- **A gate job that always runs and reports.** Rejected: a job that always starts can be a required
  check, but it is a runner per pull request for a check whose answer is almost always "nothing to
  do".

## Consequences

- A build can use only planned versions, through the seeded proxy. There is no published artifact of
  another module to build against.
- Hashes cannot be checked before the tag; `--verify` checks them after it, against what the go
  command resolves.
- `release-pr` is never a required check. The workflow does not start on a pull request that leaves
  `.toleo/release.yaml` alone, and a required check that never starts stays pending.
- A second release pull request merged before the first is finalised replaces its plan and leaves a
  draft no run publishes. A build that fails deterministically after the merge is fixed forward with
  a new release pull request. Both are documented limitations.
