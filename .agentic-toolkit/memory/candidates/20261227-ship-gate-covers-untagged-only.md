---
about: "the ship-contract gate covers untagged releases only, and reads toleo-ship.yml at HEAD, not at the release commit"
saw:
  - source/toleo/internal/publish/publish.go
  - source/toleo/internal/publish/command.go
  - source/toleo/internal/platform/githubactions/ship.go
---

`checkShip` (publish.go) is handed `Result.Pending()` by `planOf` and `run` (command.go), so a release that
is already tagged is never refused, although `--plan` lists it as unfinished and the ship stage runs for it.
Every phase that tags passes the gate first, so such a tag comes from a toleo without the gate or from a
contract line lowered after tagging. The file is read through `git.FS(g, "HEAD")` so a commit after the
release commit can fix it. `ShipRefusal` uses its own constant 3, not `platform.ScaffoldContract`, so raising
the contract does not refuse files that name 3.
