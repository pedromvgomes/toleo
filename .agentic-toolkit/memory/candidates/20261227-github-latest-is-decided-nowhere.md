---
about: "toleo never sends prerelease or make_latest, so a pre-release Release can become GitHub Latest, which install.sh and the install action follow"
saw:
  - source/toleo/internal/github/rest.go
  - source/toleo/internal/platform/githubactions/templates/action.yml.tmpl
  - install.sh
---

`createRelease` (rest.go:201-203) posts only tag_name, target_commitish, name, body, draft;
`FinalizeRelease` (rest.go:283-285) patches only `{"draft": false}`. No other code decides Latest.
install.sh:173 follows `/releases/latest`; action.yml.tmpl:105 runs `gh release download` with no tag.
The updater (go.vipengele.org/update v0.2.1 github.go `checkStableTag`) returns ErrPrerelease on its
stable channel when the latest tag has a suffix. GitHub's make_latest default of true is from GitHub's
documentation, not verified against a live repository.
