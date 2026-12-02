---
about: "why publish assumes a fresh checkout: tags created locally before a failed push count as already tagged on re-run"
saw:
  - "source/modyard/internal/publish/publish.go"
  - "source/modyard/internal/publish/tag.go"
---

`Determine` in `source/modyard/internal/publish/publish.go` reads existing tags from the local
repository and treats a tag at the release commit as done. `Publish` in
`source/modyard/internal/publish/tag.go` creates every annotated tag locally and then pushes them with
one atomic push, so a failed push leaves the local tags behind. A re-run in the same checkout counts them
as tagged, skips the push and creates the GitHub Release, which makes GitHub create the missing tag at the
default branch's head. CI avoids this because every run starts from a fresh checkout. The tree-hash drift
check in `publish.go` is a git tree hash, while ADR 0019 describes recomputing the module-zip hash.
