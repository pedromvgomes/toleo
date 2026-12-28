---
about: "A release commit can edit files inside a module the plan leaves out, so changed-not-planned ignores commits that touch .toleo/release.yaml"
saw:
  - source/toleo/internal/checkcmd/release.go
  - source/toleo/internal/checkcmd/release_test.go
---

The plan file, the lockfiles and the moved ranges of packages that are no modules can all lie in a module that does not release (a
module at `.` owns everything no nested module claims). Counting the release's own commit would make `toleo check --release` fail
on the pull request toleo opened. `changedNotPlanned` (`checkcmd/release.go`) drops whole commits, not files: a source change to an
unplanned module put in the same commit as an edit of the plan is not reported. `treeDrift` covers released modules only.
