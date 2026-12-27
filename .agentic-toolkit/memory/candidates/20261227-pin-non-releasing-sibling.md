---
about: "pinning a require to an already-tagged sibling cannot go through the planned map: modrewrite.Rewrite treats every key as releasing, and tidy refuses the added go.sum line when the sibling is nested under a releasing module's path"
saw:
  - source/toleo/internal/modrewrite/rewrite.go
  - source/toleo/internal/language/golang/tidy.go
  - source/toleo/internal/language/golang/prepare.go
---
`modrewrite.Rewrite` (rewrite.go:46) rewrites the go.mod of every module whose name is a key of `planned`, so a
non-releasing sibling added to it gets its own requires rewritten. `Session.Pin` builds `planned` from releasing
units only (prepare.go:59-62), and tidy's proxy and GONOSUMDB list only those, so a tagged sibling comes from the
user's GOPROXY. `checkAddedSums` (tidy.go:356) matches GONOSUMDB by path prefix: a new go.sum line for a
non-releasing module under a releasing module's path (root module B, nested A) is refused with CodeTidy.
Established by reading; not run.
