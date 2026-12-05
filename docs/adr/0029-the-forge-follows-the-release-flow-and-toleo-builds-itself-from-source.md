# 0029. The forge follows the release flow, and toleo builds itself from source

Status: accepted. Supersedes [0023](0023-actions-repository-contract-and-first-releases.md) in part,
[0026](0026-the-release-pipeline-is-rendered-into-each-repository.md) in part and
[0028](0028-the-release-pipeline-is-a-job-chain-per-module-over-two-seams.md) in part. Restores the
build from source at the commit of [0017](0017-self-release-by-dogfooding.md), which 0026 overrode.

Date: 2026-12-05

## Context

ADR 0028 draws a forge seam with declared capabilities, a draft Release being one, and a CI-platform
seam that renders the pipeline. Detailing them left three questions open: what `publish` does on a
forge without drafts, how a job per module learns its own share of a plan that exists only at run
time, and how this repository releases a toleo whose rendering or behaviour breaks the previous
release, which is the one its pipeline would install.

## Decision

- **The forge interface follows the release flow, not GitHub's API.** Its release steps are: stage a
  Release, attach assets to it, finalize it, and report whether a tag's Release is final. `publish`
  calls them in the same order on every forge and never branches on a capability. What staging and
  finalizing mean on a forge without drafts, including any window in which a published Release lacks
  its assets, is that forge implementation's to decide. Capabilities are declared for callers and tests
  to read. Moving the floating major tag stays toleo's, in `--finalize`.
- **The CI platform splits the plan per module.** `publish --plan --json` stays the neutral output. The
  GitHub implementation renders a plan job that turns it into one output per module and fails, naming
  the module, when a planned module has no chain. Each module's jobs gate on their own output. No toleo
  flag exists for this.
- **toleo's own repository builds toleo from source.** When the GitHub implementation renders for the
  `pedromvgomes/toleo` repository, the install action builds the tool from the checked-out commit
  instead of downloading and verifying the latest release. Every other repository always downloads
  and verifies. The check is a repository name, and it lives in the GitHub implementation, not in the
  neutral model.
- **A change to the rendering re-renders this repository in the same pull request.** The test that
  compares the committed managed files with the rendering of HEAD stays.

## Alternatives considered

- **`publish` branching on the draft capability**, publishing in `--assets` when there are no drafts:
  it puts each forge's coping strategy into the core, and the next forge brings a different one.
- **A `--emit` flag writing per-module outputs through the platform seam:** a second run-time half of
  the seam, for what a short rendered script does with the existing JSON.
- **Detecting toleo's own workspace by its Go module path:** independent of the forge, but more
  machinery for one repository whose name is fixed.
- **This repository always running the latest release (0026):** a release that breaks the previous
  tool's rendering or behaviour can then be released only by hand.

## What this supersedes

- From 0026: the pipeline always runs a released tool, this repository's included, which overrode the
  build from source of 0017 that this repository runs again; a template change
  does not update the committed `toleo.yml` in the same pull request; no test compares the committed
  `toleo.yml` to the rendering of HEAD.
- From 0023: the hand release as a committed workflow and the tool's 0.1.0 made by hand; the first
  release runs through the generated pipeline, with no hand release.
- From 0028: the reading that a capability changes what `publish` does.

## Consequences

- A forge without drafts is tested through the same flow as GitHub, with a fake that has none.
- This repository's switch to the rendered pipeline happens with the change to the rendering, not
  after a release.
- Renaming or moving this repository changes how its pipeline installs the tool.
