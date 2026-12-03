# 0008. Major v2+ is automated

Status: accepted.

Date: 2026-12-01

## Context

Go's semantic import versioning requires a module at major version 2 or higher to carry a `/vN`
suffix on its module path, and every importer must use that path. A major bump is therefore a
code change across the module and everything in the repository that imports it, not only a new
tag.

## Decision

toleomoja automates the major bump.

- A bump to major version 2 or higher rewrites the module path in `go.mod` to end in `/vN`, and
  rewrites the imports in the module itself and in its workspace dependents.
- The module stays in its folder (the major-branch layout); no `vN/` subdirectory is created.
- Tags are `<prefix>/vN.x.y`.

## Alternatives considered

- **Refuse and require a manual migration.** Rejected: the rewrite is mechanical and easy to get
  partly wrong by hand — a missed import breaks the build — and toleomoja already knows every
  workspace dependent.
- **Major-subdirectory layout (`vN/` copy of the module).** Not chosen: it duplicates the module's
  source and leaves two copies to maintain in the same branch.

## Consequences

- A major release pull request carries the import-path rewrite, which reviewers see as part of the
  release.
- Consumers outside the repository still update their own imports, as Go requires.
- Tag names for a major release keep the module's prefix, so `<prefix>/v2.0.0` resolves to the
  module path ending in `/v2`.
