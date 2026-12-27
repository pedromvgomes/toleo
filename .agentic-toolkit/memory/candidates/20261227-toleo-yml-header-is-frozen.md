---
about: "any edit to toleo.yml.tmpl, a comment included, makes every adopting repository's pipeline fail as drifted, so its header describes the scaffold contract check loosely on purpose"
saw:
  - source/toleo/internal/platform/githubactions/templates/toleo.yml.tmpl
  - source/toleo/internal/repocmd/diff.go
---

`toleo.yml` is managed, and `Diff` (diff.go) reports any byte that differs from the rendering as drifted.
Every job that installs toleo takes the newest release and runs `toleo repo check` next, so a changed
template stops each repository until it runs `repo sync`. The header says `repo check` fails on a line that
differs from the contract the workflow calls the scaffold by, while `Diff` accepts MinScaffoldContract to
ScaffoldContract. docs/ci.md states the accurate rule.
