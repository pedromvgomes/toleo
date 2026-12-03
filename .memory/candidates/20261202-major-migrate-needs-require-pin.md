---
about: "why release.Prepare pins dependents' requires after major.Migrate and when a migration triggers"
saw:
  - "source/toleomoja/internal/release/prepare.go"
  - "source/toleomoja/internal/major/modpath.go"
---

`major.Migrate` (`source/toleomoja/internal/major/modpath.go`) rewrites a dependent's require to the new
`/vN` path but keeps the version it required before, a version whose major disagrees with the path, so
the resulting go.mod does not parse. `pinMigrated` in `source/toleomoja/internal/release/prepare.go` sets
that version to the planned one before the workspace is reloaded; any other caller of `Migrate` needs the
same step. `Prepare` migrates when the confirmed version's major is 2 or more and differs from the path's
major, not when `plan.MajorMigration` says so, so a manual `--bump` to v2 migrates and a module whose path
already carries the major does not. Every direct dependent of a migrated module is released with at least
a patch bump, even when it was deselected, because its require has to be pinned in the release.
