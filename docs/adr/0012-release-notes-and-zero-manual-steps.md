# 0012. Release notes and zero manual steps

Status: accepted. Superseded in part by [ADR 0021](0021-build-before-tag-draft-releases-one-shot-module-versions.md): the GitHub Release is created as a draft at the tag and published after the repository's ship stage.

Date: 2026-12-01

## Context

Release notes have to live somewhere reviewers can edit them before a release, and each tag needs
a GitHub Release. Every manual step in a release flow — a hand-made tag, a hand-written release —
is a step that gets skipped or done wrong.

## Decision

- **Notes are a changelog section.** Each module's notes are a section per version in
  `<folder>/CHANGELOG.md`, written into the release pull request, where they can be edited before
  merge.
- **One GitHub Release per tag.** `toleomoja publish` creates a GitHub Release for each tag, using that
  version's section of the module's changelog.
- **The flow is `toleomoja release`, then merge.** There are no manual tags and no manual releases.

## Alternatives considered

- **Notes only on GitHub Releases.** Rejected: they would not be reviewable or editable in the pull
  request, and the repository would hold no record of them.
- **One changelog for the whole repository.** Rejected: a module's consumers would have to filter
  out every other module's changes.
- **Leave tagging or releasing to the user after merge.** Rejected: it is the manual step this
  decision exists to remove, and a missed tag leaves dependents requiring a version that does not
  exist.

## Consequences

- Each module's history is readable from its own `CHANGELOG.md`.
- Edits made in the release pull request are what the GitHub Release shows.
- Nothing about a release happens outside `toleomoja release`, the merge, and the `publish` that the
  merge triggers.
