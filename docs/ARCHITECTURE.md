# Architecture

Read this before moving a package boundary, adding a dependency between packages, or adding a language,
a forge or a CI platform. The terms in bold are defined in [CONTEXT.md](../CONTEXT.md), and the reasons
are in [adr/](adr/README.md).

## Overview

toleo releases the **Module**s of one repository, each at its own version. `toleo release` reads git
history, decides the next versions and opens a pull request that already holds the final manifests,
changelogs and a release plan, `.toleo/release.yaml`. Merging that pull request is the release: the
generated **Pipeline** then runs `toleo publish`, which makes tags and GitHub Releases agree with the
merged plan. toleo is one Go binary, and this repository releases itself with it.

## Code map

The one Go module is `source/toleo`, whose path is `github.com/pedromvgomes/toleo`. Packages below are in
its `internal/`.

```mermaid
flowchart LR
  config[".toleo.yaml and manifests"] --> workspace
  git --> history
  workspace --> history
  history --> plan
  workspace --> plan
  plan --> release
  release -->|pull request| planfile[".toleo/release.yaml"]
  planfile -->|merged| publish
  publish --> forge["forge: tags and Releases"]
```

| Where | Purpose | May depend on |
|---|---|---|
| `app` | builds the CLI, registers the languages and mounts every command | everything |
| `config` | loads and validates `.toleo.yaml` | nothing internal |
| `git` | the one way to reach a repository: an interface over the `git` binary | nothing internal |
| `workspace` | the graph of **Module**s, their levels and requirements | `config`, `language` |
| `history` | each **Module**'s latest tag, its last stable one and the commits since each, without what a release wrote outside its modules | `git`, `planfile`, `version`, `workspace` |
| `commits`, `version`, `plan`, `notes` | the pure decisions: what changed, the next version, the notes | each other, and the types of `config`, `git`, `history` and `workspace` |
| `planfile` | reads, writes and validates `.toleo/release.yaml` | `workspace` |
| `language` | the contract of a **Language adapter**, and its registry | `config`, `git`, `output` |
| `language/gomod`, `language/golang`, `language/typescript`, `language/generic` | the adapters | `language`; `golang` also `gosum`, `modrewrite`, `guard`, `planfile`, `workspace` |
| `forge` | what the release flow needs from a **Forge** | nothing internal |
| `github` | the GitHub implementation, and where the GitHub token is resolved | `forge` |
| `platform` | the **CI platform** seam: the run's environment and the rendering of the **Pipeline** | `output`, `pipeline` |
| `platform/githubactions` | the GitHub Actions implementation, with the workflow templates | `platform`, `pipeline`, `output` |
| `pipeline` | the neutral model of the **Pipeline** | `config`, `workspace` |
| `release`, `publish` | the two halves of a release: before and after the merge | the packages above |
| `initcmd`, `repocmd`, `checkcmd`, `verifycmd`, `statuscmd`, `graphcmd`, `execcmd` | one command each | the packages above |
| `output` | results, the JSON envelope, coded errors and `Effects` | nothing internal |
| `distribution` | tests only: the checks on this repository's own pipeline, installer and stack | |

Smaller helpers such as `gosum`, `guard`, `major`, `modrewrite` and `prompt` are described in
[.agentic-toolkit/repo.md](../.agentic-toolkit/repo.md).

Outside the Go module, `.agentic-toolkit/catalog/` is the agent stack other repositories adopt, and
`docs/spikes/` holds prototypes that nothing builds.

## Invariants

**Deciding and doing**

- **Invariant:** the packages that decide a release (`commits`, `version`, `plan`, `notes`) take values
  and return values, and do no I/O. (ADR 0018)
- **Invariant:** a repository is reached only through `git`, and a code forge only through the `forge`
  interface. (ADRs 0018 and 0029)
- **Invariant:** every step that changes state goes through `output.Effects`, so `--dry-run` reports it
  and changes nothing. (ADR 0016)
- **Invariant:** everything is under `internal/`. No other module imports toleo's packages. (ADR 0018)

