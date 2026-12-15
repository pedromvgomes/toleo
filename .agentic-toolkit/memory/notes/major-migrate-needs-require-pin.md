---
name: major-migrate-needs-require-pin
kind: gotcha
description: major.Migrate leaves dependents requiring the old version under the new /vN path, so release.pinMigrated must set the planned version; migration is triggered by the confirmed version's major, not the plan.
anchors:
  - path: source/toleo/internal/release/prepare.go
    blob: e765f915fbff
  - path: source/toleo/internal/major/modpath.go
    blob: dde2539cbc6f
confidence: verified
---

`major.Migrate` (called at `source/toleo/internal/release/prepare.go:432`) rewrites a dependent's require to the new `/vN` path but keeps the version it had, whose major disagrees with the path, so the go.mod does not parse. `pinMigrated` (`prepare.go:458-474`) sets that version to the release version before `workspace.Load` runs again (`prepare.go:435-439`); any other caller of `Migrate` needs the same step.

The trigger is the confirmed version, not the plan: migrate when the module's path pins a major (`m.Major() != 0`), the new major is at least 2, and it differs from the pinned one (`prepare.go:390`). Every direct dependent of a migrated module is forced into the release (`prepare.go:446-448`).
