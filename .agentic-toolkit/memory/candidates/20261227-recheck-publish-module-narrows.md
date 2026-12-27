---
about: "re-checked: publish --module still narrows releases before Plan"
saw:
  - source/toleo/internal/publish/command.go
targets: publish-module-narrows-releases-first
verdict: still-true
---

`forModule` (publish/module.go:26) is called at command.go:516, before the phase switch in `run`.
