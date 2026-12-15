---
about: "Whether go.work is tracked comes from git.ListTree at the release base, never from the staged FS, because toleo init writes an untracked go.work that the staged FS shows"
saw:
  - source/toleo/internal/release/write.go
  - source/toleo/internal/language/golang/prepare.go
  - source/toleo/internal/initcmd/init.go
---

`Writer.tracked` in `source/toleo/internal/release/write.go` lists the tree at the release head and answers `PrepareRequest.Tracked`; the Go `Pin` (`source/toleo/internal/language/golang/prepare.go`, `workReplaces`) edits `go.work` only when it says tracked. The staged FS cannot answer: `os.DirFS` shows the untracked `go.work` that `toleo init` generated, and editing it would write replaces into a file the base branch never holds.

`goWorkTracked` in `source/toleo/internal/initcmd/init.go` is the init-side twin. It treats "not a repository", an unborn HEAD, and (outside any `.git`) a missing git binary as untracked, and returns every other git failure instead: guessing untracked overwrites a tracked go.work. The matching on git's stderr relies on `git.RunGit` setting `LC_ALL=C`.
