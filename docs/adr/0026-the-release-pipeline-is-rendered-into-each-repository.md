# 0026. The release pipeline is rendered into each repository

Status: accepted, superseded in part by [0028](0028-the-release-pipeline-is-a-job-chain-per-module-over-two-seams.md) (the inline install, one job per phase, the drift check over one file) and [0029](0029-the-forge-follows-the-release-flow-and-toleo-builds-itself-from-source.md) (this repository running a released tool, and syncing only after a release). Supersedes [0023](0023-actions-repository-contract-and-first-releases.md) in part,
[0022](0022-a-polyglot-release-pipeline-for-any-forge-and-ci.md) in part and
[0017](0017-self-release-by-dogfooding.md) in part.

Date: 2026-12-04

## Context

ADR 0022 put the action and the reusable workflows in their own repository, and ADR 0023 fixed the
contract between that repository and the tool. The design needs the actions' major to track the
tool's major even at v0, a floating `v0` tag as an exception, a fixed order for the first releases and
version plumbing in every caller, and nothing tests the two repositories against each other.
`repo sync` already renders a managed caller and two scaffolds into the repository after gt's split,
so the reusable workflows are the only part of the pipeline that lives elsewhere.

## Decision

- There is no actions repository, composite action or reusable workflow. `repo sync` renders the
  pipeline into the repository: the managed `toleo.yml` (the plan, tag and announce jobs and the
  release pull request checks, with the install step inline) and the scaffolds `toleo-build.yml` and
  `toleo-ship.yml`, as today.
- **Install.** The rendered file downloads the latest release with `gh release download`, verifies the
  minisign signature of `checksums.txt` against the public key rendered into the file and then the
  archive's SHA-256, and only then runs it. The scaffolds install the tool the same way. The framework's
  own `update` command cannot do this: it updates a binary that already exists.
- **Drift.** The first step after install is `toleo repo check`. It renders the managed file and
  compares it to the committed one, with no version numbers involved, and fails naming `repo sync`
  when they differ. A release that changes the template is therefore built by the previous release,
  which still renders the old file and finds no drift. Once the new tool is available, the next
  release fails the check until `repo sync` has been merged.
- **This repository follows the same rule.** A change to the templates does not update the committed
  `toleo.yml` in the same pull request: `repo sync` does, in a follow-up after the release. No test in
  this repository compares the committed `toleo.yml` to the rendering of HEAD.
- `pipeline.source` is removed. The pipeline always runs a released tool, this repository's own
  included.
- `float_major` does not float a v0. The rule that it does existed to give the actions repository a
  `v0` tag; the floating tag follows from v1.0.0 on, and never for a pre-release.
- **First releases.** The tool's first release is made by hand with the release key. The next goes
  through the pipeline.

## What this supersedes

- From 0023: the actions' major tracking the tool's, the floating `v0` tag, the major handed to
  `setup`, `pipeline.source: release|local` and `version: source`, the rule that contract changes are
  ordered across repositories, and the rule that no tests span two repositories.
- From 0022: the bullet putting the action and reusable workflows in their own `actions` repository,
  including that repository releasing itself as a `generic` module, its rejected alternative "action and
  workflows in the tool's repository", and the exact-tag pin before 1.0.
- From 0017: building the tool from source at the merge commit.

## What stays from 0023

- A language adapter loads a module and implements prepare, resolve, verify and check. Loading is not a
  stage, `generic` returns nothing from any stage, and tag-level verification belongs to the pipeline
  for every module.
- `language` is required and `distribution` is optional per module. The pair is checked against the
  in-code registry when the configuration loads, and an unsupported pair is an error naming the
  supported ones.
- The hand release is a committed `workflow_dispatch` workflow, because `MINISIGN_KEY` lives in the
  `release` environment. It builds with goreleaser, creates the tag and the Release and signs
  `checksums.txt`. It is the recovery path for a broken released tool and the one exception to never
  creating a tag by hand.

## Alternatives considered

- **The actions repository of ADR 0023:** a fix to the installer or a workflow reaches callers through
  the floating major without a pull request. It is rejected for the machinery listed under Context,
  which exists only to serve that.
- **Pinning the version in the rendered file:** reproducible, but no tool fix reaches a repository
  without a pull request, and the tool is small enough that the latest release is the safe default.

## Consequences

- A fix to the install step or the template reaches a repository as a `repo sync` pull request, and the
  install step is duplicated into every repository.
- A repository whose next release comes after a template change cannot release until it has synced.
- The Go tests that guard `action.yml` and the reusable workflows become tests of the rendered output.
- The backlog items built on an actions repository are removed or rewritten.
