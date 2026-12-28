---
about: "a commit range starting at an older tag than the latest includes later release commits, which count as changes and appear in notes"
saw:
  - source/toleo/internal/history/history.go
  - source/toleo/internal/plan/plan.go
  - source/toleo/internal/release/prepare.go
---
Nothing in `history`, `plan` or `release` filters `chore(release):` commits: `history.LeaveOutReleaseWrites` removes only the plan
file and the files the plan records as written outside the modules it releases from a commit that touches the plan file, and the `changed-not-planned` check drops such commits for the
modules the plan releases. They are excluded only because history starts after the tagged commit,
which is the release commit (history.go collectModule, `git.Log(Start, head)`). A range from the last stable tag
across a beta (ADR 0034) contains the beta's release commit: it touches the module's changelog, so
plan.touches marks the module Changed, version.Suggest gives at least Patch and notes.Generate lists it under Other.
Established by reading those functions; not run.
