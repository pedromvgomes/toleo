---
name: guardrails-go-directive-overlap
kind: gotcha
description: releaseGuardrails drops a language check's go-directive-lower violation only when the built-in check certainly reports it; off the release branch every module is judged as if alone tagged now.
anchors:
  - path: source/toleo/internal/checkcmd/guardrails.go
    blob: 534b92ac1a5a
confidence: verified
---

`releaseGuardrails` (`source/toleo/internal/checkcmd/guardrails.go:33`) runs every language's check stage. It skips a `go-directive-lower` violation only when `builtInReports` (`guardrails.go:93-101`) is true: both go directives valid. A module with no `go` directive is skipped by the built-in but judged as go 1.16 by the guard, so the guard's violation is kept (`guardrails.go:28-32`). `builtInReports` matches the dependency by the `" of <name>"` suffix of the violation's `Detail` (`guardrails.go:95`), so that wording is load-bearing.

Off the release branch each module is judged as if it alone were tagged now, with no planned version (`guardrails.go:58-65`), so any replace directive fails there too (`guardrails_test.go:52-59`).
