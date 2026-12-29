# CI

toleo releases from GitHub Actions through a generated pipeline. `toleo repo sync` writes it into
the repository from `.toleo.yaml` and the requirements between the modules: one workflow, a local
action that installs toleo, and three stages the repository owns. Nothing in it needs a secret to
start.

The CI platform is an experimental seam: toleo reads the repository, the run URL, the runner's
temporary directory and the file that carries environment variables to the next steps through one
interface, and renders the pipeline through another, and GitHub Actions is the only implementation
of both. Nothing about it is configurable, and the interfaces may change as a second platform
appears.

## The pipeline

A release is built before it is tagged, and its GitHub Release is public only once everything that
ships it has succeeded. Each module the release plan lists runs a chain of its own:

```mermaid
flowchart LR
  plan["plan: publish --plan --json, split per module"]
  plan --> bA[build-a] --> tA["tag-a: publish --assets --module a"] --> sA[ship-a] --> aA["announce-a: publish --finalize --verify --module a"]
  plan --> bB[build-b] --> tB[tag-b] --> sB[ship-b] --> aB[announce-b]
  bA -. b requires a .-> bB
  tA -.-> tB
  sA -.-> sB
  aA -.-> aB
```

| Job | Runs | Owner | Token | Writes |
|---|---|---|---|---|
| `release-pr` | `toleo repo check`, then `toleo check --release`, on the release pull request | toleo | none | nothing |
| `validate` | `toleo-validate.yml`, once per release pull request, after `release-pr` | the repository | none | nothing |
| `plan` | `toleo repo check`, `toleo publish --plan --json`, then a script that splits the plan per module | toleo | `TOLEO_TOKEN`, else `github.token` | nothing |
| `build-<id>` | `toleo-build.yml` | the repository | none | nothing |
| `tag-<id>` | `toleo repo check`, a check that the built files arrived, then `toleo publish --assets <dir> --module <path>` | toleo | `TOLEO_TOKEN`, else `github.token` | tags and draft Releases |
| `ship-<id>` | `toleo-ship.yml` | the repository | `secrets: inherit` | what the repository does |
| `announce-<id>` | `toleo repo check`, the module's toolchain setup, then `toleo publish --finalize --verify --module <path>` | toleo | `TOLEO_TOKEN`, else `github.token` | published Releases, floating tags |

`<id>` is the slug of the module's path: its lower-case letters and digits, each run of other
characters one hyphen, and `root` for `.`. Two paths that slug to one id fail `toleo repo sync` with
the code `workspace`.

Each job of a module waits for `plan`, for the module's previous stage, and for the job of the same
stage of every module it requires, transitively. It runs when the plan lists the module, when the
module's own previous stage ended `success`, when the job of every requirement the plan lists ended
`success` at that stage, and when no job it waits for failed. `build` has no previous stage. A
requirement the plan does not list has its jobs skipped, and that skip does not stop its
dependents. The `if:` of `tag-libs-b`, where `libs/b` requires `libs/a`:

```yaml
if: ${{ !cancelled() && needs.plan.result == 'success' && needs.build-libs-b.result == 'success' && (needs.tag-libs-a.result == 'success' || !contains(fromJSON(needs.plan.outputs.modules), 'libs/a')) && !contains(needs.*.result, 'failure') && contains(fromJSON(needs.plan.outputs.modules), 'libs/b') }}
```

The `plan` term keeps the jobs out of a pull request run, where `plan` is skipped and has no
outputs. The status function keeps a skipped job from skipping the jobs that wait for it, so the
gate itself decides what a skip means. A requirement the plan lists must have succeeded at the same
stage, so a requirement whose stage failed or was skipped stops its dependents at that stage; one
the plan does not list may be skipped. A failed job stops only the jobs that wait for it. A
module's own previous stage that was skipped or failed stops the module's later stages, so a
scaffold that skips is read as an upstream failure. A release can stop part way, with some modules
tagged and others not; the next run finishes it, below.

The `plan` job reads `toleo publish --plan --json` and writes the outputs `modules` (the paths
pending or unfinished) and `pending-<id>` and `unfinished-<id>` for each module, which the module's
jobs pass to the stages. It fails, naming the module, when the plan lists a path the workflow has no
chain for: the workflow is out of date, and `toleo repo sync` renders it again. A new requirement
between two modules also changes the rendering, so it is drift until `repo sync`.

