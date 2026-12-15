---
name: publish-module-narrows-releases-first
kind: rationale
description: publish --module narrows Result.Releases before Plan, so tag, Assets, Finalize and Verify need no module parameter; the requirement-untagged guard runs on the unnarrowed set, in dry runs too.
anchors:
  - path: source/toleo/internal/publish/module.go
    blob: 93fb268cf8c7
  - path: source/toleo/internal/publish/command.go
    blob: 88a1e80f29d9
confidence: verified
---

`Result.forModule` (`source/toleo/internal/publish/module.go:26-57`) replaces `Releases` with the module's one planned release. `command.go:455-459` calls it before `Plan` and the stage switch, so everything downstream reads only that slice. The `requirement-untagged` check iterates the unnarrowed releases (`module.go:45-49`) and runs in dry runs too, since a release's `Tagged` comes from git. A result with no workspace is returned unchanged (`module.go:27`), so a bad `--module` is a usage error only when a plan exists (`module.go:33`).
