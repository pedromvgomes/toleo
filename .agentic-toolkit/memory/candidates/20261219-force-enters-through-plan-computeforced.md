---
about: "A user-forced module enters the release through plan.ComputeForced, not through decider.forced, because only plan.Compute's cascade fixpoint turns the bump_on dependents of an unchanged module into candidates"
saw:
  - source/toleo/internal/plan/plan.go
  - source/toleo/internal/release/prepare.go
---

`plan.ComputeForced` in `source/toleo/internal/plan/plan.go` sets `Module.Forced`, floors the bump at patch and lets `cascade` treat a forced module like a changed one. `Prepare` in `source/toleo/internal/release/prepare.go` skips a module with `Bump == version.None` before `decide` runs, so a `bump_on` dependent of a forced-but-unchanged module is only reached when the plan already marked it as cascading. `decider.forced` is a different thing: it holds the dependents of a migrated module, is filled mid-loop by `migrate`, and `decide` maps it to `ReasonCascade`. A user force travels in `Options.Force` and maps to `ReasonOverride` only when the module neither changed nor cascades; a module that is both keeps `cascade`, which `TestForcedModuleThatChangedOrCascadesKeepsItsNaturalReason` in `prepare_test.go` pins.
