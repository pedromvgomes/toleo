---
about: "why the command reference drift test reads --help output instead of walking the App's command tree"
saw:
  - "source/toleomoja/internal/app/docs_test.go"
  - "docs/commands.md"
---

`cli.App` from `go.vipengele.org/cli/core` keeps its root command private (`App.root` is unexported), so
`source/toleomoja/internal/app/docs_test.go` learns the command tree by executing `--help` and
`<command> --help` through `ExecuteArgs` and parsing the "Available Commands:" and "Flags:" blocks.
It requires each command to have a `## toleomoja <name>` section in `docs/commands.md` and each long
flag to appear in that section as a literal backticked `--flag`; `--help` is exempt. Only top-level
commands are read, so a nested subcommand is not covered.
