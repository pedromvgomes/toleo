---
about: "the root LICENSE fallback of a Go module zip is hashed from the raw blob, not the git archive"
saw:
  - "source/toleo/internal/language/golang/seal.go"
  - "source/toleo/internal/language/golang/verify.go"
---

The go command reads the root LICENSE it adds to a subdirectory module as the raw blob
(`git cat-file`), while `git archive` applies `.gitattributes` eol and ident conversion. `moduleHashes`
in `source/toleo/internal/language/golang/seal.go` therefore takes the LICENSE as the commit stores it
and overlays it on the archived tree (`rootLicense`); `computed` in
`source/toleo/internal/language/golang/verify.go` and `entry` in `seal.go` both pass it, and only when
the module directory has no LICENSE of its own. Reading it from the archive makes a correct release
fail `publish --verify` in a repository whose attributes convert LICENSE.
