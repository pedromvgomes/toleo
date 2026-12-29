---
about: "history leaves only a beta's own release commit out of SinceStable, recognised by a pre-release tag of the module on a commit that touches the plan file; an untagged release commit still counts as a change"
saw:
  - source/toleo/internal/history/history.go
  - source/toleo/internal/plan/plan.go
  - source/toleo/internal/release/prepare.go
---

A range from the last stable tag across a beta (ADR 0034) contains the beta's release commit, which touches the module's
changelog. Counted, it would call for a patch and appear in the notes under Other. `collectModule` (`history.go`) drops from
`SinceStable` a commit that both touches the plan file and carries one of the module's pre-release tags. Neither test alone is
enough: a hand-made beta tag can sit on an ordinary commit, and another module's release commit can hold real changes of this one.

`Commits` needs no such filter, since it starts after the tagged release commit. Nothing filters by the `chore(release):` subject:
`LeaveOutReleaseWrites` removes files, not commits.
