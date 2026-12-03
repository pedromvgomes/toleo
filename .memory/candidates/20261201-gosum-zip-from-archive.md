---
about: "why internal/gosum builds module zips from a git archive and not zip.CreateFromDir"
saw:
  - "source/toleomoja/internal/gosum/zip.go"
  - "docs/adr/0019-go-sum-before-tag.md"
---

`ArchiveWithRunner` in `source/toleomoja/internal/gosum/zip.go` archives a commit in a throwaway bare
repository (objects borrowed through `objects/info/alternates`, `info/attributes` set to
`* -export-subst -export-ignore`), and `ModuleZip` feeds that tree to `zip.Create`. ADR 0019
(`docs/adr/0019-go-sum-before-tag.md`) rejects `zip.CreateFromDir` and `zip.CreateFromVCS`: the first
omits the root `LICENSE` fallback and reads untracked files, the second applies `export-ignore`. The
`Hashes` function wants go.mod as git stores it (`git.ShowFile`), not the archive's eol-converted copy.
