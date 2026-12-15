---
about: "A language whose default distribution depends on its manifest (typescript, from private) is applied by workspace.loadModule, not by config parsing"
saw:
  - "source/toleo/internal/workspace/workspace.go"
  - "source/toleo/internal/language/typescript/load.go"
---
config.Parse sets Module.Distribution to the language row's Default and records `DistributionDeclared` (source/toleo/internal/config/parse.go) only when the entry names one. workspace.loadModule (source/toleo/internal/workspace/workspace.go) replaces the distribution with `Loaded.Distribution` when the entry did not declare it and still holds the row default. The typescript loader (source/toleo/internal/language/typescript/load.go) reports `tag` for a `private: true` package and refuses an explicitly declared `registry` for one.
