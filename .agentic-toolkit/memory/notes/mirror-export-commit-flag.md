---
name: mirror-export-commit-flag
kind: rationale
description: go mirror export takes --commit because the plan file holds only the latest release; a retried ship job would otherwise see a later plan and silently export nothing, so a plan not releasing the module is an error only with --commit.
anchors:
  - path: source/toleo/internal/language/golang/mirror.go
    blob: 9511b800a32b
  - path: source/toleo/internal/language/golang/commands.go
    blob: 9c4a3db74bd5
confidence: verified
---

`.toleo/release.yaml` holds only the latest release, so once another release merges, `releasePlan` finds a plan that no longer lists the module (`source/toleo/internal/language/golang/mirror.go:89-93`, `:188-217`). `--commit` (`CommitFlag`, `source/toleo/internal/language/golang/commands.go:21`) names the release commit, and it must itself be the last commit that touched the plan (`mirror.go:213-215`). Only then is a plan that does not release the module a `CodePlan` error (`mirror.go:136-139`); without it the case is a successful no-op returning `Released=false` (`mirror.go:140`).
