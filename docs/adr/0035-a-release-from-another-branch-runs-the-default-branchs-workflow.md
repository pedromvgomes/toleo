# 0035. A release from another branch runs the default branch's workflow

Status: accepted. Relates to [0028](0028-the-release-pipeline-is-a-job-chain-per-module-over-two-seams.md)
and [0034](0034-releases-have-a-channel-and-a-base.md).

Date: 2026-12-27

## Context

Stored secrets, such as a signing key, live in environments restricted to the default branch. Hotfix
and edge releases build other branches. An environment that also admitted those branches would hand
its secrets to whatever workflow file the branch carries.

## Decision

- **The run always belongs to the default branch**: its workflow file and its ref. The branch being
  released is an input. Environments keep admitting the default branch only.
- **Merging the release pull request starts the run, through a workflow of its own.** `toleo repo sync`
  puts a small managed workflow, `toleo-hotfix.yml`, on the default branch. It receives the `pull_request`
  event, type `closed`, and when the pull request merged into `hotfix/*` and changes the release plan, it
  dispatches the release workflow on the default branch. It checks out nothing and holds no stored secret.
  A retry by hand is the same dispatch.
- **GitHub runs the hotfix branch's copy of that file**, with the pull request's own changes to it. The copy
  is not trusted, and changing it gains nothing: someone with write access can already dispatch the release
  workflow, and a pull request from a fork gets a read-only token, which cannot. The dispatched run checks
  the branch and its plan itself, and takes nothing but the branch's name from the dispatch.
- **A hotfix branch is in sync, like any branch toleo releases.** `toleo repo check` fails when a managed
  file is missing or differs from its rendering, but it renders from the branch's own `.toleo.yaml`, so it
  passes on a branch that never turned hotfixes on. `toleo release --base hotfix/<name>`, and
  `toleo check --release` on a pull request into `hotfix/*`, therefore refuse a branch whose own
  configuration lacks `pipeline.hotfix`. Without that, its merge would start nothing and nobody would be told.
- **Every release run waits its turn.** Hotfix runs share the release workflow's one concurrency group (0028),
  so releases never overlap, and the group sets `queue: max`. By default GitHub keeps one waiting run and
  cancels it when another arrives, and a run for one branch does not release another's.
- **toleo needs no GitHub default relaxed**, and starts no hotfix run on a push.
- **The run decides what kind of release it makes, never the branch.** With every run belonging to the
  default branch, the environment no longer separates branches, so this rule does. A run is stable or
  beta only for a commit on the default branch, and a hotfix only for a `hotfix/*` branch of a repository
  that has turned hotfixes on. Every other run is edge: it can create edge versions only, whatever the
  branch's release plan or configuration says, and never marks one latest or moves a floating tag.
- **Edge has its own workflow and its own ship stage.** That workflow does not refer to the ship stage
  that holds the release key. A repository opts in to it in `.toleo.yaml`.
- **Only the build stage runs the released branch's code**, and it holds no secret and leaves nothing,
  a cache included, that a later run of the default branch restores. The job that calls it sets
  `cache-mode: read`, which GitHub enforces on the job's token. The jobs that tag, ship and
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
- **Receiving `pull_request_target`**, which runs the default branch's file. Rejected: GitHub blocks it by
  default in public repositories, and an owner would have to allow the blocked event.
- **Running on a push to `hotfix/*`.** Rejected: any push to the branch, reviewed or not, would start it.
- **Polling the hotfix branches on a schedule.** Rejected: it is slow, and GitHub turns a schedule off in a
  public repository after 60 days without activity.
- **`workflow_run`.** Rejected: it still needs another workflow to run first on the hotfix branch.
- **Starting every hotfix run by hand.** Rejected as the only way: it is a step to forget after each merge.
  It stays as the retry.
- **One workflow or ship stage that switches on the channel.** Rejected: one wrong condition would sign
  unreviewed code with the release key.

## Consequences

- A repository that turns hotfixes on without protecting `hotfix/*` lets anyone with write access publish
  a signed stable release. toleo documents this and cannot detect it.
- A hotfix branch without `toleo-hotfix.yml` starts no run, whatever the default branch holds. A branch cut
  before hotfixes were turned on first gets `pipeline.hotfix` and the file `toleo repo sync` renders from it,
  through a pull request of its own that merges before `toleo release` runs.
