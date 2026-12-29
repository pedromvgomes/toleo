---
about: "a major migration releases every direct dependent even when --skip or deselection left it out, silently and without a skipped entry"
saw:
  - source/toleo/internal/release/prepare.go
---
In `Prepare`, the forced case precedes the selection test, and `d.forced` is filled by `decider.migrate`. The dependent is still asked for a version and notes, so a scripted run needs --bump or --yes for it.
command.go rejects --force with --skip, but nothing comparable exists for migration.
