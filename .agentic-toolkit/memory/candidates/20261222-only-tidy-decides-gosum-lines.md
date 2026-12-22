---
about: "Only go mod tidy decides which go.sum lines exist: Seal rewrites the hashes of the lines that are there, using every sealed entry, and inserts or prunes none"
saw:
  - source/toleo/internal/language/golang/seal.go
  - source/toleo/internal/gosum/sums.go
  - source/toleo/internal/language/golang/tidy.go
  - source/toleo/internal/language/languagetest/stages.go
---

`session.Seal` (`seal.go`) calls `gosum.RewriteSums` (`sums.go`) and neither inserts nor removes a line. A line for every reachable sibling fails `go mod tidy -diff`, since module graph pruning leaves some versions out (go 1.17 or later: both lines; below: the zip line). The hashes `Pin` leaves come from provisional zips, so every sealed entry is applied, not only direct requires.

`tidy` (`tidy.go`) therefore runs over every releasing Go unit, `assets` ones included. Assets units stay out of the file proxy, `GONOSUMDB` and the `GOPRIVATE`/`GONOPROXY` refusal; adding their paths there would refuse releases, the repository root path being a prefix of every sibling.

A test that needs go.sum lines from a fake `go` uses `languagetest.SumTidyRunner` (`stages.go`), which models direct requires only; `TestWriteLeavesGoSumsThatGoModTidyAccepts` covers the transitive case with the real toolchain.
