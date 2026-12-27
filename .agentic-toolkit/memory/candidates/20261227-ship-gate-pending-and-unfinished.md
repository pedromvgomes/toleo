---
about: "the publish ship-contract gate checks pending versions in --plan, --assets and a bare run, and unfinished ones only in --plan and --assets; nothing checks before a re-run ship job"
saw:
  - source/toleo/internal/publish/command.go
  - source/toleo/internal/publish/publish.go
  - source/toleo/internal/publish/stage.go
  - source/toleo/internal/publish/ship_test.go
  - source/toleo/internal/platform/githubactions/ship.go
  - source/toleo/internal/platform/githubactions/templates/toleo.yml.tmpl
  - source/toleo/internal/repocmd/diff.go
  - docs/ci.md
---

`checkShip` (publish.go:208) refuses only releases with `Latest` false (a pre-release, or a stable version of
an older line). Which releases `command.go` hands it depends on the phase:

| Phase | Pending (no tag) | Unfinished (tagged, Release a draft or missing) |
|---|---|---|
| `--plan` (`planOf`) | checked | checked |
| `--assets` (`run`) | checked | checked, before the assets directory is read |
| bare run (`run`) | checked | not checked: it publishes them |
| `--finalize` (`run`) | not checked | not checked |

The pending check runs before `Plan` (stage.go) because `Plan` looks up a Release on GitHub for each tagged
version of the plan, and a failed client or lookup would hide the refusal behind a `github` error
(`TestPublishRefusesAPendingPreReleaseWhenGitHubCannotBeReached`). The unfinished check needs what `Plan`
returns, so it follows it. Under `--module`, `run` narrows the releases first, so only that module's own
release is judged.

Re-running only a failed `ship` job runs neither `plan` nor `tag` again, `toleo-ship.yml` is the
repository's own file, and the `announce` job that follows runs `publish --finalize`, so nothing checks
`ship-contract` (`repo check` accepts a ship contract of 2 or 3, repocmd/diff.go:84). docs/ci.md states this
under "moving a ship workflow from contract 2 to 3".

The file is read through `git.FS(g, "HEAD")`, so a commit after the release commit can fix it; a new run
picks that up, and a re-run of the old run reads the old file. `ShipRefusal` compares with its own
`channelContract = 3` (githubactions/ship.go), not `platform.ScaffoldContract`, so raising the scaffold
contract does not refuse files that name 3.

`go -C source/toleo test ./internal/publish -run 'Ship|PreRelease|OlderLine|StableVersion|Contract'` passes.
