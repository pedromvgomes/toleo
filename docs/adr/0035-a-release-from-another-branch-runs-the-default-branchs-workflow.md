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
- **A workflow of its own starts a hotfix run.** `pull_request_target` is the only pull request event that
  runs the default branch's file, and GitHub blocks it by default in public repositories. A small managed
  workflow, `toleo-hotfix.yml`, receives it when a pull request that changes the release plan merges into
  `hotfix/*`. It checks out nothing, holds no stored secret, and only dispatches the release workflow on
  the default branch. A retry by hand is the same dispatch.
- **The run decides what kind of release it makes, never the branch.** With every run belonging to the
  default branch, the environment no longer separates branches, so this rule does. A run is stable or
  beta only for a commit on the default branch, and a hotfix only for a `hotfix/*` branch of a repository
  that has turned hotfixes on. Every other run is edge: it can create edge versions only, whatever the
  branch's release plan or configuration says, and never marks one latest or moves a floating tag.
- **Edge has its own workflow and its own ship stage.** That workflow does not refer to the ship stage
  that holds the release key. A repository opts in to it in `.toleo.yaml`.
- **Only the build stage runs the released branch's code**, and it holds no secret and leaves nothing,
  a cache included, that a later run of the default branch restores. The jobs that tag, ship and
  announce take toleo and their scripts from the default branch, and treat the released branch as data.
- **toleo does not check how a hotfix branch is protected**, as it does not check the default branch.
  GitHub enforces the rules and the repository's owner sets them: `hotfix/*` needs the default branch's
  rules, and a limit on who may create such a branch, since one can be created already holding
  unreviewed commits.
- **A repository turns hotfixes on** with `pipeline.hotfix` in the default branch's `.toleo.yaml`. Setting
  it is its owner's statement that `hotfix/*` is protected. Without it toleo refuses a hotfix, and does
  not render the workflow that starts one.
- **Anyone with write access may publish edge**, never from a fork; a repository that wants an approval
  adds a required reviewer to the edge environment.

## Alternatives considered

- **Admitting `hotfix/*` to the environment.** Rejected: a push to such a branch could change the
  workflow and read the key.
- **Comparing the branch's rules with the default branch's, and tracing every commit to a pull request.**
  Rejected: it makes toleo a judge of repository settings, which it is not for the default branch, and a
  read token cannot see every setting that matters, such as who may bypass a rule.
- **Accepting hotfixes without turning them on.** Rejected: a repository that protects only its default
  branch would, on updating its workflow, let anyone with write access release their own unreviewed
  branch as stable.
- **Receiving `pull_request_target` in the release workflow.** Rejected: an owner would have to allow the
  blocked event for the workflow that builds the branch and signs releases.
- **One workflow or ship stage that switches on the channel.** Rejected: one wrong condition would sign
  unreviewed code with the release key.

## Consequences

- A repository that turns hotfixes on without protecting `hotfix/*` lets anyone with write access publish
  a signed stable release. toleo documents this and cannot detect it.
- A public repository allows `pull_request_target` for `toleo-hotfix.yml` in its Actions policy once, or
  starts each hotfix run by hand.
- The default branch's build stage builds older code, so it has to stay able to.
- A ship stage is the repository's own file, for a hotfix as for an edge build, and is given the commit
  being released. toleo states that it must not run that commit's code, and cannot enforce it.
