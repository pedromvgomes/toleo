---
about: "why every generated module job is gated on needs.plan.result == 'success' before fromJSON(needs.plan.outputs.modules)"
saw:
  - "source/toleo/internal/platform/githubactions/render.go"
  - "source/toleo/internal/platform/githubactions/templates/toleo.yml.tmpl"
---

`buildData` in `source/toleo/internal/platform/githubactions/render.go` builds the `if:` of every build, tag, ship and announce job. `plan` is skipped on `pull_request`, and `!cancelled()` overrides the implicit `success()`, so without the `needs.plan.result == 'success'` term the gate reaches `fromJSON('')`, which is an evaluation error and fails the release pull request run. `&&` short-circuits, so the term must come before `contains(fromJSON(...))`. The workflow template `source/toleo/internal/platform/githubactions/templates/toleo.yml.tmpl` uses `<%` and `%>` as template delimiters because its scripts hold bash `[[` and GitHub `${{`.
