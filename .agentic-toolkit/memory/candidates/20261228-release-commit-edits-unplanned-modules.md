---
about: "A release commit can edit files inside a module the plan leaves out, so the plan records those files under written and history leaves them out of that commit"
saw:
  - source/toleo/internal/planfile/planfile.go
  - source/toleo/internal/release/write.go
  - source/toleo/internal/history/history.go
  - source/toleo/internal/checkcmd/release.go
---

The plan file, the lockfiles, a tracked `go.work` and the moved ranges of packages that are no TypeScript modules can all lie in a
module that does not release (a module at `.` owns everything no nested module claims). Counting them would make
`toleo check --release` fail on the pull request toleo opened, and the next release propose that module. Neither the commit nor a
file's name tells the release's edits from others, so `Writer.compute` (`release/write.go`) records each such file in the plan's
`written` list with its blob hash, and `history.LeaveOutReleaseWrites` drops from a commit that touches the plan only the plan and
the recorded files whose blob there is the recorded one. A lockfile is recorded without a hash, because yarn berry users run
`yarn install` on the release branch (docs/versioning.md), so a hand edit of a recorded lockfile in that commit is not seen.
`changedNotPlanned` (`checkcmd/release.go`) drops such commits whole only for the modules the plan releases, whose content
`treeDrift` holds: a module that only joined would otherwise count as changed and cascade.
