# 0023. The actions repository's contract with the tool, and the first releases

Status: accepted, superseded in part by [0026](0026-the-release-pipeline-is-rendered-into-each-repository.md): the pipeline is rendered into each repository and there is no actions repository. Superseded in part by [0029](0029-the-forge-follows-the-release-flow-and-toleo-builds-itself-from-source.md): the first release runs through the generated pipeline (`toleo release`, merge the release pull request; plan, build, tag, ship, announce), with no hand release.

Date: 2026-12-03

## Context

[ADR 0022](0022-a-polyglot-release-pipeline-for-any-forge-and-ci.md) moves the action and the reusable
workflows to `toleomoja/actions`. It leaves open how the actions' major relates to a tool that is
v0, how the two repositories are tested against each other, and in what order the first releases
happen.

## Decision

- **The language contract.** A language adapter loads a module (name, version, requirements on
  sibling modules, default distribution) and implements four stages: prepare, resolve, verify,
  check. Loading is the prerequisite of the module graph, not a fifth stage. `generic` loads no
  requirements and returns nothing from any stage; tag-level verification (tag exists, Release
  public, floating major moved) is the pipeline's, applied to every module.
- **`distribution` is optional per module.** `language` is required. `distribution` overrides the
  language's default; the (language, distribution) pair is checked against the in-code registry when
  the configuration loads, and an unsupported pair is an error that names the supported ones.
- **The actions' major equals the tool's major, and the actions always have a floating major tag,
  v0 included.** `setup` installs the newest tool release whose major is the actions' own, so
  actions v0.y.z installs the newest tool v0.\*. `repo sync` renders `uses:` with the floating major
  of the tool's own version: tool v0.20.0 renders `actions@v0` and tool v1.0.1 renders `actions@v1`,
  so no pin constant is kept and callers never pin an exact actions tag. This replaces
  [ADR 0022](0022-a-polyglot-release-pipeline-for-any-forge-and-ci.md)'s rule that callers pin the
  exact tag before 1.0, and it means a module with `float_major` floats a v0 too (a pre-release
  still never floats). The actions reach 1.0.0 with or after the tool, and a tool major needs an
  actions major. A `version` input forces an exact tool version.
- **The caller tells `setup` the major.** A composite action cannot learn the ref it was called by,
  and a local call has none. The rendered caller passes `version: v<major>`, the major of the tool
  that rendered it, and `setup` resolves the newest tool release within it.
- **`pipeline.source`.** `release` (the default) calls `toleomoja/actions@v<major>`; `local` calls
  the repository's own workflows. Neither builds the tool from the checkout: the pipeline always runs
  a released tool, so `version: source` is no longer rendered. A bug in the released tool's publish
  path is therefore fixed by a hand release, not by the pipeline.
- **No cross-repository tests.** The actions repository's CI is actionlint, shellcheck and a
  structure check of its YAML, and never runs the tool. The tool's CI does not run the pipeline
  against the actions. The self-releases are the end-to-end proof. There is no proving-ground
  repository and no `edge` source.
- **Contract changes are ordered.** A change the actions need from the tool releases the tool first and
  then the actions. A change to what the actions require of callers is a new actions major, or a minor
  before 1.0.
- **The hand release is a committed workflow.** `MINISIGN_KEY` lives in the `release` environment,
  which only a workflow run reaches, so the hand release is a `workflow_dispatch` workflow that a
  person starts on the default branch: it builds with goreleaser, creates the tag and the Release,
  and signs `checksums.txt`. It stays as the recovery path for a broken released tool. It is the one
  exception to never creating a tag by hand.
- **Order of the first releases.** The tool's 0.1.0 is made by hand and signed with the release key.
  The actions' first release goes through the pipeline next, calling its own workflows and installing
  tool 0.1.0, and creates the `v0` tag. The tool's first pipeline release comes last, calling
  `actions@v0`, because the floating tag has to exist before a caller can use it.

## Alternatives considered

- **A minimum tool version declared by each actions release:** enforces the ordering by machine, at the
  cost of a constant to keep current. Deferred; the ordering is a documented rule until it drifts.
- **A cross-repository end-to-end check or a nightly proving-ground repository:** the lydite actions
  have neither, and a repository released this often does not repay the upkeep.
- **An embedded `ActionsVersion` constant, rendered as the exact tag before 1.0:** names exactly the
  actions a tool was tested with, at the cost of a hand-bumped constant; the floating major is
  preferred.
- **Exact tool version baked into each actions release:** reproducible, but every tool release would
  need an actions release.
- **The tool calling `toleomoja/actions@main` until a tag exists:** keeps the original order of the
  first releases, but adds a source value that is thrown away and runs unpinned code in a release job.

## Consequences

- The Go tests that guard `action.yml` and the workflows (pins, ordering, key match) are dropped with the
  move; what actionlint cannot assert is a documented rule.
- `pipeline.source: local` remains for a repository that holds its own workflows, which the actions
  repository is.
