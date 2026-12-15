---
about: "why a stage's gate names its own previous stage and each listed requirement's same stage with == 'success' instead of relying on !contains(needs.*.result, 'failure')"
saw:
  - "source/toleo/internal/platform/githubactions/render.go"
  - "source/toleo/internal/platform/githubactions/render_test.go"
---

In `buildData` (`source/toleo/internal/platform/githubactions/render.go`) the `gate` closure renders the `if:` of each stage. GitHub Actions marks a job `skipped` when a job it needs failed, and `!contains(needs.*.result, 'failure')` does not see a skip, so a failure upstream reaches a stage two jobs later as `skipped` and the chain would continue. Each stage after build therefore requires `needs.<prev>-<id>.result == 'success'`. A requirement module that the plan does not list is also `skipped`, which looks identical to a requirement whose stage was skipped by its own gate, so the gate asks the plan: a requirement's same stage must be `success` unless `needs.plan.outputs.modules` does not list its path. The scaffolds (contract 2) must therefore conclude `success` for every listed module, since a called workflow whose jobs all skip reports `skipped`. `TestEveryModuleHasAChainWaitingForItsRequirements` in `render_test.go` holds the exact expected gate per stage.
