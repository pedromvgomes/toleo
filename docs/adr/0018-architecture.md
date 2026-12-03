# 0018. Architecture

Status: accepted.

Date: 2026-12-01

## Context

toleomoja's core job — deciding what to release and at which versions — is logic over data:
configuration, the workspace's modules, commits and tags. The surrounding work — reading git,
calling GitHub, prompting, writing files — is I/O. The repository holds toleomoja to 100% statement
coverage.

## Decision

- **A pure planning layer.** Planning takes configuration, workspace, commits and tags as values and
  returns a plan as a value, with no I/O.
- **I/O behind interfaces.** Git is reached only through an `internal/git` interface and GitHub only
  through an `internal/github` interface; tests use fakes of both.
- **Everything under `internal/`.** toleomoja is a tool, not a library, and no other module imports
  its packages.
- **`--dry-run` wherever state changes** ([ADR 0016](0016-machine-interfaces.md)).

## Alternatives considered

- **Planning interleaved with git and GitHub calls.** Rejected: every planning test would need a
  real repository or extensive mocking, and a dry run would have to thread a flag through every
  call site instead of stopping before the I/O.
- **Exported packages.** Rejected: an importable API is a compatibility promise toleomoja does not
  intend to make.

## Consequences

- The planning layer is tested with plain values, which is what keeps 100% coverage practical.
- `--dry-run` is implemented once: compute the plan, report it, and skip applying it.
- Swapping or extending a git or GitHub backend touches only its implementation of the interface.
