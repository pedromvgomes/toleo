---
about: "output.Printer.PrintError and the framework's error printing"
saw:
  - "source/toleomoja/internal/output/output.go"
  - "source/toleomoja/internal/output/flags.go"
---

`Printer.PrintError` writes the JSON error envelope to stdout and returns the original error
(`source/toleomoja/internal/output/output.go`). The go.vipengele.org/cli/core `execute.go` exits 1 for
any returned error and also prints it to stderr, so in JSON mode a failed command shows the
envelope on stdout and the plain error on stderr. Whoever wires the first command through the
printer decides whether to suppress that second print.

With `--json --dry-run`, `EffectsFor` sends the "would ..." lines to stderr so stdout holds only
the envelope (`source/toleomoja/internal/output/flags.go`).
