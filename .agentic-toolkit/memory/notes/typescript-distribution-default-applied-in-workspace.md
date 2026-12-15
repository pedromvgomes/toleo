---
name: typescript-distribution-default-applied-in-workspace
kind: invariant
description: A distribution that depends on the manifest (typescript private -> tag) is applied by workspace.loadModule, not config parsing, only when the entry did not declare one.
anchors:
  - path: source/toleo/internal/workspace/workspace.go
    blob: fe934643dfa2
  - path: source/toleo/internal/language/typescript/load.go
    blob: 83352d0fb06d
  - path: source/toleo/internal/config/parse.go
    blob: 9c9d99a15e77
confidence: verified
---

`config.Parse` sets `DistributionDeclared` only when the entry names a distribution (`source/toleo/internal/config/parse.go:473`). `workspace.loadModule` replaces the distribution with `Loaded.Distribution` when it was not declared and still holds the language's default (`source/toleo/internal/workspace/workspace.go:166-167`). The typescript loader reports `tag` for a `private: true` package and errors on an explicitly declared `registry` for one (`source/toleo/internal/language/typescript/load.go:165-170`).
