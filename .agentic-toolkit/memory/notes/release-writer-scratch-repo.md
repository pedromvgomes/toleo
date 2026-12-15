---
name: release-writer-scratch-repo
kind: rationale
description: The release writer computes go.sum and tree hashes in a throwaway bare repo seeded with read-tree, never touching the real index; the archive is limited to module dirs plus the root LICENSE.
anchors:
  - path: source/toleo/internal/release/write.go
    blob: 3fd55d733a9d
confidence: verified
---

The writer builds a scratch bare repository that borrows objects through `objects/info/alternates` (`source/toleo/internal/release/write.go:439`), seeds its index with `read-tree` (`write.go:443`), stages changed files with `hash-object -w --path=` (`write.go:474`), then `write-tree` and `commit-tree` (`write.go:455-460`). The real repository's index is never touched. Plan-file tree hashes are `TreeHash(commit, path)` (`write.go:232`).

`Snapshot` (`write.go:296-313`) archives only the releasing module paths plus the root `LICENSE` (`rootLicense`, `write.go:492`), because a module zip reads only its own directory and that file; a zip that read another root file would need the path list to grow. See [[gosum-zip-from-git-archive]].
