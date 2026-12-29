---
about: "history leaves only a beta's own release commit out of Commits and SinceStable, recognised by a pre-release tag of the module on a commit that touches the plan file; an untagged release commit still counts as a change"
saw:
  - source/toleo/internal/history/history.go
  - source/toleo/internal/plan/plan.go
  - source/toleo/internal/release/prepare.go
---

A range from the last stable tag across a beta (ADR 0034) contains the beta's release commit, which touches the module's
changelog. Counted, it would call for a patch and appear in the notes under Other. `collectModule` (`history.go`) drops from
`Commits` and `SinceStable` a commit that both touches the plan file and carries one of the module's pre-release tags. Neither test alone is
enough: a hand-made beta tag can sit on an ordinary commit, and another module's release commit can hold real changes of this one.

`Commits` needs the filter too: a stable tag counts wherever its commit is, so when the latest release is a stable tag
outside the head's history, the range from it still holds the beta's release commit. Nothing filters by the `chore(release):` subject:
`LeaveOutReleaseWrites` removes files, not commits.
