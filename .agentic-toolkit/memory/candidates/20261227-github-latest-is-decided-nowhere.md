---
about: "GitHub's Latest is decided by publish.Release.marks alone; forge.Marks.IsLatest keeps a pre-release from ever taking it"
saw:
  - source/toleo/internal/publish/publish.go
  - source/toleo/internal/forge/forge.go
  - source/toleo/internal/github/rest.go
  - install.sh
---

`releases()` (publish.go) sets `Channel` and `Latest` from the tags `Determine` lists, so each phase
recomputes them; `marks()` gives `Latest: false` for a module with `latest: false`
(`config.Module.NeverLatest`, read at the release commit) while `Release.Latest` stays as computed, and hands the marks to StageRelease, FinalizeRelease and PublishRelease. rest.go sends
`prerelease` on all three and `make_latest` ("true"/"false") only when the release becomes public, because
GitHub refuses to make a draft the latest. An absent `make_latest` means "true", so it is always sent.
install.sh follows `/releases/latest`; the updater (go.vipengele.org/update v0.2.1 `checkStableTag`)
returns ErrPrerelease on its stable channel when that tag has a suffix. GitHub's defaults are from its
documentation, not verified against a live repository.
