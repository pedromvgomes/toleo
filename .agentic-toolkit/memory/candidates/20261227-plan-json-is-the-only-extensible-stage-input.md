---
about: "new per-release data reaches old stage scaffolds only inside the pending/unfinished JSON, since an undeclared workflow_call input fails the workflow"
saw:
  - source/toleo/internal/platform/githubactions/templates/toleo.yml.tmpl
  - source/toleo/internal/publish/command.go
---

build and ship get `module`, `pending`, `unfinished` (build also `artifact`) at toleo.yml.tmpl:152-156
and 232-235. `pending`/`unfinished` are PlanEntry objects (command.go:135) passed through whole by the
plan job's jq split, so an added field needs no template change and breaks no scaffold.
