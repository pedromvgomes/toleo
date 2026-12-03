# 0014. Libraries

Status: accepted.

Date: 2026-12-01

## Context

toleomoja needs a command framework, git access, interactive prompts, `go.mod` and module-zip
handling, and a Conventional Commit parser. Each choice affects testability and how toleomoja
behaves in a user's environment.

## Decision

| Concern | Choice |
|---|---|
| CLI | `go.vipengele.org/cli` |
| Git | exec the `git` binary, behind an interface |
| Prompts | `charmbracelet/huh`, behind a `Prompter` interface with a scripted implementation |
| go.mod and modules | `golang.org/x/mod`: `modfile`, `zip`, `sumdb/dirhash`, `semver` |
| Conventional Commits | a small internal parser |

## Alternatives considered

- **A Go git library such as go-git instead of the `git` binary.** Rejected: it does not honour the
  user's git configuration, credential helpers and authentication the way `git` does, and handles
  shallow clones differently from the CI checkouts toleomoja runs in.
- **Another CLI framework such as cobra.** Rejected: `go.vipengele.org/cli` is already in place,
  shared with gt, and provides `version` and `update`.
- **Prompts without an interface.** Rejected: interactive flows would be untestable; the scripted
  `Prompter` lets tests drive them.
- **A third-party Conventional Commit library.** Rejected: no library is dominant, and the grammar
  toleomoja needs — type, scope, `!`, footers — is small enough to own.
- **Hand-written `go.mod` parsing and hashing.** Rejected: `golang.org/x/mod` is the Go team's own
  implementation of the formats and hashes the toolchain checks against.

## Consequences

- Git and prompts are reached through interfaces, so tests use fakes and keep statement coverage
  at 100%.
- toleomoja requires a `git` binary on `PATH`.
- Module hashes match the Go toolchain's because they come from the same code.
