---
about: "A release commit can edit files inside a module the plan leaves out, so in a commit that touches .toleo/release.yaml the files a release writes count for no module"
saw:
  - source/toleo/internal/plan/plan.go
  - source/toleo/internal/checkcmd/release.go
  - source/toleo/internal/checkcmd/release_test.go
---

The plan file, the lockfiles and the moved ranges of packages that are no TypeScript modules can all lie in a module that does not
release (a module at `.` owns everything no nested module claims). Counting them would make `toleo check --release` fail on the
pull request toleo opened, and the next release propose that module. `releaseWrites` (`plan/plan.go`) therefore ignores by name, in
a commit that touches the plan file, the plan, the root `go.work`, `package-lock.json`, `pnpm-lock.yaml`, `yarn.lock` and the
`package.json` of a directory that is no TypeScript module. Every other file counts, so a source change amended into that commit is
reported; a hand edit of an ignored file there is not. `changedNotPlanned` (`checkcmd/release.go`) drops such commits whole only for
the modules the plan releases, whose content `treeDrift` holds.
