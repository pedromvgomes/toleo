---
about: "a major migration releases every direct dependent even when --skip or deselection left it out, silently and without a skipped entry"
saw:
  - source/toleo/internal/release/prepare.go
---
prepare.go:299 `case forced, c.Forced:` precedes the selection test (:302), and `d.forced` is filled by `migrate`
(:553-555). The dependent is still asked for a version and notes, so a scripted run needs --bump or --yes for it.
command.go rejects --force with --skip, but nothing comparable exists for migration.
