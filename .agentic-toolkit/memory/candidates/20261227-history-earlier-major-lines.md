---
about: "a /vN module with only earlier-major tags still has empty Version with StartKind FromTag; plan.Current is empty"
saw:
  - source/toleo/internal/history/history.go
  - source/toleo/internal/plan/plan.go
targets: history-start-after-earlier-major-tag
verdict: still-true
---
Holds: history.go collectModule switch (`case earlierVersion != ""`) sets Start from the earlier tag, Version stays empty.
plan.go copies Current from hm.Version in ComputeForced (now plan.go:111, not :97).
The `earlier` lookup accepts pre-release tags too (latest() with a major-only predicate).
