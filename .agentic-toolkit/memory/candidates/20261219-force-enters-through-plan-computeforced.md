---
about: "A user-forced module enters the release through plan.ComputeForced, not through decider.forced, because plan.Compute's cascade fixpoint turns the bump_on dependents of an unchanged module into candidates before anything is asked"
saw:
  - source/toleo/internal/plan/plan.go
  - source/toleo/internal/release/prepare.go
---

`plan.ComputeForced` in `source/toleo/internal/plan/plan.go` sets `Module.Forced`, floors the bump at patch and lets `cascade` treat a forced module like a changed one. `Prepare` in `source/toleo/internal/release/prepare.go` skips a module with `Bump == version.None` before `decide` runs, unless it joins, is forced by a migration, or `decider.cascadeFrom` finds a `bump_on` module already decided to release, which then costs a selection question of its own. The plan's cascade puts the dependent in the one selection instead. `decider.forced` is a different thing: it holds the dependents of a migrated module, is filled mid-loop by `migrate`, and `decide` maps it to `ReasonCascade`. A user force travels in `Options.Force` and maps to `ReasonOverride` only when the module neither changed nor cascades; a module that is both keeps `cascade`, which `TestForcedModuleThatChangedOrCascadesKeepsItsNaturalReason` in `prepare_test.go` pins.
