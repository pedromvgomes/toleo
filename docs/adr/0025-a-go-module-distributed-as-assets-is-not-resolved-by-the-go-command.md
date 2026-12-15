# 0025. A Go module distributed as assets is not resolved by the go command

Status: accepted, extended by [0031](0031-a-go-module-served-through-a-mirror-is-a-registry-module.md), superseded in part by [0032](0032-release-tidies-the-go-modules-and-a-bot-app-cleans-up-go-work.md): a dependent of an assets module fails the release.

Date: 2026-12-04

## Context

[ADR 0022](0022-a-polyglot-release-pipeline-for-any-forge-and-ci.md) replaces `fetchable` with
`distribution` and leaves open where a Go module the go command cannot resolve fits. Such a module
is this repository's own: its module path is the repository, not the directory that holds it, and it
reaches its users only as signed binaries on the Release. With `fetchable: false` the tool wrote no
go.sum lines for it, served it from no seeded proxy, did not verify it with `GOPROXY=direct`, and
left its dependents' requires of it as they were.

## Decision

- Go supports two distributions: `registry` (the default) and `assets`. `tag` is not supported: for a
  Go module the go command can resolve, the tag *is* the registry.
- `(go, assets)` means the go command is not how anyone obtains the module. It gets no go.sum lines,
  no seeded-proxy entry and no `GOPROXY=direct` verification, and its workspace dependents' requires
  of it are not pinned to the planned version.
- A Go module that is both resolvable by the go command and shipped with binaries on its Release is
  `registry`: the Release's files do not change how the module is resolved.

## Alternatives considered

- **Keep a separate Go-only switch next to `distribution`:** one more key for one repository, and two
  keys that can contradict each other.
- **Leave the vanity-path case unsupported:** the tool could not release itself.

## Consequences

- A resolvable Go module declared `assets` by mistake loses its go.sum lines and verification; the
  configuration reference says so where `distribution` is described.
