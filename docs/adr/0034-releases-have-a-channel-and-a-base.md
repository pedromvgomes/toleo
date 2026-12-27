# 0034. A release has a channel and a base

Status: accepted. Supersedes [0010](0010-pre-release-channels-deferred.md).

Date: 2026-12-27

## Context

Consumers need to try a version before it is final, an older stable version sometimes needs a fix
while the default branch has moved on, and a change sometimes has to run in a real environment
before it is merged. All three are releases that the stable flow from the default branch cannot make.

## Decision

- **Two independent choices.** The channel (stable, beta, edge) says who a release is for; the base
  says which branch it is made from. Both belong to one run of `toleo release`; no module is
  configured to be on a channel.
- **Beta** (`--beta`) follows the stable flow from the default branch and gives `1.2.0-beta.1`, then
  `1.2.0-beta.2`. The version it leads to is computed from every commit since the last stable version.
- **A plain `toleo release` promotes** every module whose latest release is a beta, changed since or
  not. Its notes cover everything since the last stable version, and the beta sections stay in the
  changelog.
- **Hotfix** (`--base hotfix/<name>`) is a stable release and not a channel. Its versions are computed
  from the tags in that branch's own history, and it accepts patch versions only. It has to start from
  the newest stable patch of its minor version. The default branch skips a version a hotfix has taken.
  Any release becomes the latest one, or moves a floating major tag, only when that moves them forward: no
  newer stable version of the module exists, or none in that major.
- **Edge** (`--edge`) gives `1.2.0-0.edge.<timestamp>` with no release pull request. Edge tags are
  ignored whenever another release's version is computed, and an edge version stays in the major its
  module is in, so that it never moves a Go module path.
- **A stable version never requires a pre-release** of a sibling module; the release is refused.
- **A dependent whose range excludes a sibling's new pre-release joins the release.** An npm workspace
  cannot be installed otherwise.
- **`--beta` with a base other than the default branch is refused.**
- **Any other pre-release suffix**, such as the `-rc.1` of an existing tag, is treated as a beta.

## Alternatives considered

- **A long-lived branch per channel.** Rejected: every promotion becomes a merge that has to reconcile
  changelogs, pinned versions and lockfiles.
- **A channel per module in `.toleo.yaml`.** Rejected: promoting would need a configuration change first.
- **Hotfix and edge as one mode told apart by version rules.** Rejected: they differ in who receives
  them and in review, so a forgotten flag could release an unreviewed branch as stable.
- **Suffixes `-beta1` or `_<timestamp>`.** Rejected: `beta10` orders before `beta2`, and `_` is not
  valid in a semantic version.
- **`1.2.0-edge.<timestamp>`.** Rejected: it orders above every beta, so an npm range such as
  `^1.2.0-beta.1` resolves to it and unreviewed code reaches consumers who asked for betas. A numeric
  first identifier orders below them.

## Consequences

- An older line cannot receive a feature: `1.1.x` takes fixes only once `1.2.0` is out.
- Edge versions of libraries stay in registries and module proxies; toleo offers no cleanup.
