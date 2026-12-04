# 0027. The tool is named `toleo` and lives under a personal account

Status: accepted. Supersedes the name decision of [ADR 0022](0022-a-polyglot-release-pipeline-for-any-forge-and-ci.md).

Date: 2026-12-04

## Context

ADR 0022 named the tool, its organisation, binary, configuration file, generated files and module path
`toleomoja`, so that the organisation, the module path and the action path agreed. With no second
repository ([ADR 0026](0026-the-release-pipeline-is-rendered-into-each-repository.md)), the
organisation would hold one repository.

## Decision

The tool, its binary, its configuration file `.toleo.yaml`, its generated files and its source
directory are named `toleo`. The repository is `pedromvgomes/toleo` and the module path is
`github.com/pedromvgomes/toleo`. The earlier name was `toleomoja`.

## Alternatives considered

- **Keeping the `toleomoja` organisation:** a second namespace to maintain for one repository.
- **A new organisation:** the same cost for no gain while there is one repository and one maintainer.

## Consequences

- The module path and the repository slug name the account. Nothing imports the tool today (it ships
  as signed binaries, and its packages are under `internal/`), so this move costs a rename. A later
  move would cost more: by then the slug is in released binaries' update identity, in every
  repository's rendered install step (each needs a `repo sync`), in the stack URL other repositories
  adopt (ADR 0015) and in issue and ADR links.
- Until the repository is transferred, the workflows and the documentation point at
  `pedromvgomes/toleo`, which does not exist. No tag or Release exists, and the pipeline starts only
  when `.toleo/release.yaml` changes, so nothing is released in that window.
- The required checks `ci-gate` and `lydite/referral` and the `release` environment have to exist on
  the new repository.
