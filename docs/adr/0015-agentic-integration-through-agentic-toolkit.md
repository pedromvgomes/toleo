# 0015. Agentic integration through agentic-toolkit

Status: accepted.

Date: 2026-12-01

## Context

Repositories that use toleomoja also use coding agents, which need instructions for running
releases with it. agentic-toolkit distributes such instructions as stacks that a repository lists
in its `.agentic-toolkit.yaml`.

## Decision

- This repository publishes `agentic/stacks/toleomoja.yaml`, with its definitions under `agentic/` (the stack sets `root: agentic`).
- A consumer adds `github.com/toleomoja/toleomoja.git/agentic/stacks/toleomoja.yaml@v1` to the `stacks` of its
  `.agentic-toolkit.yaml`.
- toleomoja never edits `.agentic-toolkit.yaml`. `toleomoja init` reports when the stack is missing.

## Alternatives considered

- **`init` adds the stack itself.** Rejected: `.agentic-toolkit.yaml` belongs to the repository's
  owner, and a tool that rewrites another tool's configuration surprises both.
- **Ship agent instructions inside the toleomoja binary.** Rejected: they would bypass agentic-toolkit's
  rendering and locking, and could not be updated without a toleomoja release.

## Consequences

- Agent instructions for toleomoja are versioned alongside toleomoja and follow the floating `v1` tag
  ([ADR 0017](0017-self-release-by-dogfooding.md)).
- Adopting them is one line in the consumer's configuration, which `init` points out.
