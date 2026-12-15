---
name: publish-reads-local-tags-only
kind: gotcha
description: publish decides what is done from local tags, so a run killed between tag creation and push leaves tags that a re-run in the same checkout counts as tagged.
anchors:
  - path: source/toleo/internal/publish/publish.go
    blob: 267acb916c9e
  - path: source/toleo/internal/publish/tag.go
    blob: fcdfb59c1f3f
confidence: verified
---

`Determine` reads existing tags through `allTags` (`source/toleo/internal/publish/publish.go:164`, `:215-218`, `g.Tags`, local). `Publish` creates the tags locally and pushes them in one atomic push, deleting the ones it created if a tag or the push fails (`source/toleo/internal/publish/tag.go:200-250`), so an ordinary failure leaves nothing. A process killed between creation and push never reaches that cleanup, and a re-run in the same checkout sees the tags as done. CI starts from a fresh checkout each run. `drift` (`publish.go:281-290`) compares git tree hashes (`TreeHash`).
