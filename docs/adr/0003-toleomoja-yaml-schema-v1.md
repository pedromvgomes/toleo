# 0003. `.toleomoja.yaml` schema v1

Status: accepted.

Date: 2026-12-01

## Context

toleomoja needs per-repository configuration: which modules it releases, how their tags are named,
how they respond to their dependencies' releases, and where release pull requests are opened. The
file must be versioned so that the schema can change without misreading older files.

## Decision

The configuration lives in `.toleomoja.yaml` at the repository root:

```yaml
version: 1
modules:
  - path: libs/foo           # module directory, relative to the repository root
    tag_prefix: libs/foo     # defaults to path; "" means bare vX.Y.Z tags
    bump_on: [libs/bar]      # or: all (ADR 0005)
    initial_version: v0.1.0  # first suggested version (ADR 0009)
    bootstrap_sha: <SHA>     # where history starts for an untagged module (ADR 0009)
    float_major: true        # maintain a floating major tag such as libs/foo/v1
    fetchable: true          # false when the go command cannot fetch the module from its origin
exclude:
  - examples/demo            # go.mod directories toleomoja ignores (ADR 0004)
defaults:
  bump_on: all
  initial_version: v0.1.0
release:
  branch: toleomoja/release    # the release pull request's branch; this is the default
```

- `version` is required and is `1`.
- `tag_prefix` defaults to the module's `path`. An empty string means bare `vX.Y.Z` tags, for a
  module at the repository root or a module whose tags are the repository's own.
- `fetchable` defaults to `true`. A module that sets it to `false` is one the go command cannot
  fetch, such as a module whose path is not its directory in the repository. Nothing that needs its
  released versions to resolve from the network is done for it: no `go.sum` lines in its
  dependents, no seeded proxy entry, no network verification, and its requires are left unbumped.
- `defaults` supplies `bump_on` and `initial_version` for any module that does not set them.
- `release.branch` defaults to `toleomoja/release`.

## Alternatives considered

- **No schema version.** Rejected: a later schema change could not be told apart from a malformed
  file, and older binaries would misread newer files instead of refusing them.
- **Derive the tag prefix only from the path, with no override.** Rejected: a root module, or a
  repository whose own tags belong to one module, needs bare `vX.Y.Z` tags, which Go requires for a
  module at the repository root.
- **Configuration in `go.mod` comments or per-module files.** Rejected: settings that span modules —
  defaults, exclusions, the release branch — would have no single home, and per-module files
  scatter the release policy across the tree.

## Consequences

- `toleomoja` refuses a file whose `version` it does not know.
- Each module's settings are explicit and reviewable in one file.
- A schema change is a new `version` with its own reader.
