# 0011. Squash-merge attribution

Status: accepted.

Date: 2026-12-01

## Context

In a squash-merging repository each pull request lands as one commit, which may touch several
modules. toleomoja has to decide which modules a commit counts for, what bump it implies, and what
it contributes to each module's release notes.

## Decision

- **A commit counts for every module whose files it touches.** A file belongs to the innermost
  module directory containing it, so files in a nested module do not count for the enclosing one.
- **Type and breaking marks come from the message.** The commit's Conventional Commit type, its `!`
  and its `BREAKING CHANGE` footer apply to every module it touches. The footer is seen when the
  squash message includes the pull request body.
- **The prompt can override per module.** During `toleomoja release` the user can change the bump a
  commit implies for any one module.
- **The note line is the subject.** The commit subject is the note line in every touched module's
  release notes.

## Alternatives considered

- **Attribute each commit to one module, chosen by scope or by most files touched.** Rejected: a
  change spanning modules would go unreleased in all but one, and scopes are free text that need
  not name a module.
- **Use the pull request's individual commits.** Rejected: squash merge discards them from `main`,
  so toleomoja would depend on GitHub's API for history that `git` no longer holds.

## Consequences

- A cross-cutting commit appears in every module it touched, with the same note line.
- A `BREAKING CHANGE` written only in the pull request body is lost unless the repository's squash
  message includes the body.
- The per-module override covers the case where one commit is breaking for one module and a fix for
  another.
