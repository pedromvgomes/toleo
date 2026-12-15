---
name: docs-drift-test-reads-help
kind: rationale
description: The command-reference drift test learns the command tree by running --help recursively and parsing its blocks, then requires each command section and flag in docs/commands.md.
anchors:
  - path: source/toleo/internal/app/docs_test.go
    blob: c418125bf66c
  - path: docs/commands.md
    blob: 730075d1eab2
confidence: suspect
---

`commandFlags` in `source/toleo/internal/app/docs_test.go:64-80` walks the tree by executing `<path> --help` and parsing the "Available Commands:" and "Flags:" blocks (`docs_test.go:20-59`), including nested groups such as `repo sync`; `--help` is exempt (`:54`). It checks each command against a `## toleo <name>` section of `docs/commands.md` (`:85`). Suspect: the original reason for using help output (the framework's `App` keeps its root command private) lives in an external module and was not checked.
