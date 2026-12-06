# 0028. The release pipeline is a job chain per module over two seams

Status: accepted, superseded in part by [0029](0029-the-forge-follows-the-release-flow-and-toleo-builds-itself-from-source.md). Supersedes [0026](0026-the-release-pipeline-is-rendered-into-each-repository.md) in
part, [0022](0022-a-polyglot-release-pipeline-for-any-forge-and-ci.md) in part and
[0021](0021-build-before-tag-draft-releases-one-shot-module-versions.md) in part.

Date: 2026-12-05

## Context

ADR 0026 rendered one workflow with one job per phase for the whole repository. A phase that must
set up a toolchain for one module and not another has nowhere to put it, and a failure in one
module's release stops every module's. The forge and CI-platform seams were to be built after the
templates (the order the backlog gave them), so that they would be drawn around them; but per-module
jobs and per-module `publish` are what the seams wrap, so rendering first means rendering twice.

## Decision

- **A job chain per module, in one workflow.** `repo sync` renders build, tag, ship and announce jobs
  for each module, behind one plan job. A module's jobs run when the release plan lists it as pending
  or unfinished. Each job needs the same-stage jobs of all its requirements, transitively, and runs
  when its own previous stage succeeded, every requirement the plan lists succeeded at the same
  stage, and no result is a failure. A requirement that failed or was skipped while the plan lists
  it stops its dependents; one the plan does not list, whose jobs are skipped, does not. The
  trigger stays `.toleo/release.yaml`: one release pull request releases several modules and the
  plan says which. One workflow-wide concurrency group queues runs without cancelling.
- **One workflow, not one per module.** Workflows cannot wait on each other without `workflow_run`
  chains or polling for tags.
- **`publish --module`** runs the assets, finalize and verify phases for one module and refuses while
  a planned requirement of it has no tag. A bare `publish` keeps its single atomic push; only the
  per-module phases tag a module alone, so a release can stop part way and the next run finishes it.
- **toleo does not build.** Build, ship and a new validate step are scaffolds the owner fills in. They
  declare a contract version in a header that `repo check` compares, since toleo otherwise never
  reads a scaffold. No template names a language: a language reports the toolchain it needs, and the
  CI platform maps its name to a setup step, with the version read at run time.
- **A managed local install action**, rendered next to the workflow, replaces the install steps ADR
  0026 put inline. It always downloads and verifies, signature then checksum, before running. A local
  action resolves from the workspace, so install and `toleo repo check` come before any checkout of
  another commit. The drift check cannot vouch for the action that installed it: on a pull request
  the action comes from the pull request's tree, and review of that tree is the trust boundary, as
  for the workflow itself.
- **Seams are drawn with their GitHub implementations**, and the renderer targets the platform
  interface. The platform seam stays experimental.
- Rendering depends on `.toleo.yaml` and the dependency graph, so a new requirement between modules
  is drift until `repo sync`.

## Alternatives considered

- **A workflow per module:** rejected for the cross-workflow ordering above.
- **Per-module build and ship behind one atomic tag push:** keeps tag atomicity, but a module's
  failed build then blocks every module's tag, which is the coupling this removes.
- **Inline install in every job (0026):** the security-critical script repeated per job and in every
  drift diff.
- **Seams after the templates:** the renderer would be reworked.

## What this supersedes

- From 0026: the inline install, one job per phase for the repository, the scaffolds installing the
  tool the same way, the drift check covering one managed file, and `pipeline.source` removal being
  all that changes the configuration.
- From 0022 and the backlog order: seams after the templates.
- From 0021: tagging every module in one push as the only form of `publish`.

## Consequences

- A repository's managed files change when its modules or their requirements change.
- Scaffolds written before the contract version fail `repo check` until the owner updates them.
- A partly released state is legal and is what the unfinished sweep finishes; a plan that lists a
  module the current workflow has no chain for fails in the plan job.
- Each module's jobs cost a runner.
- `pipeline.build_command`, `pipeline.test_command` and `pipeline.go_version` are removed.
