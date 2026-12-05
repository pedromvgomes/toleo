---
about: "first self-release of source/toleo: how the build gets a version, what is unverified on a real runner, and that the first version is a fixed v0.1.0"
saw:
  - .github/workflows/toleo-build.yml
  - .github/workflows/toleo-ship.yml
  - .github/workflows/toleo.yml
  - .toleo.yaml
  - source/toleo/.goreleaser.yaml
  - source/toleo/internal/plan/plan.go
  - source/toleo/internal/version/version.go
  - source/toleo/internal/language/golang/verify.go
  - source/toleo/internal/publish/stage.go
  - docs/adr/0029-the-forge-follows-the-release-flow-and-toleo-builds-itself-from-source.md
---

Read-through of the self-release path (no real runner run; no tag or Release exists).

- goreleaser version: toleo-build.yml checks out the plan's release `commit` (fetch-depth 0), creates a
  local lightweight tag `git tag $TAG` (never pushed; an existing tag must be on HEAD), and runs
  `release --clean --skip=publish` with `GORELEASER_CURRENT_TAG=$tag`. ldflags use `{{ .Tag }}`.
- Handoff: build stages `${RUNNER_TEMP}/toleo-assets/<tag>/{toleo_*.tar.gz,checksums.txt}` and uploads
  that dir as artifact `toleo-assets-source-toleo`; tag job downloads it into a dir and runs
  `publish --assets <dir> --module source/toleo`; stage.go scanAssets requires `<dir>/<tag>/` regular files.
  The tag job's download-artifact step keeps `continue-on-error: true`, since a module whose build uploads
  nothing has no artifact; the step "Check the built files arrived" (toleo.yml.tmpl, tag job) then refuses to
  tag unless the build result is `success` and the files under the download dir equal the build's `assets`
  output (a JSON array of `<tag>/<file>`; toleo-build.yml's stage step writes it).
- Verify: `golang.Stages.Verify` drops every target whose distribution != registry
  (verify.go:70-72), so `(go, assets)` verifies nothing and returns nil, nil: `--verify` passes vacuously.
- First version: plan.go:174-178 gives `version.Initial` = DefaultInitial `v0.1.0` (version.go:17) whenever
  the module has no tag and Bump != none, whatever the commit types (a `feat!` does not make it 1.0.0).
  History starts at the commit that added source/toleo/go.mod (309d5ab, "rename toleomoja to toleo")
  unless `bootstrap_sha` is set; .toleo.yaml sets none. v0.1.0 never floats (float_major only from 1.0.0).
- Secrets: ship needs `MINISIGN_KEY` in the `release` environment (toleo-ship.yml `environment: release`),
  reached via `secrets: inherit`; TOLEO_TOKEN optional. UNVERIFIED on a runner: `gh release download TAG`
  finding a draft by tag (comment at toleo-ship.yml "gh finds a draft Release by its tag"), and the
  minisign archive member path `minisign-linux/x86_64/minisign`.
- Stale prose: ADR 0023 (hand-release workflow, "tool's 0.1.0 is made by hand") and ADR 0017 are not
  marked as touched by 0029 in docs/adr/README.md; no hand-release workflow exists in .github/workflows.
