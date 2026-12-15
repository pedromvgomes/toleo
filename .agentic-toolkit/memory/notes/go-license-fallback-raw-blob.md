---
name: go-license-fallback-raw-blob
kind: gotcha
description: The root LICENSE fallback of a Go module zip is hashed from the raw git blob, not the git archive, which applies eol/ident conversion.
anchors:
  - path: source/toleo/internal/language/golang/seal.go
    blob: de171554cad7
  - path: source/toleo/internal/language/golang/verify.go
    blob: e76eb302b5db
confidence: verified
---

The go command reads the fallback LICENSE as the raw blob while `git archive` applies `.gitattributes` conversions. `moduleHashes` (`source/toleo/internal/language/golang/seal.go:141-145`) overlays the LICENSE as the commit stores it onto the archived tree. `entry` (`seal.go:130`) reads it from the snapshot; `computed` (`source/toleo/internal/language/golang/verify.go:211-217`) reads it with `rootLicenseAt` (`verify.go:231`), and only when the module directory has no LICENSE of its own. Taking it from the archive makes a correct release fail `publish --verify` in a repository whose attributes convert LICENSE. See [[gosum-zip-from-git-archive]].
