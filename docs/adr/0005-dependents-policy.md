# 0005. Dependents policy

Status: accepted, superseded in part by [0034](0034-releases-have-a-channel-and-a-base.md).

Date: 2026-12-01

## Context

When a module is released, the modules in the repository that depend on it may or may not need a
release of their own. Some want every dependency release passed on to their consumers; others only
want to release when their own code changes.

## Decision

- **Edges come from `go.mod`.** A dependency edge exists when one workspace module's `go.mod`
  `require`s another workspace module.
- **`bump_on` opts in.** `bump_on: [paths]` on a module, or in `defaults`, makes a release of any
  listed dependency give this module an automatic patch bump. `bump_on: all` does the same for
  every workspace dependency.
- **Without `bump_on`, a module bumps only on its own changes.**
- **Requires are always rewritten.** When a module releases in the same plan as one of its
  dependencies, its `require` line for that dependency is rewritten to the planned version,
  whatever its `bump_on` says.
- **`bump_on` must name a real edge.** A `bump_on` entry that is not a `go.mod` edge of the module is
  a configuration error.

## Alternatives considered

- **Automatic bump for every dependent.** Rejected: a change to a widely used module would release
  every module in the repository, producing releases with no change of their own.
- **Prompt for each dependent.** Rejected: the answer is usually the same every time, so it belongs
  in configuration, and a prompt cannot run in CI.
- **Never bump dependents.** Rejected: a module whose consumers need its dependency's fix would have
  no way to pass it on without an unrelated change of its own.

## Consequences

- Release cascades are opt-in and visible in `.toleo.yaml`.
- The configuration names edges only to opt into bumps; the edges themselves stay in `go.mod`.
- A stale `bump_on` entry, left after a `require` is removed, fails `check` instead of being ignored.
