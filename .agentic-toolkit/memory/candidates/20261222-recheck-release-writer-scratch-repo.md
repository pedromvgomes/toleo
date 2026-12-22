---
about: "the release writer computes go.sum and tree hashes in a scratch bare repository; its archive holds only the given module paths and the root LICENSE"
saw:
  - source/toleo/internal/release/write.go
targets: release-writer-scratch-repo
verdict: still-true
---

In `source/toleo/internal/release/write.go`, `Writer.compute` computes the go.sum and tree hashes in a throwaway bare repository, leaving the released repository's index, refs and working tree untouched. `Writer.openScratch` and `scratch.init` borrow the repository's objects through `objects/info/alternates` and seed the index with `read-tree` of the release base. `scratch.stage` writes each staged file with `git hash-object -w --path=` in the released repository, so the blob lands in its object store filtered as `git add` would filter it. `scratch.commit` builds the commit with `write-tree` and `commit-tree`, and `compute` reads each release's `TreeHash` from that commit. `releaseTree.Snapshot` archives only the paths it is given plus `rootLicense`, the latter only when the base tree holds it.
