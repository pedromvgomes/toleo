# CI

modyard runs in GitHub Actions in two forms: the reusable workflow
[`release.yml`](../.github/workflows/release.yml), which is the whole release flow from one job, and
the composite action [`action.yml`](../action.yml) at the repository root, which installs modyard
and runs one command.

## The reusable workflow

Copy [`docs/examples/modyard.yml`](examples/modyard.yml) to `.github/workflows/modyard.yml`:

```yaml
name: modyard

on:
  pull_request:
  push:
    branches: [main]

jobs:
  release:
    uses: vipengele/modyard/.github/workflows/release.yml@v1
    permissions:
      contents: write
    secrets:
      app-id: ${{ secrets.MODYARD_APP_ID }}
      app-private-key: ${{ secrets.MODYARD_APP_PRIVATE_KEY }}
```

Exactly one of its jobs runs for each event:

| Job | Runs on | Does |
|---|---|---|
| `check` | every pull request except the release pull request | `modyard init`, builds and tests every module, `modyard check`. |
| `release-pr` | the pull request from the release branch of the same repository | `modyard init --release` (no workspace, the planned versions served by a local module proxy), builds and tests the planned modules, `modyard check --release`. |
| `publish` | a push to the default branch | `modyard publish --verify --json --branch <default-branch>`: tags the merged plan, creates the GitHub Releases, verifies the versions resolve, moves floating major tags. |

A pull request from a fork whose branch is named like the release branch runs `check`, not
`release-pr`.

### Inputs

| Input | Type | Default | Meaning |
|---|---|---|---|
| `modyard-ref` | string | `v1` | The ref of `vipengele/modyard` whose action handles the App's private key and whose release binary is installed. A tag such as `v1` is a mutable ref; a caller who pins `release.yml` by commit SHA sets this to that same SHA. |
| `version` | string | empty | The modyard release to install, as the action's `version` input takes it. Empty means the highest `vX.Y.Z` release tag `modyard-ref` points at; a branch or commit no release tag points at fails until this is set. `source` builds from the checkout of `modyard-ref`. |
| `go-version` | string | empty | The Go version to set up. Empty means the highest `go` directive among the workspace modules. |
| `build-command` | string | `go build ./...` | Builds one module, run in every module's directory. Split on whitespace and run without a shell: quotes, pipes and variables are not interpreted. |
| `test-command` | string | `go test ./...` | Tests one module, run and split like `build-command`. |
| `default-branch` | string | `main` | The branch whose pushes publish releases. |
| `release-branch` | string | `modyard/release` | The branch of the release pull request. Keep it equal to `release.branch` of `.modyard.yaml`. |

### Secrets

| Secret | Required | Meaning |
|---|---|---|
| `app-id` | yes | The id of the repository's GitHub App. |
| `app-private-key` | yes | The private key of the repository's GitHub App. |

`modyard init --app` creates the App with `contents: write` and `pull_requests: write` and stores
its id and key as the repository secrets `MODYARD_APP_ID` and `MODYARD_APP_PRIVATE_KEY`
(`--app-id-secret` and `--private-key-secret` rename them). Only the `publish` job reads them. It
acts as the App so that the tags it pushes trigger the workflows that listen for tags, which a
push made with the default `GITHUB_TOKEN` would not.

### Outputs

| Output | Meaning |
|---|---|
| `released` | The JSON array `released` of `modyard publish --json`: one object per tag with its `path`, `module`, `version`, `tag`, `level` and `release_url`. `[]` when `publish` released nothing, and empty when `publish` did not run. |

### Permissions

The caller's job grants `contents: write`, because a called workflow can only narrow what its caller
grants. Of the called jobs, only `publish` has it; `check` and `release-pr` run with
`contents: read`.

### Consuming `released`

Read the output in a job that needs the release job, and skip it when nothing was released:

```yaml
jobs:
  release:
    uses: vipengele/modyard/.github/workflows/release.yml@v1
    permissions:
      contents: write
    secrets:
      app-id: ${{ secrets.MODYARD_APP_ID }}
      app-private-key: ${{ secrets.MODYARD_APP_PRIVATE_KEY }}

  announce:
    needs: release
    if: needs.release.outputs.released != '' && needs.release.outputs.released != '[]'
    runs-on: ubuntu-latest
    steps:
      - env:
          RELEASED: ${{ needs.release.outputs.released }}
        run: jq -r '.[] | "\(.tag) \(.release_url)"' <<<"$RELEASED"
```

