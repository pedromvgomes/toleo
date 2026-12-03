# 0004. Discovery: explicit list

Status: accepted.

Date: 2026-12-01

## Context

toleomoja has to know which Go modules in the repository it releases. Modules can be found by
scanning for `go.mod` files, by matching globs, or by reading a list. A common criticism of
multi-module tooling (raised against gover and in the multimod RFC) is that YAML configuration
ends up duplicating what `go.mod` already says.

## Decision

`.toleomoja.yaml` lists the modules explicitly.

- `toleomoja init` fills the list by scanning the repository for `go.mod` files.
- `toleomoja check` fails when it finds a `go.mod` that is neither listed under `modules` nor under a
  path in `exclude`.
- Nothing is discovered by glob at runtime.

The list names modules and their release settings only. Dependency edges stay in `go.mod`
([ADR 0005](0005-dependents-policy.md)), which answers the duplication criticism: the
configuration does not restate anything `go.mod` already records.

## Alternatives considered

- **Scan for `go.mod` on every run.** Rejected: adding a `go.mod` — a test fixture, an example, a
  vendored tool — would silently add a released module, and there would be nowhere to attach
  per-module settings.
- **Globs in the configuration.** Rejected: the set of released modules would depend on the shape of
  the tree at run time, so a directory move could start or stop releasing a module without any
  change to the configuration.

## Consequences

- Adding a module is a deliberate edit to `.toleomoja.yaml`, and `check` reports one that was missed.
- Fixture and example modules go under `exclude`.
- `init` does the initial scan, so adopting toleomoja does not mean writing the list by hand.
