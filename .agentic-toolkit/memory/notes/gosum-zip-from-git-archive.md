---
name: gosum-zip-from-git-archive
kind: rationale
description: Module zips for go.sum hashes are built from a git archive in a throwaway bare repo, never zip.CreateFromDir or CreateFromVCS.
anchors:
  - path: source/toleo/internal/gosum/zip.go
    blob: 35ac13af6b9a
  - path: docs/adr/0019-go-sum-before-tag.md
    blob: 25a55a86600d
confidence: verified
---

`ArchiveWithRunner` in `source/toleo/internal/gosum/zip.go` archives a commit in a throwaway bare repository that borrows objects through `objects/info/alternates` (`zip.go:73`), with `info/attributes` set to `* -export-subst -export-ignore` (`zip.go:33`). `ModuleZip` then feeds that tree to `zip.Create` (`zip.go:120`). `zip.go:9` and ADR 0019 (`docs/adr/0019-go-sum-before-tag.md:47-51`) reject `CreateFromDir`, which never adds the root `LICENSE` fallback and reads files git does not hold, and `CreateFromVCS`, which applies `export-ignore` and `export-subst` in the source repository. See also [[go-license-fallback-raw-blob]].
