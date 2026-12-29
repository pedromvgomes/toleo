---
about: "plan.Compute is the stable channel, where an unchanged module on a beta releases and cascades to its bump_on dependents, so a caller that wants only what changed must use ComputeForced with version.Beta"
saw:
  - source/toleo/internal/plan/plan.go
  - source/toleo/internal/execcmd/exec.go
  - source/toleo/internal/verifycmd/verify.go
---

`Module.releases` (`plan.go`) is true for `Promotes`, which is set only under `version.Stable`, and `cascade` follows `releases`.
`Changed || Cascade` on a `Compute` plan therefore selects the dependents of a promoted module and not the module itself.
`exec --changed` (`exec.go`) uses the beta channel, where nothing promotes. A caller that wants what a plain release would tag
tests `Bump != version.None` on `Compute`, as `verify` does for its order.
