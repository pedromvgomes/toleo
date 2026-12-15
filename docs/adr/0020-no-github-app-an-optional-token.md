# 0020. No GitHub App; an optional token

Status: accepted, superseded in part by [0032](0032-release-tidies-the-go-modules-and-a-bot-app-cleans-up-go-work.md): the cleanup job uses a bot app. Supersedes [ADR 0006](0006-release-token-per-repository-github-app.md).

Date: 2026-12-03

## Context

[ADR 0006](0006-release-token-per-repository-github-app.md) required a GitHub App per repository, so
that the tags `toleo publish` pushed started the workflows that listen for tags. The release
pipeline has no such workflow to start: what has to follow a tag, the repository's own publishing,
is a stage of the same workflow run ([ADR 0021](0021-build-before-tag-draft-releases-one-shot-module-versions.md)).
Starting from the tag was the only job the App had.

## Decision

- toleo has no GitHub App. `toleo init` creates none, and the action and the reusable workflows
  take no App id or private key.
- Work that follows the tag is chained with `needs:` inside one workflow run, so it needs no tag
  trigger.
- One optional secret, `token` (the repository's `TOLEO_TOKEN`), is the escape hatch. The stages
  that tag, create Releases and publish them act with it, and with `github.token` when it is unset.
  A repository whose tags or Releases must start other workflows passes a token it created itself.

## Alternatives considered

- **Keep the App as an optional feature.** Rejected: it is code and documentation for no consumer
  the pipeline has. The browser manifest flow, App JWTs and sealed-box secrets are a large surface to
  keep tested and secure.
- **Dispatch workflows from `publish`.** Deferred: a `workflow_dispatch` needs `actions: write` on
  every caller. It is revisited when a ship workflow cannot live in the caller's own repository.
- **A personal access token only.** Rejected as the requirement: it ties the release to a person
  and stops working when they leave or it expires. As the optional token it remains available.

## Consequences

- Setup needs no browser step and no secret; a repository that only tags and publishes Releases
  works with `github.token`.
- Tags and Releases pushed with `github.token` start no other workflow. A repository that wants one
  to start chains it with `needs:` or passes a token.
- An organisation that forbids personal access tokens and wants a bot identity mints a token itself
  and passes it as `TOLEO_TOKEN`.
- A GitHub App flow is reintroduced only with a concrete use that `needs:` and a token do not serve.
