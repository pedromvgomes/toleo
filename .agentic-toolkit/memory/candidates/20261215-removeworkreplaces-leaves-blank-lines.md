---
about: "RemoveWorkReplaces reformats go.work and leaves a blank line (or an empty replace block) where a dropped replace was, so the cleanup guard compares non-blank, whitespace-normalised lines"
saw:
  - source/toleo/internal/modrewrite/gowork.go
  - source/toleo/internal/publish/cleanup.go
---

`RemoveWorkReplaces` in `source/toleo/internal/modrewrite/gowork.go` drops replaces with `DropReplace` and serialises with `modfile.Format` only when a replace was actually removed. Format collapses the internal spacing of every kept line, and dropping a line inside a `replace ( ... )` block leaves a blank line in its place (an emptied block stays as `replace (` and `)`).

`checkCleanup` in `source/toleo/internal/publish/cleanup.go` therefore compares non-blank lines with whitespace collapsed (`nonBlank`), then pins the exact bytes against `RemoveWorkReplaces(before, drop)`. A byte-for-byte or trim-only line comparison refuses toleo's own output on a hand-aligned go.work, which leaves the cleanup PR open on every rerun.
