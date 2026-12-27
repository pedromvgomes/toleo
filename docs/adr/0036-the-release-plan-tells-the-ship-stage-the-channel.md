# 0036. The release plan tells the ship stage the channel

Status: accepted. Relates to [0028](0028-the-release-pipeline-is-a-job-chain-per-module-over-two-seams.md)
and [0034](0034-releases-have-a-channel-and-a-base.md).

Date: 2026-12-27

## Context

The ship stage is a file each repository owns, and toleo never rewrites it. It has to know a release's
channel, because `npm publish` without a tag would give a beta to everyone. GitHub refuses to start a
workflow that passes an input the called workflow does not declare, and the generated pipeline installs
the newest toleo, so a change that demands an updated ship stage stops every repository's next release.

## Decision

- **The channel travels in the plan entry** the ship stage already receives: `channel` (`stable` or
  `beta`) and `latest`, true for the newest stable version of its module. No workflow input is added.
- **The scaffold contract becomes 3 and 2 stays valid.** A ship stage that names 3 states that it
  handles both fields. `toleo repo check` accepts either.
- **A release that is not a plain stable one needs a ship stage that names 3.** `toleo release`, the
  release pull request's check and `toleo publish` refuse it before anything is tagged. `toleo publish
  --plan` and `--assets` also refuse one that is tagged and not finished, before it is handed to the
  ship stage. A repository without a generated ship stage has nothing to update and is not refused.
- **`toleo publish` reads the ship stage at the commit the pipeline runs on**, not at the release commit,
  so a repository that merged too early updates the file and runs the pipeline again.
- **A Release is marked GitHub's "Latest" only when `latest` is true.** In a repository of several modules
  the last such Release published holds the mark, as before.

## Alternatives considered

- **New `channel` and `latest` inputs.** Rejected: every repository's pipeline would stop until its ship
  stage declared them.
- **Requiring contract 3 everywhere.** Rejected: it blocks stable releases that need nothing new.
- **Letting the ship stage read the version's suffix.** Rejected: it can recognise a beta that way, but
  not whether a stable version is the newest, and an old file would publish a beta to everyone silently.

## Consequences

- The contract line is a statement by the file's owner. toleo cannot check that the file does what it says.
