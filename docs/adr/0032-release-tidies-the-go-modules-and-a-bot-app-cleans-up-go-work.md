# 0032. Release tidies the Go modules, and a bot app cleans up go.work

Status: accepted. Supersedes in part [0002](0002-release-pr-carries-final-go-mod.md) (a bot merge with a branch-protection bypass), [0020](0020-no-github-app-an-optional-token.md) (no GitHub App) and [0025](0025-a-go-module-distributed-as-assets-is-not-resolved-by-the-go-command.md) (a dependent of an assets module).

Date: 2026-12-15

## Context

The release pull request has to carry the `go.mod` and `go.sum` of each module it releases
([0002](0002-release-pr-carries-final-go-mod.md)), yet it failed `go mod tidy -diff`: release rewrote
the sibling requires and left a stale indirect requirement a workspace had satisfied. The same pull
request also fails every go command, because its `go.mod` files require planned sibling versions that
have no tag, and workspace mode does not make an untagged version resolvable.

## Decision

- **Release tidies.** During preparation, `toleo release` runs `go mod tidy` with `GOWORK=off` in each
  releasing Go module, level by level, against a file proxy seeded with the planned versions and the
  network for third-party modules. The pull request carries tidy's whole result, third-party indirect
  changes included: it is what `go mod tidy -diff` and consumers agree on. A failure, such as an
  unreachable network, stops the release before anything is written or pushed, names the module and
  opens no pull request. toleo never opens a pull request to fix it: the fix is a code or design
  decision, and the release plan is computed from the base branch.
- **A dependent of an assets module fails the release.** A module whose path is the repository
  cannot be resolved by the go command, so a releasing module that requires one cannot be tidied. The
  release names both modules. [0025](0025-a-go-module-distributed-as-assets-is-not-resolved-by-the-go-command.md)
  left such a dependent's require unpinned and released it; that no longer holds.
- **A tracked `go.work` carries versioned replaces.** When `go.work` is tracked on the base branch,
  the release adds `replace <module> <version> => ./<dir>` for each planned Go module, so plain go
  resolution works on the pull request. `go.work` is in no module, so consumers never see the lines.
  A repository that ignores `go.work` is unchanged.
- **A bot app removes them.** With `pipeline.bot` configured, a final pipeline job runs in a GitHub
  environment that holds the organisation's bot app credentials, restricted to the default branch,
  mints an app token narrowed to contents and pull-request write, and runs `toleo publish --cleanup`.
  That opens one pull request removing exactly the lines the plan added, whose tags now exist, and
  merges it. The app has a branch-protection bypass, so the merge is guarded: it happens only when the
  pull request's diff is `go.work` and the expected lines, and only at the head commit toleo pushed.
  The lines would otherwise wait for a person who has forgotten them.

## Alternatives considered

- **Touch only the sibling lines and report third-party drift.** Rejected: the pull request would
  knowingly ship a `go.mod` that is not tidy, and the person releasing would have to fix it.
- **A check in `toleo check --release`.** Rejected: it would need the go binary and the network in
  a gate that is offline and git-only. `tree-drift` and the repository's own `go mod tidy -diff` step
  remain the net.
- **Remove the lines in the next release.** Rejected: they stay on the base branch until another
  release, if one comes.
- **Auto-merge without a bypass.** Rejected here: a referral on the pull request may wait for a
  person, the very step the cleanup exists to avoid. The guard narrows what the bypass can merge.
- **`TOLEO_TOKEN` for the cleanup.** Rejected: the bot app's credentials already live in an
  environment restricted to the default branch.

## Consequences

- Release needs the go binary and the network, which its preparation did not.
- [0002](0002-release-pr-carries-final-go-mod.md)'s "`main` never receives an unreviewed commit"
  holds for releases; the cleanup pull request is the one change a bot merges unreviewed, and only
  after the guard.
- [0020](0020-no-github-app-an-optional-token.md) stands for everything but this job: the install
  action and the reusable workflows still take no App id or private key.
- A cleanup merge while the next release pull request is open leaves that pull request stale; the
  next `toleo release` resets it from the base.
