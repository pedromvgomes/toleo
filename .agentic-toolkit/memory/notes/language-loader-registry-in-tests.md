---
name: language-loader-registry-in-tests
kind: gotcha
description: workspace.Load needs a language loader in the process-wide registry; only internal/app registers them in production, so packages whose tests load a workspace register gomod in a language_test.go init.
anchors:
  - path: source/toleo/internal/language/registry.go
    blob: e441cc63a94c
  - path: source/toleo/internal/workspace/workspace.go
    blob: fe934643dfa2
  - path: source/toleo/internal/app/app.go
    blob: e10a9bccd65f
confidence: verified
---

Production registration happens only in `source/toleo/internal/app/app.go:125-132` (`language.RegisterLoader`). A package whose tests reach `workspace.Load` therefore has a `language_test.go` whose `init` registers the loaders (for example `source/toleo/internal/workspace/language_test.go:9`). `languageOf` treats a `config.Module` with no `Language` as Go (`source/toleo/internal/workspace/workspace.go:185-189`), so tests can build configurations by literal. `languagetest.Use` registers stub loaders and restores the previous one (`source/toleo/internal/language/languagetest/languagetest.go:78`, `:96`).
