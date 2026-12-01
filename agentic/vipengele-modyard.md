# Vipengele Modyard

The `vipengele/modyard` repo: a release tool for multi-module Go monorepos — independent versions
per module, conventional-commit release pull requests, and dependency-ordered tagging.

## Layout

- One Go module, `github.com/vipengele/modyard`: `go.mod` and `go.sum` sit at the root, and every
  package lives under `source/`. Nothing else at the root builds.
- `source/cmd/modyard` is the binary: a shell that builds the App and exits with its code.
- Everything else lives under `source/internal/` — modyard is a tool, not a library, and no other
  module may import its packages, not even by mistake. `source/internal/app` builds the App on
  `go.vipengele.org/cli` (the framework gt uses) with `version` and `update`; a new command is a
  `spec.Command` added there, or in a package of its own under `source/internal/`.
- Releases are signed with the minisign key embedded from `source/internal/app/minisign.pub`.

## Coverage

The target is 100% statement coverage, enforced by lydite's `coverage.floor: 100` in
`.lydite/config.yml`. Every change ships the tests that keep it there; reach process boundaries
through seams (`app.Deps`, `main.exit`) rather than leaving them untested.

## Governance

- `.gt-repo.yaml` is the source of truth for the governance files. Edit it, then run
  `gt repo sync`; `gt repo check` reports drift. Files headed `Managed by gt` are rendered — never
  edit them by hand. `ci-preflight.yml`, `ci-build.yml` and `ci-test.yml` are this repository's own:
  gt created them once and never touches them again.
- Branch protection and merge settings come from `gt repo settings apply`. Two checks are required:
  `ci-gate` and `lydite/referral`. A referral is cleared with a `/lydite clear` comment on the pull
  request.
- `.lydite/components.yml` declares what lydite builds, tests and scans. Every Go module gets a
  component, and every module directory gets a `gomod` entry under `dependabot:` in `.gt-repo.yaml`.
- Pull requests are squash-merged and the title is the commit message, so it must be a
  Conventional Commit.
