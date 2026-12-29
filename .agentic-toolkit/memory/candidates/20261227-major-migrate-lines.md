---
about: "major.Migrate still needs release.pinMigrated; trigger is the confirmed version's major"
saw:
  - source/toleo/internal/release/prepare.go
targets: major-migrate-needs-require-pin
verdict: still-true
---
Holds, lines moved: `decider.decide` triggers it, and `decider.migrate` calls `major.Migrate`, pins the migrated requires
and fills `d.forced` with the dependents.
