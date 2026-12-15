---
about: "why go mirror export takes --commit and errors on an unreleased module only when it is given"
saw:
  - "source/toleo/internal/language/golang/mirror.go"
  - "source/toleo/internal/language/golang/commands.go"
---

`.toleo/release.yaml` holds only the latest release's entries, so `releasePlan` in
`source/toleo/internal/language/golang/mirror.go` finds a different plan once a later release has
merged. A ship job retried after that, with the release commit found from HEAD, would see a plan that
does not list the module and succeed with nothing exported. `--commit` (`CommitFlag` in
`source/toleo/internal/language/golang/commands.go`) names the release commit explicitly, and only
then is a plan that does not release the module a `plan` error: without it that case stays a
successful no-op, which the Feature's acceptance criteria require.
