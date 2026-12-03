# 0001. Build our own engine

Status: accepted.

Date: 2026-12-01

## Context

toleomoja releases multi-module Go monorepos: each module gets its own version, a release pull
request is proposed from conventional commits, and tags are created in dependency order. Several
existing tools cover parts of this:

- **monorel** keeps changeset files in the repository, holds a release pull request open at all
  times, and runs `go mod tidy` against a module cache seeded with the versions being released.
- **gw** offers `verify` and `affected --since` for working out which modules a change touches.
- **release-cli** analyses commits scoped to a path.
- **release-please** keeps a version manifest and supports a `bootstrap-sha` to start history at a
  chosen commit.

toleomoja's flow is commit-driven and interactive: the user runs `toleomoja release`, reviews and
adjusts the proposed versions, and merges the resulting pull request.

## Decision

toleomoja builds its own planning and release logic. The tools above are prior art for ideas only;
toleomoja takes no dependency on their code.

Whether `go.sum` can be computed before the tags it refers to exist is the assumption the release
mechanics in [ADR 0002](0002-release-pr-carries-final-go-mod.md) rest on. ADR 0019 records the
spike that settles it.

## Alternatives considered

- **Adopt monorel.** Its changeset-file model asks every change to carry a hand-written file that
  states its bump. That does not fit a flow where commits are the input and the user confirms the
  plan interactively.
- **Compose gw, release-cli and release-please.** Each solves a slice — affected-module detection,
  path-scoped commit analysis, manifest versioning — but none plans releases across a Go
  dependency graph, rewrites sibling `require` lines, or tags in dependency order. Gluing them
  together leaves the hard part unsolved and adds three upstreams whose behaviour toleomoja would
  have to track.

## Consequences

- toleomoja owns its planning layer, commit parser and release mechanics, and their tests.
- Ideas borrowed from the prior art — a seeded module cache, `affected --since`, path-scoped commit
  analysis, `bootstrap_sha` — are reimplemented to fit toleomoja's model rather than imported.
- The release mechanics depend on the outcome of the `go.sum` spike in ADR 0019.
