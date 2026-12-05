# 0017. Self-release by dogfooding

Status: accepted. Superseded in part by [ADR 0021](0021-build-before-tag-draft-releases-one-shot-module-versions.md): toleo releases itself through the generated pipeline, which builds before the tag. Superseded in part by [ADR 0029](0029-the-forge-follows-the-release-flow-and-toleo-builds-itself-from-source.md), which reverses the rule of [ADR 0026](0026-the-release-pipeline-is-rendered-into-each-repository.md) that the pipeline runs a released tool: this repository builds toleo from the checked-out commit.

Date: 2026-12-01

## Context

toleo is itself a Go module that ships as signed release binaries: its module path is the
repository, not its directory, so it cannot be installed with `go install`. It needs a release
pipeline, and the most direct test of toleo's release flow is to use it.

## Decision

- toleo releases itself with its own reusable workflow, building toleo from source at the merge
  commit.
- goreleaser builds the binaries. `checksums.txt` is signed with minisign, using the key whose public
  half is `internal/app/minisign.pub`.
- A floating `v1` tag follows the latest `v1.x.y` release.
- gt's cd pipeline stays disabled.
- A Homebrew formula is deferred.

## Alternatives considered

- **gt's cd pipeline.** Rejected: it would release toleo by a different path from the one toleo
  offers its users, so toleo's own flow would go untested on its own repository.
- **Release with a previously published toleo binary.** Not chosen: building from source at the
  merge commit means the release is made by the code being released.
- **Unsigned checksums.** Rejected: `toleo update` verifies downloads against the embedded public
  key.

## Consequences

- Every toleo release exercises the reusable workflow consumers use.
- A bug in the release flow can block toleo's own release; fixing it is the release.
- The floating `v1` tag is what consumers pin the reusable workflow and the agentic-toolkit stack to
  ([ADR 0015](0015-agentic-integration-through-agentic-toolkit.md)).