toleo does not build. A manifest that is not a `go.mod`, such as a `package.json` or a
`pyproject.toml`, is not stamped by toleo: the repository's build stage derives the version from
the planned one in the pending entry (`version`, `tag`) and stamps it itself.

### The pipeline checks itself

Every job that installs toleo runs `toleo repo check` as its first step after the install, so a
pipeline that no longer matches `.toleo.yaml` and the modules fails there, naming `toleo repo sync`,
before it tags or publishes anything. On the release branch `toleo check --release` reports the
same drift as the finding `pipeline-drift`, an error per file that is drifted, missing or outdated.
The finding is for a release pull request that edits `.toleo.yaml` or a module without running
`repo sync`.

### Toolchains

A language reports the toolchain its stages need, and `toleo graph --json` carries it as
`toolchain` for each module. The GitHub renderer maps the name to a setup step: `go` is a pinned
`actions/setup-go`. Only the `announce` job of a module with a toolchain gets the step, since
`publish --verify` is the one toleo step that runs the language's own command. For a Go module it compares the hashes the go command downloads with those toleo computes from the release commit, so a module no other module depends on is checked too. The version is not
rendered into the workflow. A step before the setup reads it when the job runs, from
`toleo graph --json`, with the module's path passed through `env:`, so a change of the `go`
directive is no drift. A toolchain the renderer has no setup for fails `repo sync` and `repo check`
naming it, and a repository of only `generic` modules, or of TypeScript packages, renders no setup
at all.

## What `toleo repo sync` generates

