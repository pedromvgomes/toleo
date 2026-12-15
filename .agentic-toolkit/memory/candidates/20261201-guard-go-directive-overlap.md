---
about: "why the registered release guardrail check skips some go-directive-lower violations"
saw:
  - "source/toleomoja/internal/guard/register.go"
  - "source/toleomoja/internal/guard/guard.go"
  - "source/toleomoja/internal/checkcmd/check.go"
---

`guard.Check` reports `go-directive-lower` itself (`source/toleomoja/internal/guard/guard.go`), and
`checkcmd` has a built-in check with the same id (`source/toleomoja/internal/checkcmd/check.go`). The
registered check in `source/toleomoja/internal/guard/register.go` drops guard's violation only when the
built-in is sure to report it: both go directives valid. A go.mod with no `go` directive is skipped by
the built-in but judged as go 1.16 by guard, so guard's violation is kept there. `builtInReports`
matches the dependency by the `" of <path>"` suffix of the violation's Detail, so that wording is
load-bearing.

Off the release branch the registered check judges each module as if it alone were tagged now, with an
empty planned version, so any replace directive fails `toleomoja check` there too
(`source/toleomoja/internal/guard/register.go`).
