---
description: This repository releases its Go modules with toleomoja; go.work stays out of git and no tag is made by hand.
---

## Releasing with toleomoja

This repository's Go modules are versioned and released by toleomoja, configured in
`.toleomoja.yaml`. Before releasing, versioning or tagging anything, editing `.toleomoja.yaml`,
adding a module, or answering which modules changed, load the `toleomoja` skill.

Two rules hold without exception:

- **Never commit `go.work` or `go.work.sum`.** `toleomoja init` generates them from
  `.toleomoja.yaml` and keeps them in `.gitignore`. A committed workspace file makes every
  build in the repository resolve the other modules from the working tree instead of from
  the versions their `go.mod` files require.
- **Never create a tag or a GitHub Release by hand.** A release is `toleomoja release`
  followed by merging the pull request it opens; the merge tags every module in dependency
  order and publishes its GitHub Release. A hand-made tag is a version no release plan
  produced, which no changelog records and whose `go.sum` lines nothing verified.
