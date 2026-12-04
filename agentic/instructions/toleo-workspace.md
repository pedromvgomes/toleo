---
description: This repository releases its modules with toleo; go.work stays out of git and no tag is made by hand.
---

## Releasing with toleo

This repository's modules, Go, TypeScript or generic, are versioned and released by toleo, configured in
`.toleo.yaml`. Before releasing, versioning or tagging anything, editing `.toleo.yaml`,
adding a module, or answering which modules changed, load the `toleo` skill.

Two rules hold without exception:

- **Never commit `go.work` or `go.work.sum`.** `toleo init` generates them from
  `.toleo.yaml` and keeps them in `.gitignore`. A committed workspace file makes every
  build in the repository resolve the other Go modules from the working tree instead of from
  the versions their `go.mod` files require.
- **Never create a tag or a GitHub Release by hand.** A release is `toleo release`
  followed by merging the pull request it opens; the merge tags every module in dependency
  order and publishes its GitHub Release. A hand-made tag is a version no release plan
  produced, which no changelog records and whose `go.sum` lines (for a Go module) nothing verified.