[`toleo repo sync`](commands.md#toleo-repo-sync) renders five files. Commit all five.

| File | Kind | Owner |
|---|---|---|
| `.github/workflows/toleo.yml` | managed | toleo. It opens with `# Managed by toleo`; [`toleo repo check`](commands.md#toleo-repo-check) reports any edit as drift and `repo sync` rewrites it. Change `.toleo.yaml` instead. |
| `.github/actions/toleo/action.yml` | managed | toleo, as `toleo.yml`. |
| `.github/workflows/toleo-build.yml` | scaffold | The repository. toleo creates it once, building nothing, and never compares, rewrites or deletes it. |
| `.github/workflows/toleo-ship.yml` | scaffold | The repository, as `toleo-build.yml`. |
| `.github/workflows/toleo-validate.yml` | scaffold | The repository, as `toleo-build.yml`. It validates nothing until the repository fills it in. |

Every `uses:` of a rendered file is pinned to a full commit SHA with a `# vX.Y.Z` comment, and the
template in toleo is the source of the pins. Dependabot bumps actions in `.github/workflows`, and a
bump of a rendered file makes `repo check` report drift. Resolve that pull request by bumping the
pin in the template and running `toleo repo sync`, or close it.

Values reach scripts through `env:`, never as expressions inside a script.

### The install action

`.github/actions/toleo/action.yml` is a local composite action that installs toleo and puts it on
`PATH`. Every job that runs toleo checks out the repository and then uses it, as
`uses: ./.github/actions/toleo`. Because a local action resolves from the workspace, on a pull
request it comes from the pull request's tree, and review of that tree is the trust boundary, as it
is for the workflow itself.

It has two forms, chosen when the pipeline is rendered:

- **Download and verify**, the default. The action installs a pinned minisign, downloads the
  archive, `checksums.txt` and `checksums.txt.minisig` of the latest release of
  `pedromvgomes/toleo` with `gh release download`, retrying, and verifies the signature of
  `checksums.txt` against toleo's release key, the one every toleo binary embeds. Only then does it
  check the archive's SHA-256 against `checksums.txt`, and only then does it install the binary into
  `$RUNNER_TEMP` and add it to `PATH`. Release binaries are installed on Linux (X64, ARM64) and
  macOS (ARM64).
- **Build from source**, rendered only when the repository is `pedromvgomes/toleo`: toleo's own
  pipeline builds toleo from the checked-out commit, with a pinned `setup-go` reading
  `source/toleo/go.mod` and `CGO_ENABLED=0 GOWORK=off go -C source/toleo build`. A release that
  breaks the rendering or the behaviour of the previous one can then release itself. A fork of toleo
  renders the download form. Renaming or moving the repository changes which form it gets.

### The scaffold contract

Each scaffold carries one comment line, `# toleo-scaffold-contract: 3`, naming the version of the
contract between `toleo.yml` and the scaffolds: the inputs they receive and what they must do with
them. `toleo repo check` reads the line of every scaffold that exists and accepts versions 2 and 3.
A scaffold whose line is missing or names any other version is `outdated`: `repo check` fails,
naming the scaffold and the versions toleo accepts, and `repo sync` neither rewrites it nor says
every file matches. The owner brings it up to date by hand and sets the line.

#### Moving a ship workflow from contract 2 to 3

Contract 2 remains valid only for the newest stable version of a module. Under contract 3 the ship scaffold also handles the
`channel` and `latest` of each entry. To move `toleo-ship.yml`:

1. Make every step that moves a pointer to the newest release, such as an npm dist-tag, choose it
   from the entry, as in [Choosing an npm dist-tag](#choosing-an-npm-dist-tag): a `beta` version
   and a stable version of an older line must not take the pointer of the latest stable one.
2. Change the line to `# toleo-scaffold-contract: 3`.

`toleo-build.yml` and `toleo-validate.yml` have nothing further to handle.

A pre-release, or a stable version of an older line (one below a tagged stable version of its
module), is refused with the code `ship-contract` until `toleo-ship.yml` names contract 3:
by `toleo release` (`toleo release --beta`, which makes [betas](versioning.md#betas-and-promotion),
before its first question), by the `ship-contract` check of the release pull request, and by
`toleo publish` before it tags. `publish --plan` and `publish --assets` also refuse such a version
whose tag exists and whose Release is a draft or missing, before the ship stage gets it. Re-running
only a failed `ship` job runs no toleo before it, so nothing checks it.

`publish` reads the file at the commit the pipeline runs on. When the release pull request is merged
already, including to recover an unfinished beta under contract 2, first commit a ship workflow that
names contract 3 to the default branch, then run `toleo` with `workflow_dispatch` on that branch; a
re-run of the old run reads the old file. A repository without `toleo-ship.yml` is not refused. The
line is your statement that the file handles the `channel` and `latest` of each entry: toleo cannot
detect a workflow that names 3 without handling them.

### The build scaffold

`toleo-build.yml` keeps `on: workflow_call` and the inputs `module`, `pending`, `unfinished` and
`artifact`, and `toleo.yml` calls it, once per module the plan lists, with all four. Its contract:

- **Inputs.** `module` is the path of the module to build. `pending` and `unfinished` are JSON
  arrays of that module's versions to build: those with no tag yet, and those whose tag exists but
  whose Release is a draft or missing. Each entry has `tag`, `module`, `path`, `version`, `level`,
  `commit`, `channel` and `latest`.
- **The `commit`.** A build checks out the entry's `commit`, the release commit that merged the
  plan, not HEAD: a release finished later by a dispatch rebuilds the same commit.
- **No credentials.** `toleo.yml` passes it no secret, and it holds `contents: read` plus what
  `pipeline.stages.build.permissions` adds, none of it `write`. It declares no `permissions:` of
  its own.
- **Always concludes.** It concludes `success` for every module the plan lists, even when it has
  nothing to build: a build that skips or fails is an upstream failure, and the module's `tag`,
  `ship` and `announce` stages do not run.
- **The artifact.** It uploads one artifact, named by the input `artifact` (`toleo-assets-<id>`),
  laid out `<tag>/<files>`, such as `libs/a/v0.2.0/a_linux_amd64.tar.gz`. The module's `tag` job
  downloads it and attaches each tag's files to its draft Release. A module whose release is only
  its tag uploads none, and the tag gets a draft with nothing attached.
- **The `assets` output.** It declares the workflow output `assets`, with the value
  `${{ jobs.build.outputs.assets }}`, and its job declares the output of the same name: a JSON array
  of the paths it uploaded, relative to the artifact root (`<tag>/<file>`), and `[]` when it uploads
  nothing. The rendered stub outputs `[]`. `upload-artifact` skips hidden files by default, so a
  dotfile listed in the output never arrives and fails the check below.

The `tag` job downloads the artifact by `pattern`, which matches none and downloads nothing, without
failing, for a module that uploads nothing, and then runs a check of what arrived. It
refuses to tag, and so creates no tag and no draft Release, unless the build's result is `success`,
its `assets` output is a JSON array of strings, and the regular files under the download directory
are exactly the files that array lists. A build that declares no `assets` output fails the check; `[]` passes only when nothing
arrived. A build that skips never reaches the check: the `tag` stage does not run.

### The ship scaffold

`toleo-ship.yml` keeps `on: workflow_call` and the inputs `module`, `pending` and `unfinished`. Its
contract:

- **Credentials.** `toleo.yml` passes it `secrets: inherit`, so it is the one stage that reads the
  repository's secrets, and grants it `contents: read` plus what `pipeline.stages.ship.permissions`
  adds, for instance `id-token: write` or `contents: write`.
- **Tagged already.** Every entry of `pending` and `unfinished` has its tag and a draft Release by
  now, so ship may attach further files to the draft, as `gh release upload <tag> <file> --clobber`
  (which needs `contents: write`).
- **Always concludes.** It concludes `success` for every module the plan lists, even when it has
  nothing to ship: a ship that skips or fails is an upstream failure, and the module's `announce`
  stage does not run.
- **Idempotent.** A run that fails is finished by running the workflow again, which ships every
  unfinished release again, so a step that already succeeded must succeed again.
- **Channel and latest.** Each entry's `channel` is `stable`, or `beta` for a version with a
  pre-release suffix, and its `latest` is true for a stable version that no higher stable version
  of the module exists for.

#### Choosing an npm dist-tag

A ship step that publishes to npm takes the dist-tag from the entry: `latest` when `latest` is
true, `beta` for the channel `beta`, and another tag, here `previous`, for a stable version of an
older line. The inputs reach the script through `env:`:

```yaml
- env:
    PENDING: ${{ inputs.pending }}
    UNFINISHED: ${{ inputs.unfinished }}
  run: |
    jq -rn 'env.PENDING, env.UNFINISHED | fromjson[]
      | [.tag, if .latest then "latest" elif .channel == "beta" then "beta" else "previous" end]
      | @tsv' |
    while IFS=$'\t' read -r tag dist_tag; do
      echo "publish the package of ${tag} with: npm publish --tag ${dist_tag}"
    done
```

Replace the `echo` with the publish of that entry's package.

#### A mirror in the ship step

A Go module served through a mirror ships by running `toleo go mirror export --module <dir> --out
<dir>` in the ship scaffold and committing and tagging the result in the mirror repository. The
contract:

- **Exact files.** At each version the mirror holds exactly the exported files, no more: the module
  directory at the release commit, plus the repository root's `LICENSE` when the directory has
  none.
- **No `.gitattributes`.** The exported bytes are reproduced without the monorepo's
  `.gitattributes`, and a `go.mod` the attributes convert is refused with `drift`.
- **No modes.** File modes are not carried.
- **Release commit.** Pass the `commit` of the `pending` or `unfinished` entry as `--commit`. Without
  it the command exports the last release in the plan at `HEAD`, which is not the one a retried ship
  job is for once a later release has merged.
- **Needs.** The ship job needs toleo installed and the release commit's objects, with one commit
  of history behind it (a checkout of at least depth 2 at the release commit: with `--commit`, a
  release commit that is the oldest commit of a shallow checkout is refused), but no Go toolchain.

### The validate scaffold

`toleo-validate.yml` keeps `on: workflow_call` and declares no inputs. `toleo.yml` calls it once for
each release pull request, as the job `validate`, after `release-pr` succeeded and with
`contents: read`. It runs against the pull request's tree, which carries `.toleo/release.yaml`, so
`toleo exec --planned -- <command>` runs a command in each planned module's directory in dependency
order. The rendered stub validates nothing; fill it with the repository's own build and tests.

## Triggers and concurrency

`toleo.yml` starts on a pull request and on a push to `pipeline.default_branch`, both only when
`.toleo/release.yaml` changes (`paths: ['.toleo/release.yaml']`), and on `workflow_dispatch`.

- On a pull request, its `release-pr` job runs `toleo repo check` and `toleo check --release`, for
  a pull request from the same repository, and `validate` runs after it.
- On a push, which is the merge of the release pull request, `plan` decides what is pending.
- `workflow_dispatch` is for recovery, below. It must run from the default branch: from any other,
  `plan` fails, because the release commit publish is bound to is on the default branch.

Release runs (`push` and `workflow_dispatch`) share the concurrency group
`toleo-release-<repository>` and never cancel one another, so a release in progress is finished
before the next starts. A `pull_request` run has a group of its own, so it never replaces a pending
release run.

**`release-pr` is never a required check.** The workflow does not start on a pull request that
leaves `.toleo/release.yaml` alone, and a required check that never starts stays pending, so every
ordinary pull request would wait on it forever. Protect the default branch with the repository's
ordinary checks, and require branches to be up to date before merging: `publish` refuses a release
whose module trees differ from the ones the release pull request recorded, so a release pull request
merged onto a stale base fails.

## Sweep and recovery

Publishing is a sweep, so a run that stopped part way is finished by the next one rather than
repeated. `toleo publish --plan --json` reports what is left:

- `pending`: planned versions whose tag does not exist.
- `unfinished`: planned versions whose tag exists and whose GitHub Release is a draft or missing.

The `plan` job runs it and the chains of the modules it lists run. A failure in `build`, or a download of its
files that fails or comes up short, leaves no tag for that module. A failure after `tag` leaves tags and draft Releases, which are `unfinished`.
Re-run the failed run, or run `toleo` from the Actions tab with `workflow_dispatch` on the default
branch: `plan` lists every pending and unfinished version, each build rebuilds its module at the
release commit, `tag` reattaches the files (a file whose name the draft already has replaces that
asset), and `ship` and `announce` finish the rest. Once every Release is published, nothing is
pending or unfinished, every module job is skipped and a dispatch does nothing.

A pre-release, or a stable version of an older line, that `ship-contract` refuses needs a ship
workflow naming contract 3 first
([moving to contract 3](#moving-a-ship-workflow-from-contract-2-to-3)).

## `NPM_TOKEN` for a private registry

`publish --verify` reads `NPM_TOKEN` from the environment of the process and sends it as a bearer
token to one registry only: the one `NPM_REGISTRY` names, else `https://registry.npmjs.org`, and only
over `https` or to a loopback host. A package whose `publishConfig.registry` is any other gets no
token, so a changed manifest cannot send the credential elsewhere. A public registry needs none. A
registry that answers 401 or 403 fails the verification at once, saying what to set. The generated
`announce` jobs pass no such variables, so a repository whose packages sit on a private registry
verifies them in a job of its own, with `NPM_TOKEN` and `NPM_REGISTRY` in its `env:`, running
`toleo publish --verify-only --tags <tags>`.

## The `TOLEO_TOKEN` secret

The optional repository secret `TOLEO_TOKEN` is the token of `plan`, `tag-<id>` and `announce-<id>`.
Without it they use the workflow's own `github.token`. Only one reason needs it: tags and Releases
pushed with the default `GITHUB_TOKEN` start no other workflow, so a workflow that listens for
`push` of tags or for a published Release does not run on what `toleo` created. Two ways to get
that behaviour:

- **Chain the work with `needs:`.** The generated workflow runs `ship` and `announce` after `tag` in
  one run, so work that must follow the tag needs no tag trigger. Put it in `toleo-ship.yml`, or
  in a job of your own that `needs` the pipeline's job.
- **Pass a token the repository created**, with `contents: write`, as the secret
  `TOLEO_TOKEN`. Its pushes start workflows like any other user's. An organisation that forbids
  personal access tokens mints one itself.

A token that cannot push cannot see draft Releases either, so `plan` reads a draft as missing; the
version is `unfinished` all the same.

## Permissions

The workflow holds no permission at the top level, and each job names its own:

| Job | Holds |
|---|---|
| `release-pr`, `plan`, `validate` | `contents: read` |
| `build-<id>` | `contents: read`, plus `pipeline.stages.build.permissions`, none of it `write` |
| `tag-<id>`, `announce-<id>` | `contents: write` |
| `ship-<id>` | `contents: read`, plus `pipeline.stages.ship.permissions` |
| `cleanup` | `contents: read`; its app token holds `contents: write` and `pull-requests: write` ([the cleanup job](#the-cleanup-job)) |

`pipeline.stages` is additive: every stage starts at `contents: read`, and a permission listed there
is added to it, never subtracted.

## The cleanup job

A repository that tracks a `go.work` with versioned `replace` lines can have them removed once the
tags exist. The generated workflow gains a `cleanup` job only when `pipeline.bot` is set:

```yaml
pipeline:
  bot:
    environment: release-bot
    id_variable: BOT_APP_ID
    key_secret: BOT_APP_KEY
```

The names of the variable and the secret must be plain identifiers (letters, digits and
underscores), since they are written into the workflow as `vars.<name>` and `secrets.<name>`.

- **When it runs.** It needs `plan` and every module's `build-<id>`, `tag-<id>`, `ship-<id>` and
  `announce-<id>` jobs, and runs once the plan succeeded and none of them failed or was cancelled.
  A module the plan does not list has all its jobs skipped, which is not a failure, so a
  `workflow_dispatch` re-run with an empty plan reruns a failed cleanup. It is idempotent. It does not run on pull requests.
- **What it does.** In the configured environment it mints an app token with
  `actions/create-github-app-token`, narrowed to `contents: write` and `pull-requests: write`,
  checks out the default branch with full history and tags, and runs `toleo publish --cleanup`.
  `TOLEO_TOKEN` is not used.

Setup:

- Create a GitHub environment restricted to the default branch, holding the variable with the app's
  client id and the secret with its private key.
- Give the app `contents` and `pull requests` write access, and let it bypass the default branch's
  protection, since the squash merge has no reviewer.

The bypass is limited by `publish --cleanup` itself: it refuses unless the diff is exactly the
expected `go.work` removals, and it merges at the head SHA it pushed. See
[ADR 0032](adr/0032-release-tidies-the-go-modules-and-a-bot-app-cleans-up-go-work.md).

## Releasing toleo itself

toleo releases itself through the pipeline it generates, with the differences that follow from
[ADR 0025](adr/0025-a-go-module-distributed-as-assets-is-not-resolved-by-the-go-command.md) and
[ADR 0029](adr/0029-the-forge-follows-the-release-flow-and-toleo-builds-itself-from-source.md).

**Setup.**

- The `release` environment holds the secrets the ship stage reads. It is usable from the default
  branch only, so no other branch can sign.
- `MINISIGN_KEY` is a secret of that environment: the whole of a minisign secret key file, generated
  without a password. Its public half is
  [`source/toleo/internal/app/minisign.pub`](../source/toleo/internal/app/minisign.pub), the key every
  toleo binary trusts.
- `TOLEO_TOKEN` is optional, as for any repository ([below](#the-toleo_token-secret)).

**Running `toleo release`.** No release exists to download, and the module cannot be `go install`ed,
so build a binary from the checkout and run it:

```sh
CGO_ENABLED=0 GOWORK=off go -C source/toleo build -o <dir>/toleo ./cmd/toleo
<dir>/toleo release
```

**The flow.** Merging the release pull request starts `toleo.yml`: `plan` lists the pending
versions, `build-source-toleo` builds the archives with goreleaser at the release commit,
`tag-source-toleo` tags them and creates the draft Release with the archives attached,
`ship-source-toleo` signs `checksums.txt` and uploads `checksums.txt.minisig` to the draft, and
`announce-source-toleo` publishes it. The install action builds toleo from the checked-out commit
rather than downloading a release.

**What differs from other modules.**

- A release is stable, `vX.Y.Z`, or a beta, a semver pre-release such as `v0.7.0-beta.1`;
  `toleo-build.yml` and `toleo-ship.yml` accept both and refuse any other tag, build metadata
  included. A beta is built and signed like a stable version. Its GitHub Release is marked a
  pre-release and never "Latest", so `install.sh`, the download form of the install action and
  `toleo update` on the stable channel stay on the latest stable release.
- The first release is v0.1.0, and it does not float: the floating major tag (`v1`) starts at
  v1.0.0, never for a v0.
- `publish --verify` is vacuous for a `distribution: assets` module: `assets` is a Go module the go
  command does not resolve (`registry` is one it resolves, through a mirror or not), so there is nothing to compare. Verify the archives and the signature by hand, downloading the
  release's archive, `checksums.txt` and `checksums.txt.minisig`, with the command of the
  [README](../README.md#install):

  ```sh
  minisign -V -P RWSuder7AXeLxaLFBGGYsDp3yk7CvbXLGB0LjYNMIbXHPHfMp1c0q/J9 \
    -m checksums.txt -x checksums.txt.minisig
  sha256sum --check --ignore-missing checksums.txt
  ```

**Recovery.** Running the workflow again finishes an unfinished release, as in
[Sweep and recovery](#sweep-and-recovery). A release is fixed forward: when the first run fails
after the tag is pushed and the defect is in the built binary, v0.1.0 is burned. Never retag it or
delete it; release v0.1.1 through the pipeline.

## Troubleshooting

- **Shallow clones.** toleo reads tags and history, so every job that runs toleo checks out with
  `fetch-depth: 0`. A job of your own that runs toleo must too. A shallow checkout reports modules
  with no history or tags that are missing.
- **`toleo repo sync` fails with `repository`.** Neither `GITHUB_REPOSITORY` nor the URL of the
  `origin` remote names a repository. Run it in a clone with an `origin` remote, or set
  `GITHUB_REPOSITORY` to `owner/name`.
- **`toleo repo sync` fails with `workspace`.** A module's manifest cannot be loaded, or two module
  paths give the same job id. The rendering needs the workspace, so this is never drift.
- **A job fails at `toleo repo check`.** The pipeline differs from what `.toleo.yaml` and the
  modules render. Run `toleo repo sync` and merge its result. For a scaffold reported `outdated`,
  `repo sync` changes nothing: update the scaffold to the newest contract named in the message and
  set its `toleo-scaffold-contract` line.
- **A pre-release, or a stable version of an older line, fails with `ship-contract`.**
  `toleo-ship.yml` names a contract below 3, or none.
  Bring it up to date as in
  [Moving a ship workflow from contract 2 to 3](#moving-a-ship-workflow-from-contract-2-to-3).
  toleo reads only the line, so a file that names 3 without handling `channel` and `latest` is not
  caught.
- **`toleo repo sync` fails naming a toolchain.** A language reported a toolchain the GitHub
  renderer cannot set up. Nothing in `.toleo.yaml` changes that.
- **The plan job fails naming a module.** The release plan lists a module the workflow has no chain
  for. Run `toleo repo sync` and merge its result.
- **A draft Release is left behind.** The run stopped between `tag` and `announce`, or `ship` failed.
  The tag and the draft exist and `plan` lists the version as `unfinished`: run the workflow again,
  or with `workflow_dispatch` on the default branch. A pre-release, or a stable version of an older
  line, under a ship workflow below contract 3 is refused instead: see
  [moving to contract 3](#moving-a-ship-workflow-from-contract-2-to-3).
- **A build fails after the merge.** Nothing is tagged for that module. A deterministic failure
  cannot be fixed by a re-run: fix it forward on the default branch and open a new release pull
  request with `toleo release`; its plan replaces the merged one.
- **A second release pull request merged before the first finished.** Its plan replaces the first,
  and a version only the first named keeps a draft Release that no run publishes. Wait until the
  pipeline of a release has finished before merging the next. This is a known limitation.
- **`tree-drift`.** `toleo check --release` reports it when a module's tree on the release branch
  differs from the tree `.toleo/release.yaml` recorded, and `toleo publish` refuses a release
  with the code `drift`. Something changed a released module after the plan was written, usually a
  commit pushed to the release branch or a release pull request merged onto a stale base. Rerun
  `toleo release`, which resets the release branch and writes the plan again, and keep
  "require branches to be up to date" on.
- **Release guardrails.** `toleo check` (the `release-guardrails` check), `toleo release` and
  `toleo publish` (code `guard`) refuse a `go.mod` with any of these violations:
  `replace-directive`, `local-path`, `pseudo-version`, `unreleased-dependency`,
  `stale-dependency`, `go-directive-lower` and `major-path-mismatch`. They also refuse, with
  `prerelease-dependency`, a Go or TypeScript module planned at a stable version that
  [requires a sibling's pre-release](versioning.md#stable-versions-and-pre-releases).
- **`replace` lines in a tracked `go.work`.** When the repository tracks its `go.work`, `toleo release`
  adds a `replace <module> <version> => ./<dir>` for each releasing Go module distributed as `registry`,
  so the release pull request builds against the planned versions. The lines are not part of the
  tagged module; the owners remove them after the release.
- **Other `publish` codes.** `plan` (the plan does not fit the workspace), `config`, `workspace`,
  `git`, `branch` (the release commit is not reachable from `--branch`), `tag-conflict` (a planned
  tag exists on another commit), `notes`, `github`, `assets` (an asset directory that does not match
  the pending and unfinished tags), and, with `--verify`, `verify`, `unresolved`, `mismatch` and
  `build`. After a failure that follows the push, the next run creates the missing GitHub Releases.
- **Workflows that listen for tags do not run.** The tags were pushed with `GITHUB_TOKEN`, whose
  pushes start no other workflow; chain the work with `needs:` or set the `TOLEO_TOKEN` secret to
  a token you created.
