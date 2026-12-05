---
about: "why publish --module narrows Result.Releases before Plan: tag, Assets, Finalize and Verify all read only that slice"
saw:
  - "source/toleo/internal/publish/module.go"
  - "source/toleo/internal/publish/command.go"
  - "source/toleo/internal/publish/tag.go"
---

`Result.forModule` in `source/toleo/internal/publish/module.go` replaces `Result.Releases` with the one planned release of the named module. `run` in `source/toleo/internal/publish/command.go` calls it right after `open`, before `Plan`, so `tag` in `source/toleo/internal/publish/tag.go` (which pushes `res.Pending()`), `Assets`, `Finalize` and `Verify` need no module parameter. The `requirement-untagged` guard runs on the unnarrowed releases, because the requirements are the other releases of the plan, and it runs in `--dry-run` too since a requirement's `Tagged` comes from git, which a dry run does not change. A result with no workspace (no plan) is returned as it is, so a bad `--module` path is only a usage error when a plan exists.
