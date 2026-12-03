---
about: "modrewrite edits the version token of each require line instead of calling modfile SetRequire or AddRequire"
saw:
  - "source/toleomoja/internal/modrewrite/rewrite.go"
---
Rewrite sets the last token of each require's Syntax line to the planned version
(`source/toleomoja/internal/modrewrite/rewrite.go`). `modfile.SetRequire` re-sorts the require
block, which would break the byte-identical guarantee for everything but the version, and
`AddRequire` and `Format` return errors that are always nil, so handling them leaves branches
coverage cannot reach under the 100% floor.
