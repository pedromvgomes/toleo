---
name: history-start-after-earlier-major-tag
kind: gotcha
description: A /v2 module with only v1 tags has an empty Version yet StartKind FromTag, so FromTag does not imply Latest is set and plan Current is empty.
anchors:
  - path: source/toleo/internal/history/history.go
    blob: d06dfaae1e1a
  - path: source/toleo/internal/plan/plan.go
    blob: 968e1165d260
confidence: verified
---

The per-module collection in `source/toleo/internal/history/history.go:108-121` takes `Latest` and `Version` only from tags within the major the module path admits (`withinMajor`, `history.go:184`). When none exists but an earlier-major tag does, history starts after that tag with `StartKind = FromTag` (`history.go:120-121`) while `Version` stays empty. `plan.Compute` copies `Current` from `hm.Version` (`source/toleo/internal/plan/plan.go:97`), so `Current` is empty there.
