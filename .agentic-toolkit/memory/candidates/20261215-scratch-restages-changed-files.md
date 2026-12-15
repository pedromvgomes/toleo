---
about: "The release scratch repository restages a file whose staged content changes after a commit; tidy's go.sum is replaced by Seal"
saw:
  - source/toleo/internal/release/write.go
  - source/toleo/internal/language/golang/tidy.go
---

`scratch.commit` in `source/toleo/internal/release/write.go` keeps the content it holds in the index per file and stages every change whose `After` differs. A count of staged changes is not enough: a file staged once by tidy's `Pin` (go.mod/go.sum) and replaced in place by a later `Seal` would keep the tidy blob in the scratch tree, so the plan's tree hashes would disagree with the committed tree. `TestWriteLeavesGoModsThatGoModTidyAccepts` in `write_test.go` holds the scratch tree to the committed one.

Tidy runs at the end of the Go `Pin` (`source/toleo/internal/language/golang/tidy.go`), not in `Seal`, because dependents' go.sum lines and the tree hashes are computed from files staged before the first scratch commit.
