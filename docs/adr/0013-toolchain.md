# 0013. Toolchain

Status: accepted.

Date: 2026-12-01

## Context

The release workflow builds every module it releases, so it needs a Go toolchain that satisfies
all of them. Modules in one repository can declare different `go` directives. Forcing
`GOTOOLCHAIN=local` stops Go from fetching the toolchain a module asks for, and builds then fail
on a module that needs a newer one — a failure mode monorel's users have hit.

## Decision

- CI installs the Go version named by the highest `go` directive across the workspace modules, or
  the version given in the workflow's `go-version` input.
- `GOTOOLCHAIN` is never forced to `local`.
- Divergent `go` directives across modules produce a warning.
- A module whose `go` directive is lower than that of one of its workspace dependencies is an error.

## Alternatives considered

- **A fixed Go version in the workflow.** Rejected: it drifts from the modules' own directives and
  fails as soon as one module moves ahead.
- **Force `GOTOOLCHAIN=local`.** Rejected: a module needing a newer toolchain fails to build instead
  of fetching it.
- **Treat divergent directives as an error.** Rejected: modules legitimately support different
  minimum versions; only the case that cannot build — a dependent older than its dependency —
  is an error.

## Consequences

- The release build uses a toolchain every module accepts.
- A dependent that would force its consumers onto a newer Go than it declares is caught by `check`.
