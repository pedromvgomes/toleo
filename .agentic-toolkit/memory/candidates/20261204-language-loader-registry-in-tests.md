---
about: "why every package whose tests call workspace.Load registers the Go loader in a language_test.go init"
saw:
  - "source/toleo/internal/workspace/workspace.go"
  - "source/toleo/internal/language/registry.go"
  - "source/toleo/internal/language/languagetest/languagetest.go"
---

`workspace.Load` finds a module's loader in the process-wide registry of `source/toleo/internal/language/registry.go`;
only `internal/app` registers the Go loader in production, so a package whose tests reach `workspace.Load` has a
`language_test.go` whose `init` registers `gomod.Loader{}`. `gomod` imports `language` and no stage package, which is
what lets an in-package `workspace` test do this without an import cycle.

`workspace.Load` treats a `config.Module` with no `Language` as Go (`languageOf` in
`source/toleo/internal/workspace/workspace.go`): tests build configurations by literal, without `config.Parse`.
`languagetest.Use` (`source/toleo/internal/language/languagetest/languagetest.go`) also lists an unlisted language in
`config.Distributions` for the test, so a `.toleo.yaml` can name the stub language.
