# 0031. A Go module served through a mirror is a registry module

Status: accepted. The first two decisions hold; the export command and the dependent-less check are not implemented yet.

Date: 2026-12-06

## Context

A Go module can have an import path whose `go-import` page points at a **Mirror**: a repository that
holds the module at its root and tags each version without the monorepo's tag prefix (`go/v0.2.0` in
the monorepo is `v0.2.0` in the mirror). The go command resolves it. [ADR 0025](0025-a-go-module-distributed-as-assets-is-not-resolved-by-the-go-command.md)
leaves such a module only `assets`, which switches off pinned requires, go.sum lines, the seeded proxy
and verification.

toleo seeds, hashes and verifies a `registry` module by its module path and planned version, never by
the monorepo's tag. Where the import path points does not enter any of it. The one input that does
depend on the mirror is the zip hash of [ADR 0019](0019-go-sum-before-tag.md): it is a hash of the
files the go command finds, so the mirror must hold the files toleo hashed.

## Decision

- A Go module the go command resolves, through a mirror or not, is `registry`. There is no new
  distribution value and no option that names the mirror.
- toleo does not push the mirror. Pushing it is the repository's ship step, an extension point. The
  contract is that the mirror, at each version, holds exactly the files of the module zip toleo
  hashed: the module directory at the release commit under the go command's zip rules, plus the
  repository root's `LICENSE` when the directory has none.
- Not implemented yet: `toleo go mirror export --module <dir> --out <dir>` writes those files for the planned release at
  the release commit. It refuses when the module directory's tree there differs from the `tree` the
  plan records, and reports the zip and `go.mod` `h1:` hashes. It is a Language command of Go
  (ADR 0030) and writes nothing but `--out`.
- `announce` compares the hashes the go command downloads for each released Go module with the ones
  toleo computes at the release commit. Not implemented yet: the comparison is against the `go.sum`
  lines of workspace dependents only, so a module with no workspace dependent is not checked. The
  decision is that such a module, whose hash no `go.sum` records, is checked too, and so is a mirror
  that differs from what was exported.

## Alternatives considered

- **A `mirror` distribution:** a second name for the resolution path `registry` already has.
- **An option on `registry` naming the mirror:** nothing toleo does would read it.
- **toleo pushes the mirror:** it crosses the extension point, needs credentials for a second
  repository and adds a write path to the forge.
- **Document the contract only:** a mirror that differs is found at `announce`, after its tag is public
  and the checksum database may have recorded it.
- **Export the seeded proxy's layout:** the owner would unpack a zip. The proxy is an implementation
  detail of Go's `Resolve` stage.

## Consequences

- `assets` stays for a Go module the go command cannot resolve. ADR 0025's rule that a resolvable
  module is `registry` now includes one resolved through a mirror.
- A mirror's tag and the monorepo's tag are different tags of different repositories. `announce` polls
  the mirror until `--timeout`, so a ship step that lags is waited for.
