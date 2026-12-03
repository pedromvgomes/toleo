# CI

toleomoja releases from GitHub Actions through a generated pipeline. `toleomoja repo sync` writes it
into the repository; it is built from toleomoja's reusable workflows
([`plan.yml`](../.github/workflows/plan.yml), [`release-pr.yml`](../.github/workflows/release-pr.yml),
[`tag.yml`](../.github/workflows/tag.yml) and [`announce.yml`](../.github/workflows/announce.yml))
and from the composite action [`action.yml`](../action.yml) at the repository root, which installs
toleomoja and runs one command. Nothing in it needs a secret to start.

## The pipeline

A release is built before it is tagged, and its GitHub Release is public only once everything that
ships it has succeeded:

```text
release pull request          release-pr    build and test the planned modules against the planned
                                            versions of their dependencies, toleomoja check --release

merge (push to default)       plan          what is pending (no tag) and unfinished (tagged, Release
        |                                   draft or missing), each with its release commit
        v
                              build         repository-owned, no credentials: builds at the release
        |                                   commit, uploads the artifact toleomoja-assets
        v
                              tag           toleomoja publish --assets: tags in dependency order, one
        |                                   atomic push, a draft Release per tag with its files
        v
                              ship          repository-owned, credentials: signs, pushes to a
        |                                   registry, deploys; idempotent
        v
                              announce      toleomoja publish --finalize --verify: publishes the
                                            Releases, moves floating tags, verifies the versions
```

| Stage | Workflow | Owner | Token | Writes |
|---|---|---|---|---|
| `release-pr` | `release-pr.yml` | toleomoja | none | nothing |
| `plan` | `plan.yml` | toleomoja | `TOLEOMOJA_TOKEN`, else `github.token` | nothing |
| `build` | `toleomoja-build.yml` | the repository | none | nothing |
| `tag` | `tag.yml` | toleomoja | `TOLEOMOJA_TOKEN`, else `github.token` | tags and draft Releases |
| `ship` | `toleomoja-ship.yml` | the repository | `secrets: inherit` | what the repository does |
| `announce` | `announce.yml` | toleomoja | `TOLEOMOJA_TOKEN`, else `github.token` | published Releases, floating tags |

toleomoja is a Go release tool. A manifest that is not a `go.mod`, such as a `package.json` or a
`pyproject.toml`, is not stamped by toleomoja: the repository's build stage derives the version from
the planned one in the pending entry (`version`, `tag`) and stamps it itself.

## What `toleomoja repo sync` generates

