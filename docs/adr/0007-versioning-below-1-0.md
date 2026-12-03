# 0007. Versioning below 1.0

Status: accepted.

Date: 2026-12-01

## Context

Semantic versioning leaves `0.y.z` versions without compatibility rules, and Go modules below 1.0
promise no stability. toleomoja still has to suggest a version for each release from the commits
since the last one.

## Decision

For a module whose current version is below `v1.0.0`:

| Commit | Suggested bump |
|---|---|
| breaking change (`!` or a `BREAKING CHANGE` footer) | minor |
| `feat` | minor |
| `fix` | patch |
| any other commit, including one that is not a Conventional Commit | patch |

toleomoja never suggests `v1.0.0`. A module reaches 1.0 only by an explicit override.

A commit that does not follow Conventional Commits still counts as a change and suggests a patch.

## Alternatives considered

- **Breaking → minor, feat → patch.** Rejected: features and fixes would be indistinguishable in the
  version number, leaving the minor version to mean only "something broke".
- **Ignore non-conventional commits.** Rejected: a change that reached the module would not be
  released, and the module would ship stale code.
- **Suggest 1.0.0 on the first breaking change.** Rejected: declaring a stable API is a decision for
  the module's owner, not something to infer from a commit type.

## Consequences

- Below 1.0, a consumer can read a minor bump as "may break" and a patch bump as "should not".
- Leaving 0.x is always a deliberate act.
- Every commit that touches a module leads to a release suggestion, conventional or not.
