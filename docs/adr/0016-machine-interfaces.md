# 0016. Machine interfaces

Status: accepted.

Date: 2026-12-01

## Context

toleomoja is driven by people, by CI and by coding agents. Scripts and agents need output they can
parse without scraping text, and a way to see what a command would change before it changes it.

## Decision

- Every read command accepts `--json` and prints a versioned envelope:

  ```json
  {"schema": 1, "command": "<name>", "data": {}}
  ```

- Every command that changes state accepts `--dry-run`, which reports what it would do and changes
  nothing.
- An MCP server is deferred.

## Alternatives considered

- **Unversioned JSON.** Rejected: consumers could not tell a changed shape from a bug, and any
  change to `data` would break them silently.
- **`--json` only on some commands.** Rejected: a script would have to know which commands support
  it; a uniform rule is easier to rely on.
- **An MCP server now.** Deferred: `--json` and `--dry-run` already let agents drive toleomoja
  through the shell, and an MCP server would be a second interface to keep in step.

## Consequences

- Each command's JSON `data` is part of its interface; changing its shape means a new `schema`.
- `--dry-run` is a required part of every state-changing command, not an optional extra.
