# 0030. A command only one language has lives under that language

Status: accepted.

Date: 2026-12-06

## Context

The commands that release a repository (`init`, `release`, `publish`, `check`) are the same for every
language: each language adapter does its part through the stages of ADR 0022. A flag that only one
language honours, on one of those commands, makes the neutral surface describe that language to every
repository. `init --release --proxy-dir` is the case: the directory is a Go module proxy, and no other
language reads it.

## Decision

- A command or flag that only one language or toolchain has is a **Language command**, run as
  `toleo <language> …`. The neutral commands carry no flag of that kind.
- The neutral commands stay the one way to run a release. A language contributes to them through its
  stages, and what the stages report (JSON fields, check ids) stays in the neutral commands' output.
- A language's commands are ordinary command specs exported by the language's own package, and
  `internal/app` mounts them under the language's name. `internal/language` is not given the CLI
  framework: it imports only `config`, and the stage packages depend on it.
- A language with no command of its own has no group: `toleo generic` and `toleo typescript` do not
  exist.
- `publish --build` runs the Go toolchain and is honoured only by Go's `Verify` stage. It is the one
  flag of that kind this decision leaves on a neutral command.
- `init --release` loses `--proxy-dir`. The Go `Resolve` stage serves the planned versions from
  `<runner temp>/toleo-proxy`, else from a new temporary directory, and reports the location in the
  `GOPROXY` it emits and as `proxy_dir`.

## Alternatives considered

- **Keep language flags on the neutral commands:** every language's options are documented on every
  repository's commands, and a flag that is a no-op for most languages reads as a promise.
- **Move whole commands under the languages:** a release would have one entry point per language.
- **A `Commands` method on the language interface:** `internal/language` would import the CLI
  framework, and every stage package with it.

## Consequences

- A repository that passes `--proxy-dir` drops it. A location that is not the default has no option
  until a Go command asks for one.
- Outside CI, with no runner temporary directory, each run serves from a new temporary directory, and
  a dry run reports the directory as a pattern and emits no `GOPROXY`.
