---
about: "when toleomoja check runs the release-branch checks and how --strict affects changed-not-planned"
saw:
  - "source/toleomoja/internal/checkcmd/check.go"
  - "source/toleomoja/internal/checkcmd/release.go"
---

`run` in `source/toleomoja/internal/checkcmd/check.go` always asks git for the current branch; the
release-branch checks run when `--release` is passed or the branch equals `release.branch`. A branch
git cannot report is an error only with `--release`, so a detached HEAD in CI still runs the workspace
checks. `changed-not-planned` in `source/toleomoja/internal/checkcmd/release.go` runs on every branch but
only compares against a plan file that exists; it is an Error on the release branch or with `--strict`
and Info otherwise. The plan file stays on main after a release, so `--strict` on a feature branch fails
for any unreleased module change the plan does not cover.
