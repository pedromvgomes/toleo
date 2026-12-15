---
name: check-release-gating-and-strict
kind: gotcha
description: toleo check runs release-branch checks when --release is passed or HEAD's branch is release.branch; changed-not-planned is an Error with either --release or --strict, Info otherwise.
anchors:
  - path: source/toleo/internal/checkcmd/check.go
    blob: 3de6b6260fb3
  - path: source/toleo/internal/checkcmd/release.go
    blob: c2eb78c2f755
confidence: verified
---

`run` in `source/toleo/internal/checkcmd/check.go:194-213` always asks git for the branch. A branch git cannot report (a detached HEAD in CI) is not an error: it just is not the release branch (`check.go:203-207`). `Release` is `release || onBranch` (`check.go:208`), and checks flagged `Release` are skipped otherwise (`check.go:211`). `changed-not-planned` in `source/toleo/internal/checkcmd/release.go:79-81` is Error when `c.Release || c.Strict`, Info otherwise, so `--strict` on a feature branch also fails for any changed module the plan file neither releases nor skips.