[`toleomoja repo sync`](commands.md#toleomoja-repo-sync) renders three files under `.github/workflows/`
from the [`pipeline`](config.md#pipeline) settings of `.toleomoja.yaml`. Commit all three.

| File | Kind | Owner |
|---|---|---|
| `toleomoja.yml` | managed | toleomoja. It opens with `# Managed by toleomoja`; [`toleomoja repo check`](commands.md#toleomoja-repo-check) reports any edit as drift and `repo sync` rewrites it. Change `.toleomoja.yaml` instead. |
| `toleomoja-build.yml` | scaffold | The repository. toleomoja creates it once, building nothing, and never compares, rewrites or deletes it. |
| `toleomoja-ship.yml` | scaffold | The repository, as `toleomoja-build.yml`. |

`toleomoja.yml` calls the reusable workflows at a pin. With `pipeline.source: release`, the default,
that is the moving major tag (`v1`) from toleomoja v1.0.0 on, and the exact release tag (`v0.4.2`)
before it, because the moving major tag of a v0 never floats. A development build of toleomoja has no
release to pin and fails with the code `dev-build`. With `pipeline.source: local` it calls the
repository's own workflows and builds toleomoja from source, which is how toleomoja releases itself.

### The build scaffold

`toleomoja-build.yml` keeps `on: workflow_call` and the inputs `pending` and `unfinished`, and
`toleomoja.yml` calls it with both. Its contract:

- **Inputs.** `pending` and `unfinished` are JSON arrays of the versions to build: those with no tag
  yet, and those whose tag exists but whose Release is a draft or missing. Each entry has `tag`,
  `module`, `path`, `version`, `level` and `commit`.
- **The `commit`.** A build checks out the entry's `commit`, the release commit that merged the
  plan, not HEAD: a release finished later by a dispatch rebuilds the same commit.
- **No credentials.** `toleomoja.yml` passes it no secret, and it holds `contents: read` plus what
  `pipeline.stages.build.permissions` adds, none of it `write`. It declares no `permissions:` of
  its own.
- **The seeded proxy.** The planned versions of other workspace modules have no tag yet, so a build
  resolves them through a local module proxy: after the checkout, run the toleomoja action with
  `command: init --release`, which exports `GOFLAGS`, `GOPROXY` and `GONOSUMDB` to every later step
  of the job, and build after it.
- **The artifact.** It uploads one artifact named `toleomoja-assets`, laid out `<tag>/<files>`, such
  as `libs/a/v0.2.0/a_linux_amd64.tar.gz`. A repository whose release is only its tags uploads
  none, and the tags get drafts with nothing attached.

### The ship scaffold

`toleomoja-ship.yml` keeps `on: workflow_call` and the same two inputs. Its contract:

- **Credentials.** `toleomoja.yml` passes it `secrets: inherit`, so it is the one stage that reads the
  repository's secrets, and grants it `contents: read` plus what `pipeline.stages.ship.permissions`
  adds, for instance `id-token: write` or `contents: write`.
- **Tagged already.** Every entry of `pending` and `unfinished` has its tag and a draft Release by
  now, so ship may attach further files to the draft, as `gh release upload <tag> <file> --clobber`
  (which needs `contents: write`).
- **Idempotent.** A run that fails is finished by running the workflow again, which ships every
  unfinished release again, so a step that already succeeded must succeed again.

## Triggers

`toleomoja.yml` starts on a pull request and on a push to `pipeline.default_branch`, both only when
`.toleomoja/release.yaml` changes (`paths: ['.toleomoja/release.yaml']`), and on `workflow_dispatch`.

- On a pull request, its `release-pr` job runs for the release pull request, from the
  `release.branch` branch of the same repository.
- On a push, which is the merge of the release pull request, `plan` decides what is pending.
- `workflow_dispatch` is for recovery, below. It must run from the default branch: from any other,
  `plan` fails, because the release commit publish is bound to is on the default branch.

**`release-pr` is never a required check.** The workflow does not start on a pull request that
leaves `.toleomoja/release.yaml` alone, and a required check that never starts stays pending, so every
ordinary pull request would wait on it forever. Protect the default branch with the repository's
ordinary checks, and require branches to be up to date before merging: `publish` refuses a release
whose module trees differ from the ones the release pull request recorded, so a release pull request
merged onto a stale base fails.

## Sweep and recovery

Publishing is a sweep, so a run that stopped part way is finished by the next one rather than
repeated. `toleomoja publish --plan --json` reports what is left:

- `pending`: planned versions whose tag does not exist.
- `unfinished`: planned versions whose tag exists and whose GitHub Release is a draft or missing.

The `plan` job runs it and the stages after it run only while either list holds an entry. A
failure in `build` leaves no tag. A failure after `tag` leaves tags and draft Releases, which are
`unfinished`. Re-run the failed run, or run `toleomoja` from the Actions tab with
`workflow_dispatch` on the default branch: `plan` lists every pending and unfinished version, the
build rebuilds each at its release commit, `tag` reattaches the files (a file whose name the draft
already has replaces that asset), and `ship` and `announce` finish the rest. Once every Release is
published, nothing is pending or unfinished and a dispatch does nothing.

## The `token` secret

The optional repository secret `TOLEOMOJA_TOKEN` is the `token` secret of `plan.yml`, `tag.yml` and
`announce.yml`. Without it they use the workflow's own `github.token`. Only one reason needs it:
tags and Releases pushed with the default `GITHUB_TOKEN` start no other workflow, so a workflow that
listens for `push` of tags or for a published Release does not run on what `toleomoja` created. Two
ways to get that behaviour:

- **Chain the work with `needs:`.** The generated workflow runs `ship` and `announce` after `tag` in
  one run, so work that must follow the tag needs no tag trigger. Put it in `toleomoja-ship.yml`, or
  in a job of your own that `needs` the pipeline's job.
- **Pass a token the repository created**, with `contents: write`, as the secret
  `TOLEOMOJA_TOKEN`. Its pushes start workflows like any other user's. An organisation that forbids
  personal access tokens mints one itself.

A token that cannot push cannot see draft Releases either, so `plan` reads a draft as missing; the
version is `unfinished` all the same.

## Permissions

The workflow holds no permission at the top level, and each job names its own:

| Stage | Holds |
|---|---|
| `release-pr`, `plan` | `contents: read` |
| `build` | `contents: read`, plus `pipeline.stages.build.permissions`, none of it `write` |
| `tag`, `announce` | `contents: write` |
| `ship` | `contents: read`, plus `pipeline.stages.ship.permissions` |

`pipeline.stages` is additive: every stage starts at `contents: read`, and a permission listed there
is added to it, never subtracted. The caller's job grants `contents: write` to `tag` and `announce`
because a called workflow can only narrow what its caller grants.

## The reusable workflows

Each runs on `workflow_call`. All of them check out `toleomoja/toleomoja` at `toleomoja-ref` into
`.toleomoja-action` and run toleomoja through the action at the root of that checkout; no expression is
expanded into a script.

### Inputs

| Input | Type | Default | Workflows | Meaning |
|---|---|---|---|---|
| `toleomoja-ref` | string | `v1` | all four | The ref of `toleomoja/toleomoja` whose action runs and whose release binary is installed. A tag such as `v1` is a mutable ref; a caller who pins a workflow by commit SHA sets this to that same SHA. |
| `version` | string | empty | all four | The toleomoja release to install, as the action's `version` input takes it. Empty means the highest `vX.Y.Z` release tag `toleomoja-ref` points at; a branch or commit no release tag points at fails until this is set. `source` builds from the checkout of `toleomoja-ref`. |
| `go-version` | string | empty | all four | The Go version to set up. Empty means the highest `go` directive among the workspace modules. |
| `default-branch` | string | `main` | `plan`, `tag`, `announce` | The branch whose pushes publish releases. The release commit must be on it. |
| `build-command` | string | `go build ./...` | `release-pr` | Builds one module, run in every planned module's directory. Split on whitespace and run without a shell. |
| `test-command` | string | `go test ./...` | `release-pr` | Tests one module, run and split like `build-command`. |
| `assets-artifact` | string | `toleomoja-assets` | `tag` | The artifact of the run that holds the files to attach, as `<tag>/<files>`. |
| `verify-build` | boolean | `false` | `announce` | Also builds every released dependent with a clean module cache when verifying. The checkout must then be at the release commit of every tag it publishes. |

### Secrets

| Secret | Required | Workflows | Meaning |
|---|---|---|---|
| `token` | no | `plan`, `tag`, `announce` | The token to look up, tag, create and publish Releases with. Defaults to the workflow's own token. |

### Outputs

| Output | Workflow | Meaning |
|---|---|---|
| `pending` | `plan` | The `pending` array of `toleomoja publish --plan --json`, as compact JSON. `[]` when nothing is pending. |
| `unfinished` | `plan` | The `unfinished` array, as compact JSON. `[]` when nothing is unfinished. |
| `has-work` | `plan` | `'true'` when `pending` or `unfinished` holds an entry, and `'false'` otherwise. |
| `drafts` | `tag` | The `drafts` array of `toleomoja publish --assets --json`: one object per draft Release with its `tag`, `release_url` and the names of the `assets` attached. |
| `released` | `announce` | The Releases this run published: the `released`, `swept` and `published` arrays of `toleomoja publish --finalize --json` joined and ordered by level, then path. Each has `path`, `module`, `version`, `tag`, `level` and `release_url`. `[]` when nothing was unfinished. |

Two runs of `tag.yml` or `announce.yml` for one repository never run at once, and neither is
cancelled: a run stopped between pushing its tags and creating their Releases leaves the Releases to
the next run.

### Toolchain

`go-version` selects the Go toolchain. Left empty, the workflows set up the highest `go` directive
among the workspace modules, and `GOTOOLCHAIN` keeps its default, so a module that asks for a newer
toolchain fetches it. toleomoja itself is installed from a release binary and needs no Go.

## The composite action

`uses: toleomoja/toleomoja@v1` installs toleomoja and runs one command:

```yaml
- uses: toleomoja/toleomoja@v1
  with:
    command: check
```

A downloaded binary is trusted in two links, each checked before the next is relied on:
`checksums.txt` is accepted only once its minisign signature verifies with toleomoja's release key,
and the archive is extracted and run only once its SHA-256 matches the one `checksums.txt` lists.
Release binaries are installed on Linux (X64, ARM64) and macOS (ARM64); use `version: source`
elsewhere.

### Action inputs

| Input | Required | Default | Meaning |
|---|---|---|---|
| `command` | yes | | The toleomoja command and its flags, such as `check` or `publish --verify --json`. Split on whitespace; quotes are not interpreted. |
| `args` | no | empty | Further arguments appended to `command`, split the same way. |
| `version` | no | empty | The release to install: `1.4.2`, `v1.4.2` or `latest`. Empty means the release matching the ref the action is used at when that is a version tag or a major tag such as `v1`, and the latest release otherwise. A commit SHA names no release and requires an explicit version. `source` builds `source/toleomoja` of the checkout at `source-path`. |
| `source-path` | no | `.` | With `version: source`, the directory holding a checkout of `toleomoja/toleomoja`. Checking it out is the caller's step. |
| `token` | no | empty | A GitHub token. When set, the action masks it and exports it as `GH_TOKEN` to every later step of the job. |
| `go-version` | no | empty | The Go version to set up. Empty means the highest `go` directive among the modules `toleomoja graph` reports; a workspace toleomoja cannot read yet sets up no Go. |
| `working-directory` | no | `.` | The directory the command runs in. |

### Action outputs

| Output | Meaning |
|---|---|
| `json` | The standard output of the command when it runs with `--json`, and empty otherwise. It is set even when the command fails. |

The action takes no secret other than `token`, and no input is ever expanded into a script.

## Troubleshooting

- **Shallow clones.** toleomoja reads tags and history, so the checkout needs `fetch-depth: 0`. The
  reusable workflows do this themselves; a job that uses the action directly must too. A shallow
  checkout reports modules with no history or tags that are missing.
- **`toleomoja-ref points at no vX.Y.Z release tag`.** `toleomoja-ref` is a branch or a commit, and the
  local action has no ref of its own to resolve a version from. Set `version` to the release to
  install, or `source`.
- **`toleomoja repo sync` fails with `dev-build`.** The running toleomoja is not a release, so it has
  no reusable workflows to pin. Run a released toleomoja, or set `pipeline.source: local`.
- **A draft Release is left behind.** The run stopped between `tag` and `announce`, or `ship` failed.
  The tag and the draft exist and `plan` lists the version as `unfinished`: run the workflow again,
  or with `workflow_dispatch` on the default branch.
- **A build fails after the merge.** Nothing is tagged. A deterministic failure cannot be fixed by
  a re-run: fix it forward on the default branch and open a new release pull request with
  `toleomoja release`; its plan replaces the merged one.
- **A second release pull request merged before the first finished.** Its plan replaces the first,
  and a version only the first named keeps a draft Release that no run publishes. Wait until the
  pipeline of a release has finished before merging the next. This is a known limitation.
- **`tree-drift`.** `toleomoja check --release` reports it when a module's tree on the release branch
  differs from the tree `.toleomoja/release.yaml` recorded, and `toleomoja publish` refuses a release
  with the code `drift`. Something changed a released module after the plan was written, usually a
  commit pushed to the release branch or a release pull request merged onto a stale base. Rerun
  `toleomoja release`, which resets the release branch and writes the plan again, and keep
  "require branches to be up to date" on.
- **Release guardrails.** `toleomoja check` (the `release-guardrails` check), `toleomoja release` and
  `toleomoja publish` (code `guard`) refuse a `go.mod` with any of these violations:
  `replace-directive`, `local-path`, `pseudo-version`, `unreleased-dependency`,
  `stale-dependency`, `go-directive-lower` and `major-path-mismatch`.
- **Other `publish` codes.** `plan` (the plan does not fit the workspace), `config`, `workspace`,
  `git`, `branch` (the release commit is not reachable from `--branch`), `tag-conflict` (a planned
  tag exists on another commit), `notes`, `github`, `assets` (an asset directory that does not match
  the pending and unfinished tags), and, with `--verify`, `verify`, `unresolved`, `mismatch` and
  `build`. After a failure that follows the push, the next run creates the missing GitHub Releases.
- **Workflows that listen for tags do not run.** The tags were pushed with `GITHUB_TOKEN`, whose
  pushes start no other workflow; chain the work with `needs:` or set the `TOLEOMOJA_TOKEN` secret to
  a token you created.