Pass the output to a script through `env:`, never by expanding it inside `run:`.

### Branch protection

Protect the default branch and require the `check` and `release-pr` jobs, named
`<caller job> / check` and `<caller job> / release-pr` (`release / check` for the caller above); the
one that is skipped reports success. Also require branches to be up to date before merging:
`publish` refuses a release whose module trees differ from the ones the release pull request
recorded, so a release pull request merged onto a stale base fails to publish.

### Toolchain

`go-version` selects the Go toolchain. Left empty, the workflow sets up the highest `go` directive
among the workspace modules, and `GOTOOLCHAIN` keeps its default, so a module that asks for a newer
toolchain fetches it. modyard itself is installed from a release binary and needs no Go.

## The composite action

`uses: vipengele/modyard@v1` installs modyard and runs one command:

```yaml
- uses: vipengele/modyard@v1
  with:
    command: check
```

A downloaded binary is trusted in two links, each checked before the next is relied on:
`checksums.txt` is accepted only once its minisign signature verifies with modyard's release key,
and the archive is extracted and run only once its SHA-256 matches the one `checksums.txt` lists.
Release binaries are installed on Linux (X64, ARM64) and macOS (ARM64); use `version: source`
elsewhere.

### Action inputs

| Input | Required | Default | Meaning |
|---|---|---|---|
| `command` | yes | | The modyard command and its flags, such as `check` or `publish --verify --json`. Split on whitespace; quotes are not interpreted. |
| `args` | no | empty | Further arguments appended to `command`, split the same way. |
| `version` | no | empty | The release to install: `1.4.2`, `v1.4.2` or `latest`. Empty means the release matching the ref the action is used at when that is a version tag or a major tag such as `v1`, and the latest release otherwise. A commit SHA names no release and requires an explicit version. `source` builds `source/modyard` of the checkout at `source-path`. |
| `source-path` | no | `.` | With `version: source`, the directory holding a checkout of `vipengele/modyard`. Checking it out is the caller's step. |
| `app-id` | no | empty | The id of the GitHub App. With `private-key`, the action mints an installation token and exports it as `GH_TOKEN` to every later step of the job. |
| `private-key` | no | empty | The private key of the App named by `app-id`. |
| `go-version` | no | empty | The Go version to set up. Empty means the highest `go` directive among the modules `modyard graph` reports; a workspace modyard cannot read yet sets up no Go. |
| `working-directory` | no | `.` | The directory the command runs in. |

### Action outputs

| Output | Meaning |
|---|---|
| `json` | The standard output of the command when it runs with `--json`, and empty otherwise. It is set even when the command fails. |
| `token` | The App installation token, when `app-id` and `private-key` are set. Masked. |

The action takes no secret other than `private-key`, and no input is ever expanded into a script.

## Troubleshooting

- **Shallow clones.** modyard reads tags and history, so the checkout needs `fetch-depth: 0`. The
  reusable workflow does this itself; a job that uses the action directly must too. A shallow
  checkout reports modules with no history or tags that are missing.
- **`tree-drift`.** `modyard check --release` reports it when a module's tree on the release branch
  differs from the tree `.modyard/release.yaml` recorded, and `modyard publish` refuses a release
  with the code `drift`. Something changed a released module after the plan was written, usually a
  commit pushed to the release branch or a release pull request merged onto a stale base. Rerun
  `modyard release`, which resets the release branch and writes the plan again, and keep
  "require branches to be up to date" on.
- **Release guardrails.** `modyard check` (the `release-guardrails` check), `modyard release` and
  `modyard publish` (code `guard`) refuse a `go.mod` with any of these violations:
  `replace-directive`, `local-path`, `pseudo-version`, `unreleased-dependency`,
  `stale-dependency`, `go-directive-lower` and `major-path-mismatch`.
- **Other `publish` codes.** `plan` (the plan does not fit the workspace), `config`, `workspace`,
  `git`, `branch` (the release commit is not reachable from `--branch`), `tag-conflict` (a planned
  tag exists on another commit), `notes`, `github`, and, with `--verify`, `verify`, `unresolved`,
  `mismatch` and `build`. After a failure that follows the push, the next run creates the missing
  GitHub Releases.
- **`modyard-ref points at no vX.Y.Z release tag`.** `modyard-ref` is a branch or a commit; set
  `version` to the release to install, or `source`.
- **`publish` does not run the workflows that listen for tags.** The tags were pushed with
  `GITHUB_TOKEN`; the `app-id` and `app-private-key` secrets must be set so `publish` acts as the
  App.
