---
about: "how history treats a module whose path moved to a new major with no tag in it yet"
saw:
  - "source/modyard/internal/history/history.go"
  - "source/modyard/internal/plan/plan.go"
---

`collectModule` in `source/modyard/internal/history/history.go` takes `Latest` and `Version` only from
tags within the major the module path admits (`workspace.Module.Major`; a path without `/vN` admits v0
and v1). A `/v2` module with only v1 tags therefore has an empty `Version` while its history still
starts after the highest earlier-major tag (`StartKind` is `FromTag`), so `FromTag` does not imply
`Latest` is set. `plan.Compute` in `source/modyard/internal/plan/plan.go` copies `Current` from
`Version`, which is empty in that case.
