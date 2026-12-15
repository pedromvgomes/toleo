---
name: forge-without-drafts-publish-finalizes-staged
kind: gotcha
description: "publish never branches on forge capabilities: a staged release that FindRelease reports not found is unfinished, so PublishRelease on a draftless forge must finalize the staged release with its assets."
anchors:
  - path: source/toleo/internal/publish/stage.go
    blob: 9838be442b3d
  - path: source/toleo/internal/forge/forgetest/fake.go
    blob: fd230252f11e
confidence: verified
---

`Plan` in `source/toleo/internal/publish/stage.go:59-65` treats a release `FindRelease` reports not found, or not `Final`, as unfinished. On GitHub a read token sees no drafts, so a staged draft reads as not found; a forge without drafts hides its staged release the same way. Its `PublishRelease` of a tag holding a staged release therefore has to finalize that release with its attached files, which `forgetest.Fake` built `WithoutDrafts` models (`source/toleo/internal/forge/forgetest/fake.go:206-267`).
