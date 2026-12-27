# 0035. A release from another branch runs the default branch's workflow

Status: proposed. It is accepted once the GitHub behaviour it relies on is proven in a scratch
repository. Relates to [0028](0028-the-release-pipeline-is-a-job-chain-per-module-over-two-seams.md)
and [0034](0034-releases-have-a-channel-and-a-base.md).

Date: 2026-12-27

## Context

Stored secrets, such as a signing key, live in environments restricted to the default branch. Hotfix
and edge releases build other branches. An environment that also admitted those branches would hand
its secrets to whatever workflow file the branch carries.

## Decision

- **The run always belongs to the default branch**: its workflow file and its ref. The branch being
  released is an input. Environments keep admitting the default branch only.
- **The run decides what kind of release it makes, never the branch.** With every run belonging to the
  default branch, the environment no longer separates branches, so this rule does. A run is stable or
  beta only for a commit on the default branch, and a hotfix only for a branch that passes the check
  below. Every other run is edge: it can create edge versions only, whatever the branch's release plan
  or configuration says, and never marks one latest or moves a floating tag.
- **Edge has its own workflow and its own ship stage.** That workflow does not refer to the ship stage
  that holds the release key. A repository opts in to it in `.toleo.yaml`.
- **Only the build stage runs the released branch's code**, and it holds no secret and leaves nothing,
  a cache included, that a later run of the default branch restores. The jobs that tag, ship and
  announce take toleo and their scripts from the default branch, and treat the released branch as data.
- **A hotfix branch is held to the default branch's rules**, because its release is signed as stable.
  toleo accepts only `hotfix/*`, and refuses to publish unless the branch requires pull requests with
  at least the approvals the default branch requires, and every commit since it left the default
  branch arrived through a pull request merged into it.
- **Anyone with write access may publish edge**, never from a fork; a repository that wants an approval
  adds a required reviewer to the edge environment.

## Alternatives considered

- **Admitting `hotfix/*` to the environment.** Rejected: a push to such a branch could change the
  workflow and read the key.
- **Checking only that the release pull request merged.** Rejected: code pushed to the branch before
  that pull request would be signed without review.
- **Checking the commits since the stable tag.** Rejected: whoever can push a tag can place it after an
  unreviewed commit.
- **One workflow or ship stage that switches on the channel.** Rejected: one wrong condition would sign
  unreviewed code with the release key.

## Consequences

- A repository whose GitHub plan has no rulesets cannot release hotfixes.
- The default branch's build stage builds older code, so it has to stay able to.
- An edge ship stage is the repository's own file. toleo states that it must not run the branch's code,
  and cannot enforce it.
