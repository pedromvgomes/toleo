# 0009. Initial release

Status: accepted.

Date: 2026-12-01

## Context

A module with no tags has no previous release to measure changes from, and no current version to
bump.

## Decision

- The history of an untagged module starts at the commit that added its `go.mod`, or at its
  `bootstrap_sha` when one is configured.
- The suggested first version is `v0.1.0`, or the module's `initial_version` (or the one in
  `defaults`) when set.

## Alternatives considered

- **Start from the repository's first commit.** Rejected: commits from before the module existed
  would fill its first release notes and drive its first bump.
- **Require a manual first tag.** Rejected: it adds a manual step to adopting toleomoja, which
  [ADR 0012](0012-release-notes-and-zero-manual-steps.md) rules out.
- **Suggest `v1.0.0` or `v0.0.1`.** Not chosen as the default: `v1.0.0` declares stability nobody has
  decided on ([ADR 0007](0007-versioning-below-1-0.md)), and `v0.0.1` understates a module that
  already has features. `initial_version` covers both cases when they are wanted.

## Consequences

- A module that moved, or was imported with history, sets `bootstrap_sha` to avoid inheriting
  unrelated commits.
- Adopting toleomoja in an existing repository needs no tags beforehand.