**The release**

- **Invariant:** the merge of the plan is the release. `publish` only creates the tags and Releases the
  merged plan calls for, and running it again finishes a run that stopped. (ADR 0002)
- **Invariant:** `publish` refuses a **Module** whose tree differs from the one its plan recorded.
  (ADR 0002)
- **Invariant:** the generated **Pipeline** tags nothing before its build succeeded, and makes a Release
  public only after the ship stage succeeded. (ADR 0021, `TestTheTagCheckPassesOnlyWhenExactlyTheBuiltFilesArrived`)
- **Invariant:** toleo builds and tests no **Module** itself. Build, ship and validate are
  **Extension point**s. (ADR 0028)
- **Invariant:** a TypeScript lockfile is edited in place. No package manager runs in a release. (ADR 0024)
- **Invariant:** a **Module** whose requirement excludes a sibling's new version joins the release.
  `release.Prepare` decides it, and only the language says whether a requirement admits a version, through
  the optional `Admitter` and `Excluder` interfaces of `language`. (ADR 0034)
- **Invariant:** a **Module** planned at a stable version requires no pre-release of a sibling. The `Check`
  stage of the Go and TypeScript adapters refuses it. (ADR 0034)

- **Invariant:** nobody makes a tag or a GitHub Release of this repository by hand. (ADR 0012)

**The seams**

- **Invariant:** `language` imports only `config`, `git` and `output`. An adapter is given its own
  units, never the workspace. (`.agentic-toolkit/repo.md`)
- **Invariant:** a command or flag only one **Language** has is a **Language command**, never a flag on a
  neutral one. `publish --build` is the one exception. (ADR 0030)
- **Invariant:** `publish` calls the same forge steps in the same order on every **Forge** and never
  branches on a capability. (ADR 0029)
- **Invariant:** every language, forge and platform implementation passes the contract suite of its
  interface, in `languagetest`, `forgetest` and `platformtest`. `git` and its fake share one in `gittest`.
  (ADR 0022)
- **Invariant:** GitHub Actions' variables are read only in `platform/githubactions`, and it reads no
  forge credential. (ADR 0028, `.agentic-toolkit/repo.md`)
- **Invariant:** there is no plugin protocol. A language or platform is a package in this repository.
  (ADR 0022)

**Generated files**

- **Invariant:** this repository's `toleo.yml` and install action equal what the renderer produces for
  it, so a change to a template re-renders them in the same pull request. (ADR 0029,
  `TestSelfReleasePipelineIsWhatRepoSyncRenders`)
- **Invariant:** `toleo repo sync` creates a scaffold once and never rewrites or deletes it. A change to
  what the workflow and the scaffolds expect of each other raises `ScaffoldContract`. (ADR 0028)

## Boundaries

toleo meets the outside at the `git` binary (`git`), the `go` command (`publish.RunGo`, handed to the Go
adapter), GitHub's API and `gh auth token` (`github`), npm registries (`language/typescript`), and the
commands a user passes to `toleo exec` (`execcmd`). `toleo update` and the background update check come
from the `go.vipengele.org/update` library, configured in `app`. What each side is trusted with is in
the [threat model](THREAT_MODEL.md).

## Cross-cutting concerns

- **Output**: read commands take `--json` and print one versioned envelope. Removing or changing a field
  raises `output.SchemaVersion`; adding one does not.
- **Errors** a script may act on are an `output.Error` with a stable code.
- **Configuration** is strict: an unknown or repeated key in `.toleo.yaml` or the release plan is an
  error.
- **Testing**: statement coverage is held at 100% (`.lydite/config.yml`), so a process boundary is reached
  through a seam a test can replace.
- **Documentation**: `docs/commands.md` names every command and flag, which
  `TestCommandsReferenceCoversTheCLI` checks.

## What this is not

- Not a task runner or a workspace manager: builds stay in the repository's own build stage. (ADR 0022)
- Not a service: nothing is hosted, and there is no MCP server. (ADR 0016)
- Not an importable library, and not installable with `go install`.
