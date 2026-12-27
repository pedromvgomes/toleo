---
about: "Which managers break when a sibling's pre-release falls outside a dependent's range: npm fails npm ci, yarn berry fails --immutable, yarn v1 and pnpm with link-workspace-packages do not fail"
saw:
  - source/toleo/internal/language/typescript/pin.go
  - source/toleo/internal/language/typescript/seal.go
---

Experiment (npm 10.9.9, pnpm 10.28.0, yarn 1.22.22, yarn 4.19.0), workspace b -> a, a released as a pre-release (or a new major) by `toleo release --no-pr` with b skipped, then the frozen install:

- npm: `npm ci` fails (E404 for an unpublished name, EUSAGE "Missing: x@v from lock file" for a published one). A `*` range is accepted and stays linked.
- yarn v1: fails when the name has no registry match; when it has one, exit 0 and b silently gets the registry copy.
- yarn berry, plain range: fails. `workspace:^` and `workspace:*` pass; `workspace:^1.1.0` fails "Workspace not found".
- pnpm, default settings: a plain range is not linked to the sibling at all (resolved from the registry). With `workspace:` or `linkWorkspacePackages: true`, `--frozen-lockfile` passes and links the pre-release even though the range excludes it.

The range-updated form (b releasing, `^1.2.0-beta.1`) passes `npm ci`, yarn v1 and pnpm, and stays valid after a is promoted to 1.2.0 (npm, yarn v1).