- A repository that lints its workflows with actionlint needs an ignore rule for `cache-mode` and
  for the concurrency group's `queue` until actionlint accepts those keys, since the workflow is managed
  and cannot be edited.
- A merge made with `GITHUB_TOKEN` starts no workflow, so a person merges the release pull request, or the
  run is started by hand.
- The default branch's build stage builds older code, so it has to stay able to.
- A ship stage is the repository's own file, for a hotfix as for an edge build, and is given the commit
  being released. toleo states that it must not run that commit's code, and cannot enforce it.

## What was proven

In a public scratch repository, with a dummy secret in an environment limited to `main`:

1. **Start: passes with `pull_request`, fails with `pull_request_target`.** With no Actions policy, the
   `pull_request_target` run [ends in `startup_failure`](https://github.com/pedromvgomes/toleo-hotfix-proof/actions/runs/52245845468) and dispatches nothing. No policy
   allowing it was tried. With `pull_request`, a merged plan change [starts](https://github.com/pedromvgomes/toleo-hotfix-proof/actions/runs/52248290078) the
   [release run](https://github.com/pedromvgomes/toleo-hotfix-proof/actions/runs/52248315584), from `main`'s file with `GITHUB_REF` at `refs/heads/main`. A pull request
   closed without merging [is skipped](https://github.com/pedromvgomes/toleo-hotfix-proof/actions/runs/52248272041); a merge that leaves the plan alone, and a direct
   push, start nothing. A release pull request that adds the file [starts the run too](https://github.com/pedromvgomes/toleo-hotfix-proof/actions/runs/52249957442).
   A branch cut from a `main` that holds the file [starts it](https://github.com/pedromvgomes/toleo-hotfix-proof/actions/runs/52250375350); one cut before that
   starts nothing.
2. **Secret: passes.** The [dispatched run](https://github.com/pedromvgomes/toleo-hotfix-proof/actions/runs/52245820171) reads it. A changed workflow on `hotfix/a`,
   dispatched on that branch, [is refused](https://github.com/pedromvgomes/toleo-hotfix-proof/actions/runs/52246078675): `Branch "hotfix/a" is not allowed to deploy to
   release due to environment protection rules.`
3. **Cache: passes.** With `cache-mode: read` on the calling job, `actions/cache` and a direct call to the
   cache service with the job's token [are both refused](https://github.com/pedromvgomes/toleo-hotfix-proof/actions/runs/52245820171): `cache write denied: token has no
   writable scopes`. A run on `main` [finds neither key](https://github.com/pedromvgomes/toleo-hotfix-proof/actions/runs/52246147398).
4. **Tag and Release: passes.** `GITHUB_TOKEN` [creates both](https://github.com/pedromvgomes/toleo-hotfix-proof/actions/runs/52245820171) at a commit whose workflow
   files differ from `main`'s, so a hotfix does not need `TOLEO_TOKEN` for that.
5. **Ruleset on `hotfix/*`: passes with the right rules.** With "Restrict creations" and "Require a pull
   request before merging", an actor who may not bypass the ruleset [is refused both](https://github.com/pedromvgomes/toleo-hotfix-proof/actions/runs/52415857056):
   creating a branch that holds a new commit with `Reference update failed`, and pushing to an existing one
   with `Changes must be made through a pull request`. A maintainer on the bypass list can still create one.
   A ruleset that only blocks deletions and force pushes [stops neither](https://github.com/pedromvgomes/toleo-hotfix-proof/actions/runs/52300051870).
6. **actionlint: fails, with a workaround.** 1.7.12 [rejects both keys](https://github.com/pedromvgomes/toleo-hotfix-proof/actions/runs/52254783357): `unexpected key
   "cache-mode" for "job" section` and `unexpected key "queue" for "concurrency" section`. It passes with an
   `-ignore` for each.
7. **Queue: passes.** Four runs dispatched into one group with `queue: max` ran one at a time, in order, and
   none was cancelled: [first](https://github.com/pedromvgomes/toleo-hotfix-proof/actions/runs/52254772131), [second](https://github.com/pedromvgomes/toleo-hotfix-proof/actions/runs/52254774682), [third](https://github.com/pedromvgomes/toleo-hotfix-proof/actions/runs/52254777446) and
   [fourth](https://github.com/pedromvgomes/toleo-hotfix-proof/actions/runs/52254780441).
