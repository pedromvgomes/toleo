# 0034. A release has a channel and a base

Status: accepted. Supersedes [0010](0010-pre-release-channels-deferred.md), and in part
[0005](0005-dependents-policy.md) and
[0024](0024-typescript-lockfiles-are-edited-not-regenerated.md).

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
- **A stable version never requires a pre-release** of a sibling module; the release is refused, naming
  the requirement and the stable version to move it to. toleo does not move it itself.
- **A dependent whose range excludes a sibling's new version joins the release**, pre-release or
  stable, whatever its `bump_on` says and even when the user left it out. npm and yarn workspaces
  cannot be installed otherwise. It joins as a pre-release when the sibling's version is one. A pnpm
  workspace stays installable, so nothing joins there.
- **Joining updates the range.** A single version keeps its operator. toleo adds an alternative to any
  other range (`>=1.0.0 || ^1.2.0-beta.1`) and drops it once the sibling is released as stable. A
  workspace package that toleo does not release gets the new range and nothing else.
- **`--beta` with a base other than the default branch is refused.**
- **Any other pre-release suffix**, such as the `-rc.1` of an existing tag, is treated as a beta. When
  `-beta.1` would order below the latest release, `--beta` increments the existing suffix instead:
  `1.2.0-rc.1` is followed by `1.2.0-rc.2`.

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
- **Joining for pre-releases only.** Rejected: a stable major of a sibling breaks the installation in the
  same way, and the dependent has already been tested against the sibling's working tree.
- **Replacing any range with `^<version>`.** Rejected: a range that is wide on purpose, such as a peer
  dependency's, would stay narrowed after the promotion.
- **Moving a promoted module's requirement on a sibling promoted earlier.** Rejected: the sibling is not
  being released, so its checksums and lockfile entries would have to come from the network.

## Consequences

- A stable major of a package releases its npm and yarn dependents too, at least as patches.
- A caret range excludes every pre-release, so a beta of an npm or yarn package takes all its dependents
  onto a beta, and none of them can release a stable version before the package is promoted. A range such
  as `^1.1.0 || ^1.2.0-beta.1`, written by hand, avoids that for one dependent.
- An older line cannot receive a feature: `1.1.x` takes fixes only once `1.2.0` is out.
- Edge versions of libraries stay in registries and module proxies; toleo offers no cleanup.
