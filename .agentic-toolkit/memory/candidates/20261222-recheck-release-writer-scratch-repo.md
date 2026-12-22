---
about: "release writer scratch repo claim still holds; line pointers moved"
saw:
  - source/toleo/internal/release/write.go
targets: release-writer-scratch-repo
verdict: still-true
---

Re-read `source/toleo/internal/release/write.go`: `openScratch` at :466, alternates at :487, `read-tree` at :491, `hash-object -w --path=` at :526, `write-tree` :507, `commit-tree` :512, `TreeHash` :248, `releaseTree.Snapshot` :345, `rootLicense` const :544. Snapshot still archives only the given module paths plus the root LICENSE.
