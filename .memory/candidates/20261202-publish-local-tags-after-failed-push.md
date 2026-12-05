---
about: "why publish reads only local tags: a run killed between tag creation and push leaves tags that Determine counts as done"
saw:
  - "source/toleomoja/internal/publish/publish.go"
  - "source/toleomoja/internal/publish/tag.go"
---

`Determine` in `source/toleomoja/internal/publish/publish.go` reads existing tags from the local
repository and treats a tag at the release commit as done. `Publish` in
`source/toleomoja/internal/publish/tag.go` creates the annotated tags locally, pushes them with one
atomic push, and deletes the tags it created when a tag or the push fails, so an ordinary failure
leaves nothing behind. A run killed between tag creation and push never reaches that cleanup: a
re-run in the same checkout counts those tags as tagged and skips the push, and `StageRelease` and `PublishRelease`
carry the release commit as `target_commitish`, so GitHub creates each missing tag there as a
lightweight tag rather than toleomoja's annotated one. CI avoids this because every run starts from a
fresh checkout. The drift check in `publish.go` compares a git tree hash, while ADR 0019 describes
recomputing the module-zip hash.
