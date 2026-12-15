---
about: "how publish completes the staged release flow on a forge without drafts, and why Plan treats not found as unfinished"
saw:
  - "source/toleo/internal/publish/stage.go"
  - "source/toleo/internal/forge/forgetest/fake.go"
  - "source/toleo/internal/github/rest.go"
---

`publish` never branches on `forge.Capabilities`: `Plan` in `source/toleo/internal/publish/stage.go` treats a
release that `FindRelease` reports not found, or not `Final`, as unfinished, and `finish` publishes a found
release with `FinalizeRelease` or, when none was found, calls `PublishRelease`. On GitHub a read token sees no
drafts (`REST.FindRelease` in `source/toleo/internal/github/rest.go` lists releases), so a staged draft reads as
not found. A forge without drafts hides its staged release the same way, so its `PublishRelease` of a tag
holding a staged release has to finalize that release with its attached files, which `forgetest.Fake`
`WithoutDrafts` does in `source/toleo/internal/forge/forgetest/fake.go`.
