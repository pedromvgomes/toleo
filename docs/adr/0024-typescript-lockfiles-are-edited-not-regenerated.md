# 0024. TypeScript lockfiles are edited, not regenerated

Status: accepted, superseded in part by [0034](0034-releases-have-a-channel-and-a-base.md).

Date: 2026-12-04

## Context

[ADR 0022](0022-a-polyglot-release-pipeline-for-any-forge-and-ci.md) makes refreshing a language's
lock data part of *prepare*, in the release pull request. A TypeScript workspace whose `package.json`
versions are stamped but whose lockfile is not fails `npm ci`, `pnpm install --frozen-lockfile` and
`yarn install --immutable`. The workspaces the tool is for are managed by npm, pnpm or yarn (v1 or
berry), with lerna, when present, running on top of one of them.

## Decision

- **npm, pnpm and yarn are supported.** The manager is told by the lockfile at the workspace root:
  `package-lock.json`, `pnpm-lock.yaml` or `yarn.lock` (v1 or berry, told by its header). A root with
  none, or with more than one, is an error. `lerna.json` is ignored; lerna's own versioning must be
  off, because the tool owns the versions.
- **Prepare edits the lockfile directly.** It changes only the entries that describe workspace
  modules: the version recorded for each released module and the specifiers that name a released
  sibling. Every other byte is kept. No package manager runs in the release job, nothing is fetched,
  and the result is the same on every machine, as the go.sum lines of
  [ADR 0019](0019-go-sum-before-tag.md) are.
- **Requirements on siblings keep their form.** A range keeps its operator (`^1.2.0` becomes
  `^1.3.0`, an exact version stays exact); a `workspace:` specifier is left as it is, since the
  manager replaces it when it publishes.

## Alternatives considered

- **Running the manager in lockfile-only mode** (`npm install --package-lock-only`,
  `pnpm install --lockfile-only`, `yarn install --mode update-lockfile`): always what the manager
  would write, but the release job then needs each manager (and corepack for berry) on its path,
  berry rewrites checksums and may fetch, and a lockfile change can carry unrelated resolution
  drift into the release pull request.
- **npm and pnpm only:** smaller, but a yarn workspace, and lerna on yarn, could not adopt the tool.

## Consequences

- Each lockfile format is a small editor with its own tests; a format the editors do not recognise
  fails the release rather than producing a lockfile the manager rejects.
- A change in a manager's lockfile format is a change to the tool.
