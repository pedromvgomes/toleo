---
name: module-job-gate-chain
kind: gotcha
description: Generated module job gates need needs.plan.result == 'success' before fromJSON, and require each stage's own previous stage and listed requirements' same stage to be 'success', because skipped jobs are invisible to !contains(needs.*.result,'failure').
anchors:
  - path: source/toleo/internal/platform/githubactions/render.go
    blob: d2d85a76e9dd
  - path: source/toleo/internal/platform/githubactions/render_test.go
    blob: 31d83e10cf61
confidence: verified
---

The `gate` closure in `source/toleo/internal/platform/githubactions/render.go:182-190` renders each stage's `if:`. Three reasons its shape is fixed:

- `plan` is skipped on `pull_request` and `!cancelled()` overrides the implicit `success()`, so `needs.plan.result == 'success'` must come first: `&&` short-circuits and `fromJSON('')` is an evaluation error.
- A job whose needed job failed is `skipped`, which `!contains(needs.*.result, 'failure')` does not see, so each later stage requires `needs.<prev>-<id>.result == 'success'` (`render.go:185`).
- A requirement the plan does not list is also `skipped`, identical to one skipped by its own gate, so a requirement's same stage must be `success` unless `needs.plan.outputs.modules` does not list its path (`render.go:188`). Scaffolds must therefore conclude `success` for every listed module.

`render_test.go` holds the expected gate per stage (`TestEveryModuleHasAChainWaitingForItsRequirements`).
