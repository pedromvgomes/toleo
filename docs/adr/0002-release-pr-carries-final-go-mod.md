# 0002. Release mechanics: the release pull request carries the final go.mod

Status: accepted, superseded in part by [0032](0032-release-tidies-the-go-modules-and-a-bot-app-cleans-up-go-work.md): the cleanup pull request is merged by a bot with a bypass.

Date: 2026-12-01

## Context

Releasing a module that other modules in the same repository depend on means those dependents'
`go.mod` files must `require` the new version, and their `go.sum` files must hold its hashes. The
new version only exists once it is tagged. `main` is protected and merged by squash only, so
nothing reaches it without a pull request.

## Decision

The release pull request carries the final `go.mod` and `go.sum` of every module it releases.

- **Plan and rewrite.** The release pull request rewrites each sibling `require` line to the
  planned version and carries `go.sum` lines computed locally from the planned module contents.
- **Verify before merge.** Pull request CI builds the modules level by level in dependency order,
  with `GOWORK=off`, against a `file://` module proxy seeded with the planned versions. A
  release that would not build fails before it is merged.
- **Publish after merge.** `toleo publish` tags the pending versions in level order on the commit
  that last changed `.toleo/release.yaml`, pushes all tags in one atomic push, creates the GitHub
  Releases, and then verifies each version through `GOPROXY=direct`, polling with backoff until
  the version resolves.
- **A release is the merge of its plan** (after agentic-toolkit ADR-0030). Merging the plan is the
  release; `publish` only makes the repository agree with it. `publish` is idempotent and sweeps:
  it creates whatever tags and releases the merged plans call for and are still missing, so a run
  that fails part-way is finished by the next one.
- **Drift is refused.** The plan records each module's tree hash. `toleo check` and
  `toleo publish` refuse when a module's tree no longer matches the hash its plan recorded.

This rests on `go.sum` being computable before the tags exist. ADR 0019 records the spike that
tests that assumption; if it does not hold, ADR 0019 supersedes this decision with alternative (B).

## Alternatives considered

- **(A) The release pull request carries the final go.mod.** Chosen.
- **(B) Staged post-merge release per dependency level.** After merge, a bot tags one dependency
  level, commits the updated `require` lines for the next level to `main`, and repeats. Rejected:
  bot commits need a branch-protection bypass on a protected, squash-only `main`; tags land on
  different commits; and a failure is found only after the release has been merged.
- **(C) Hybrid of (A) and (B).** Carry what can be computed in the pull request and fall back to
  staged commits for the rest. Rejected: two code paths to build, test and reason about, each
  with its own failure modes.

## Consequences

- Every tag in a release points at the same merge commit, and `main` never receives an unreviewed
  commit.
- A release that would not build is caught in pull request CI, before anything is tagged.
- toleo computes module zips and `go.sum` hashes itself, and serves a `file://` proxy in CI.
- `.toleo/release.yaml` is the plan's record in the repository, and its last change marks the
  commit to tag.
- Recovery from a failed publish is to run `publish` again.
