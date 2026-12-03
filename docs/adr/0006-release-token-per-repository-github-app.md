# 0006. Release token: a per-repository GitHub App

Status: superseded by [ADR 0020](0020-no-github-app-an-optional-token.md).

Date: 2026-12-01

## Context

Publishing pushes tags, creates GitHub Releases, and opens or updates the release pull request.
The token that does this decides whether those events trigger further workflows, whose identity
they carry, and who has to keep it valid.

## Decision

Each repository uses its own GitHub App.

- `toleomoja init --app` runs GitHub's App-manifest flow. The user clicks "Create" and then
  "Install"; toleomoja stores the App id and private key as encrypted repository secrets.
- The reusable workflow requires those secrets and mints an installation token for each run.

## Alternatives considered

- **`GITHUB_TOKEN`.** Rejected: tags pushed with it trigger no workflows, so nothing downstream of a
  release would run.
- **A personal access token.** Rejected: it is tied to a person, carries their permissions, and
  stops working when they leave or it expires.
- **A shared vipengele App.** Rejected: every repository would need tokens for one App, which means
  running a hosted token broker to mint them.

## Consequences

- Release events trigger workflows like any other push, under an identity that belongs to the
  repository.
- Setup is two clicks in the browser, driven by `init`.
- The App's private key is a repository secret; rotating it is a repository-level operation.
- Documentation and examples refer to the App by placeholder, such as `<APP_ID>`.
