---
about: "The cleanup job must need every stage job (build, tag, ship, announce) of every module, because a failed upstream stage leaves announce skipped and a gate over announce results alone reads that as a module the plan did not list"
saw:
  - source/toleo/internal/platform/githubactions/render.go
  - source/toleo/internal/platform/githubactions/render_test.go
---

`cleanupJob` in `source/toleo/internal/platform/githubactions/render.go` lists `plan` plus the build, tag, ship and announce job of every module in `needs`, and gates on `!cancelled() && needs.plan.result == 'success' && !contains(needs.*.result, 'failure') && !contains(needs.*.result, 'cancelled')`. Listing only the announce jobs is wrong: each stage requires the previous stage to be `success`, so a failed ship leaves announce `skipped`, which `contains(..., 'failure')` cannot see, and the cleanup would merge as the bot after a half-finished release. A module the plan does not list has all four jobs skipped, which is why the gate tests for "skipped is fine" and "a failed stage with a skipped announce is not" both live in `TestTheCleanupGateRunsAfterEveryModuleThatDidNotFail` in `render_test.go`.
