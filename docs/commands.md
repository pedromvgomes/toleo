# Commands

```text
toleo <command> [flags]
```

toleo has twelve commands: `init`, `graph`, `status`, `check`, `verify`, `release`, `exec`,
`publish`, `repo` (with `repo sync` and `repo check`), `version`, `update` and `completion`. Run
`toleo <command> --help` for the same text in the terminal.

## Global flags

Every command accepts `-h`, `--help`, which prints its usage. There are no other global flags.

Two flags recur across commands and mean the same everywhere:

- `--json` prints the result as a versioned JSON envelope on standard output instead of text. The
  shape of each command's data is in [json.md](json.md).
- `--dry-run` reports what a command would change without changing it. When `--json` is also set,
  the report goes to standard error so the envelope stays the only thing on standard output.

Commands that talk to GitHub authenticate as the user `GH_TOKEN` names (`toleo publish` also
reads `GITHUB_TOKEN`), else as `gh auth token` reports. The repository is `GITHUB_REPOSITORY`, else
the `origin` remote. Environment variables of toleo itself carry the prefix `TOLEO_`.

A failed command with `--json` prints an error envelope with a stable `code` and exits non-zero.

## toleo init

Writes a `.toleo.yaml` listing every Go module of the repository, and every package of the npm,
pnpm or yarn workspace its root declares (as `language: typescript`), when it has none, a `go.work`
using every configured Go module at the highest `go` version among them, and the `/go.work` and
`/go.work.sum` lines of `.gitignore`. An existing `.toleo.yaml` is never changed, and a file that
is already up to date is not rewritten.
A `go.work` the repository tracks is left alone, with the `.gitignore` lines, and `--check` reports no drift for it.

```sh
toleo init
toleo init --check            # CI: fail when a file is out of date
toleo init --dry-run --json
```

| Flag | Meaning |
|---|---|
| `--check` | Exit non-zero when a file is out of date, writing none. |
| `--dry-run` | Report what would change without changing it. |
| `--json` | Print the result as a JSON document. |

`toleo init --release` sets up the environment in which a release builds its modules as
consumers will, and writes none of the workspace files. It sets `GOWORK=off` and serves the
planned versions of `.toleo/release.yaml` from a local module proxy, exporting `GOFLAGS`,
`GOPROXY` and `GONOSUMDB`. The environment is appended to the file `GITHUB_ENV` names, or printed as
`export` lines when it is unset. The proxy is served from `<runner temp>/toleo-proxy` when the
runner reports a temporary directory, else from a new temporary directory.
A `GONOPROXY` (else `GOPRIVATE`) of the environment is exported as `GONOPROXY`, with `GOPRIVATE`
emptied, since the go command fetches a module it matches from its repository instead of the proxy;
one that matches a planned module is refused with the code `usage`.

```sh
toleo init --release
```

| Flag | Meaning |
|---|---|
| `--release` | Set up the environment that builds modules as consumers will: no workspace, planned versions served by a local module proxy. |

## toleo graph

A read-only view of the workspace: every module of `.toleo.yaml` with its module path, `go`
version, the toolchain its release stages need, tag prefix, dependency level and the workspace modules it requires, a dependency marked
`bump_on` showing that a release of it forces a patch release of the module. Level 0 depends on no
other workspace module.

```sh
toleo graph
toleo graph --json
```

| Flag | Meaning |
|---|---|
| `--json` | Print the result as a JSON document. |

## toleo status

A read-only view of what every module would release at HEAD: its latest version, the version it
would release as and why. A module is `changed` (commits of its own), `cascade` (a `bump_on`
dependency releases), `affected` (a dependency changed but the module does not release) or clean.

`next` is the version a plain `toleo release` gives. A module on a beta also says what it is promoted
to, as in `beta, promotes to v1.2.0` or `changed, beta, promotes to v1.2.0`. `--json` adds its last
stable version (`stable`), the version `toleo release --beta` would give it (`next_beta`) and
`promotes`.

```sh
toleo status
toleo status -v
toleo status --since v1.4.0 --json
```

| Flag | Meaning |
|---|---|
| `--since` | Count the commits after this revision for every module, instead of after its latest release and its last stable version. |
| `-v`, `--verbose` | List the commits of every changed module. |
| `--json` | Print the result as a JSON document. |

## toleo check

The CI gate. It runs every check of the workspace (`unlisted-module`, `bump-on-edge`,
`go-directive-lower`, `go-directive-divergent` and `release-guardrails`), and on the release branch
`release.branch` names, or with `--release`, the checks of a release branch (`plan-invalid`,
`changed-not-planned`, `tree-drift`, `pipeline-drift`, `ship-contract`). `pipeline-drift` renders the release pipeline as
`toleo repo check` does and reports each file that is drifted, missing or outdated as an error.
`ship-contract` is an error when the release plan holds a pre-release, or a stable version of an
older line (one below a tagged stable version of its module), that has no tag yet and
`toleo-ship.yml` names a scaffold contract below 3, or none; a repository without that file, or
without a release plan, has no finding. `changed-not-planned` reports a module that changed since its
latest release, or that a `bump_on` dependency cascades to, and that the plan neither releases nor
skips; under a plan with no pre-release it also reports such a module that is on a beta. It exits non-zero when a check reports an error.

```sh
toleo check
toleo check --strict
toleo check --release --json
```

| Flag | Meaning |
|---|---|
| `--strict` | Treat warnings as errors. |
| `--release` | Also run the checks of a release branch, whatever branch is checked out. |
| `--json` | Print the result as a JSON document. |

## toleo verify

A read-only, network-free check that HEAD is consistent with the existing tags. It checks every
module's `go.mod` against the release guardrails (replace directives, local paths,
pseudo-versions, unreleased or stale workspace dependencies, a release whose major disagrees with
its module path, a lower `go` directive than a dependency's), resolves every workspace require
against the tags that exist, reports the modules changed since their latest tag, and gives the
order a plain release would tag them in, modules it promotes from a beta included. It exits non-zero on a violation or a require that names no tag.

```sh
toleo verify
toleo verify --json
```

| Flag | Meaning |
|---|---|
| `--json` | Print the result as a JSON document. |

## toleo release

Selects the modules to release, confirms their versions and notes, and writes the changelogs, the
`go.mod` and `go.sum` updates and the release plan `.toleo/release.yaml`. By default it works on
the release branch, reset from the base branch, which must be checked out, clean and up to date
with `origin`: it commits, force-pushes the branch and opens the release pull request, or updates
the one already open. With `--no-pr` it writes the release to the working tree instead and leaves
the commit to the caller. With `--dry-run` it prints the plan, the diff of every file, the commit and
the pull request instead of changing anything.

With `--beta` every releasing module gets the next beta, such as `1.2.0-beta.1` and then
`1.2.0-beta.2`, computed from every commit since its last stable version. The modules that release
are those changed since their latest release, and the ones cascading, joining or forced. A release
without `--beta` also promotes every module on a beta to stable, changed or not, with the reason
`promotion`. A `--bump` keyword counts from the last stable version, and never leads below the
version the latest beta leads to. A stable version given to a `--beta` run is refused with the code
`usage`, and so is `--beta` with a `--base` other than the default branch of `origin`, or
`--beta --no-pr` while another branch is checked out.

The notes of a beta list the commits since the latest release, and those of a stable version
everything since the last stable one; the beta sections stay in the `CHANGELOG.md`. The pull request
of a release holding pre-releases says so, and that a plain `toleo release` makes them final.

A version entering a major version of 2 or higher moves the module to the path of that major and
rewrites its dependents once confirmed, or with `--migrate` ([versioning](versioning.md#major-migrations)).

`--force` releases the modules it names although they have no changes since their latest tag, as
at least a patch, with the reason `override` ([versioning](versioning.md#forced-releases)). A
forced module is not offered in the selection, and one that was also skipped is refused.

A module of an npm or yarn workspace whose requirement on a releasing sibling excludes the new
version joins the release, whether or not it changed and even when `--skip` names it or it was
deselected ([versioning](versioning.md#joining-a-release)). Its version and notes are confirmed
like any other module's, so a scripted run answers them with `--bump` and `--notes`, or `--yes`.
The output and the pull request say which sibling and range made it join, and which packages that
are not TypeScript modules only have their range updated. They also list the installed packages of an
npm workspace that the release leaves on
[a version they exclude](versioning.md#installed-packages-that-exclude-the-new-version).

On a terminal it asks each question; with `--yes`, or when standard input is not a terminal, it
answers from the flags and fails naming the flag that would have answered a question it cannot.

```sh
toleo release
toleo release --dry-run
toleo release --yes --bump libs/foo=minor,libs/bar=v1.0.0 --skip libs/baz
toleo release --yes --migrate libs/foo --bump libs/foo=major
toleo release --yes --force libs/foo,libs/bar
toleo release --no-pr --yes
```

| Flag | Meaning |
|---|---|
| `--beta` | Release the next beta of each module instead of a stable version. |
| `--base` | The branch the release pull request merges into. The default branch of `origin` when unset. |
| `--bump` | Versions as `module=major\|minor\|patch\|vX.Y.Z`, comma-separated. |
| `--skip` | Modules to leave out of the release, comma-separated. |
| `--force` | Modules to release although they have no changes since their latest tag, comma-separated. |
| `--notes` | Release notes as `module=file`, comma-separated. Relative files are read from the working directory. |
| `--migrate` | Modules whose module path may move to a new major version, comma-separated. |
| `--yes` | Accept every suggested selection, version and notes text. |
| `--no-pr` | Write the release to the working tree without opening a pull request. |
| `--dry-run` | Report what would change without changing it. |
| `--json` | Print the result as a JSON document. |

A release whose `go.mod` files the guardrails reject fails with the code `guard`, and so does one
that gives a module a stable version while it requires a sibling's pre-release, the guardrail
`prerelease-dependency` of Go and TypeScript modules
([versioning](versioning.md#stable-versions-and-pre-releases)). A `--force` that
names a directory that is not a module of the workspace fails with the code `force`; one that
names no module at all, or also names a skipped module, fails with the code `usage`. A file the
release would write that is a symbolic link, or lies under a symlinked directory, fails with the code
`write`, and nothing is written, committed or pushed.

For each releasing Go module, whether distributed as `registry` or `assets`, it also runs `go mod tidy` with `GOWORK=off`, against a file proxy seeded
with the planned versions of the modules below it, so the `go.mod` and `go.sum` it writes are the ones
CI's `go mod tidy -diff` accepts. Tidy needs the `go` binary, also under `--dry-run`, and the network for the third-party
modules a module requires; it carries whatever third-party changes tidy makes into the release. When
tidy fails, a releasing module requires a module distributed as assets, which the go command
cannot resolve, or tidy adds a `go.sum` line for a version of a releasing module other than its
planned one, or for any module under a releasing module's path, which the checksum database does not check, the release stops with the code `tidy` and writes nothing and opens no pull request.
A nested module under a releasing module's path, for example a published sub-module the root module requires, has its new `go.sum` lines refused for the same reason; release that module as well, or commit the line, verified against the checksum database, to the base branch first.
A `GONOPROXY` or `GOPRIVATE` that matches a releasing module the go command resolves (a `registry`
one, not an `assets` one) is refused with the code `usage`, since
the go command would fetch that module from its repository instead of the planned version.
When `go.work` is tracked by git at HEAD, the release also adds `replace <module> <version> => ./<dir>` to it for each
releasing Go module distributed as `registry`, so the pull request builds against the planned versions; an untracked `go.work` is not
touched. The owners remove the lines once the versions are tagged.
Tidy keeps a private module cache, so the planned versions never enter yours; each release therefore downloads the third-party modules of the releasing modules once, into that fresh cache shared by all its units, and a tidy of a release that exceeds 20 minutes in all, not per module, stops the release with the code `tidy`.

A pre-release, or a stable version of an older line (one below a tagged stable version of its
module), is refused with the code `ship-contract`, before anything is written, in a
`--dry-run` too, while `toleo-ship.yml` names a scaffold contract below 3, or none
([moving to contract 3](ci.md#moving-a-ship-workflow-from-contract-2-to-3)). A repository without
that file is not refused.

## toleo exec

Runs the command after `--` in each selected module's directory, every module by default or those
`--planned`, `--changed` or `--module` select. Modules run level by level in dependency order, and
within a level by directory; `--parallel` runs a level's modules concurrently, at most `--jobs` at
once. Every output line is prefixed with the module's directory. A failing command stops the run,
after the other modules of its level under `--parallel`, and `exec` exits non-zero.

`--planned`, `--changed` and `--module` are mutually exclusive.

```sh
toleo exec -- go test ./...
toleo exec --changed --parallel --jobs 4 -- go vet ./...
toleo exec --module libs/foo,libs/bar -- go build ./...
toleo exec --planned --dry-run -- go mod tidy
```

| Flag | Meaning |
|---|---|
| `--planned` | Run only in the modules `.toleo/release.yaml` releases. |
| `--changed` | Run only in the modules that changed or cascade since their latest release. |
| `--module` | Run only in these modules: directories, separated by commas. |
| `--parallel` | Run the modules of one level concurrently. |
| `--jobs` | The most modules `--parallel` runs at once; `0` means `GOMAXPROCS`. |
| `--dry-run` | Report what would run without running it. |
| `--json` | Print the result as a JSON document. |

## toleo publish

The step after a release pull request merges. It tags every version the release plan at HEAD calls
for on the commit that merged the plan, which `--branch` must reach, in dependency order, and pushes
the tags to `origin` in one atomic push. Then it makes the GitHub Release of every planned tag
published: it creates the Release of a tag that has none, with the version's section of the
module's `CHANGELOG.md` as its notes, and publishes a draft one, so a draft is never duplicated.

A pre-release, or a stable version of an older line (one below a tagged stable version of its
module), that has no tag yet is refused with the code `ship-contract` while `toleo-ship.yml`
names a scaffold contract below 3, or none: by a bare run, `--plan` and `--assets`. `--plan` and
`--assets` also refuse such a version whose tag exists and whose Release is a draft or missing,
since they hand it to the ship stage. The refusal holds with `--dry-run` too, comes before anything
is tagged, staged or uploaded, and under `--module` counts only that module. The file is read at
HEAD, not at the release commit, so a later commit that brings it up to date lets the pipeline run
again. `--finalize`, `--verify-only` and `--cleanup` are never refused this way, nor is a repository
without that file.

A module whose tree moved since it was planned, or whose manifest breaks a guardrail
(`prerelease-dependency` among them), refuses the
whole release and nothing is tagged. A tag that cannot be created or pushed deletes the tags the run
created, so nothing reaches `origin`. A failure after the push leaves tags without published
Releases, which the next run finishes.

A module that sets `float_major` then has its floating major tag moved to the release commit
([versioning](versioning.md#floating-major-tags)).

With `--verify`, it then proves that every version the run released is what consumers get, for each
module whose distribution is `registry`. A Go module resolves from its origin, retried until
`--timeout`, with `go.sum` hashes equal to those computed from its release commit (its directory and the root
`LICENSE`, zipped as the go command does), and to the lines its release commit records in its
workspace dependents; a module with no dependent is checked against the release commit alone. A mismatch is not
retried. A TypeScript package is looked up on its registry, the `publishConfig.registry` of its
`package.json` or else `https://registry.npmjs.org`, retried until `--timeout`; it passes when the
registry serves the version and, if the registry records a `gitHead` for it, `gitHead` is the release
commit. `NPM_TOKEN`, when set, is sent as a bearer token to the one registry `NPM_REGISTRY` names, else npmjs.org, over `https` or to a loopback host only, and a registry that
answers 401 or 403 fails the verification at once. Nothing is installed or built for a TypeScript
package. `--build` also builds every released dependent with a
clean module cache; it builds the working tree, so it refuses a tag whose commit is not HEAD.
`--verify-only` publishes nothing and verifies the versions `--tags` names. A dry run releases
nothing, so it verifies nothing.

### Publishing in phases

A repository that builds artifacts for its releases publishes in phases, so the artifacts are built
before the tag exists and attached before the Release is public:

1. `--plan` changes nothing. It lists the **pending** versions, whose tag does not exist, and the
   **unfinished** ones, whose tag exists and whose Release is a draft or missing, each with its
   release commit: the commit that merged the plan, which is not necessarily HEAD. A build checks
   out that commit.
2. `--assets <dir>` tags and pushes the pending versions, as a bare run does, then gives every
   pending and unfinished tag a draft Release, with the changelog section as its notes, reusing a
   draft that exists, and attaches the files of its directory. It publishes no Release and moves no
   floating tag.
3. `--finalize` publishes the Release of every unfinished tag, or only of the tags `--tags` names,
   creating it published when a tag has none, then moves the floating tags of the releases it
   published and, with `--verify`, verifies them. Running it again does nothing.

The directory `--assets` reads holds one directory per tag, at the tag's name, holding that tag's
files and nothing else:

```text
dist/
  libs/foo/v1.2.3/
    foo_linux_amd64.tar.gz
    checksums.txt
  v0.4.0/
    checksums.txt
```

A file whose name the draft already has an asset under replaces that asset, so a re-run attaches
the rebuilt files. A tag without a directory has nothing to attach. A directory for any other tag,
such as one whose Release is published already, a subdirectory or anything but a regular file in a
tag's directory, or a file outside one, refuses the run with the code `assets` before anything is
tagged. A missing directory is a usage error while anything is pending or unfinished. A Release
that is published already is never changed. `--plan`, `--assets`, `--finalize` and `--verify-only`
exclude each other, and `--verify` goes with a bare run or `--finalize`.

`--module <dir>` narrows `--assets` or `--finalize` to the planned release of the module in that
directory, so a pipeline publishes one module at a time. It tags and pushes only that module's tag,
and finalizes and verifies only that module. It refuses with the code `requirement-untagged`, in a
`--dry-run` too, while a module the plan releases and the module requires, directly or through
others, has no tag; the message names each such tag. A module the plan does not release is a
successful run with nothing to do, and a directory that is no module of the workspace is a usage
error. `--module` goes with `--assets` or `--finalize` only, and excludes `--tags`. Without it, a
run is unchanged.

### Cleaning up go.work

`--cleanup` removes the versioned `go.work` replaces that a release added for planned versions
whose tags now exist ([release](#toleo-release)). It reads the `go.work` tracked at the tip of
`--branch` on `origin`, and drops the `replace <module> <version> => ./<dir>` lines of the planned
versions whose tag exists, keeping those of versions not yet tagged. Tags are read from the local
repository, so fetch them first. It resets the branch `toleo/cleanup` to that tip, commits the
removal there, force-pushes it, and opens the one pull request from it into `--branch` or updates
the open one. It squash-merges that pull request only when its diff is exactly those removals, in
`go.work` alone, and its head is the commit it pushed. Otherwise the pull request stays open and
the run exits non-zero with the code `cleanup`. A `go.work` that is not tracked, or has nothing to
remove, changes nothing: no branch is pushed and no pull request is opened. The working tree must
be clean, and the branch checked out before the run is checked out again after it. A detached
HEAD is refused with the code `cleanup`, since there is no branch to go back to.

`--cleanup` excludes `--plan`, `--assets`, `--finalize`, `--verify-only`, `--verify`, `--module`
and `--tags`. With `--dry-run` it records the branch, commit, push, pull request and merge instead
of making them.

Merging the cleanup pull request moves the base branch, which makes an open release pull request
stale. The next `toleo release` resets the release branch from the base, so the release pull
request is rebuilt rather than merged out of date.

```sh
toleo publish
toleo publish --dry-run --json
toleo publish --verify --build --timeout 10m
toleo publish --verify-only --tags libs/foo/v1.2.3,libs/bar/v0.4.0
toleo publish --plan --json
toleo publish --assets dist
toleo publish --finalize --verify
toleo publish --assets dist --module services/b
toleo publish --cleanup
```

| Flag | Meaning |
|---|---|
| `--branch` | The branch the release commit must be on. Default `main`. |
| `--plan` | Change nothing and list the pending versions and the tagged ones whose Release is a draft or missing. |
| `--assets` | Tag the pending versions and attach the files of `<dir>/<tag>/` to each pending or unfinished tag's draft Release, publishing none. |
| `--finalize` | Publish the Release of every tag whose Release is a draft or missing, or of `--tags`, then move the floating tags. |
| `--module` | With `--assets` or `--finalize`, publish only the planned release of the module in this directory, once the planned releases it requires are tagged. |
| `--cleanup` | Remove the versioned `go.work` replaces of planned versions whose tag exists, through a pull request from `toleo/cleanup` that is squash-merged when its diff is exactly those removals. |
| `--verify` | Verify that every version this run released is on its registry and matches its release: the hashes computed from the release commit for a Go module, the commit of a TypeScript package. |
| `--build` | When verifying, also build every released dependent with a clean module cache. Needs HEAD checked out at the release commit of every tag. |
| `--verify-only` | Publish nothing and verify the versions of `--tags`. |
| `--tags` | The tags `--verify-only` verifies or `--finalize` publishes, separated by commas. |
| `--timeout` | How long verifying waits for the versions to resolve; no single download, registry request or `--build` build runs longer. Default `5m0s`. |
| `--dry-run` | Report the tags, releases, assets, floating tags and cleanup changes that would be made. |
| `--json` | Print the result as a JSON document. |

## toleo repo

Generates the release pipeline from `.toleo.yaml` and the workspace: a job chain of build, tag, ship
and announce for each module, behind one plan job. `repo sync` and `repo check` load the workspace
to render it, so a manifest that cannot be loaded is a `workspace` error and not drift, and a new
requirement between two modules is drift until `repo sync`. It renders five files:

| File | Kind | Owner |
|---|---|---|
| `.github/workflows/toleo.yml` | managed | toleo. It opens with `# Managed by toleo`; any difference from the rendering is drift, and `repo sync` rewrites it. |
| `.github/actions/toleo/action.yml` | managed | toleo, as `toleo.yml`. The local action that installs toleo. |
| `.github/workflows/toleo-build.yml` | scaffold | The repository. toleo creates it once, as a stage that builds nothing, and never compares, rewrites or deletes it. |
| `.github/workflows/toleo-ship.yml` | scaffold | The repository, as `toleo-build.yml`. |
| `.github/workflows/toleo-validate.yml` | scaffold | The repository, as `toleo-build.yml`. A stage that validates nothing until it is filled in. |

Each scaffold carries a `# toleo-scaffold-contract: 3` line naming the version of the contract
between `toleo.yml` and the scaffolds; 2 is accepted too.

`toleo.yml` runs on a pull request or a push to `pipeline.default_branch` that changes
`.toleo/release.yaml`, and on `workflow_dispatch`. Every job that installs toleo runs `toleo repo check` right after the install. Its `release-pr`
job runs `toleo check --release` on the release pull request, and its `validate` job then calls
`toleo-validate.yml` once. The `announce` job of a module whose language reports a toolchain, such as
`go`, sets it up first, at the version `toleo graph --json` reports. On the default branch `plan` reads the release plan, and each module the
plan lists runs `build`, `tag`, `ship` and `announce` in that order, each only after the one before
succeeds and after the same stage of every module it requires, directly or not. `build` gets no
secret and `ship` gets `secrets: inherit`; each holds `contents: read` plus what its
`pipeline.stages` entry adds. The optional repository secret `TOLEO_TOKEN` is the token of `plan`,
`tag` and `announce`. Never make `release-pr` a required check: the workflow does not start on an
ordinary pull request, so a required check would stay pending on it. A release a failed run left
unfinished is finished by running the workflow from the default branch with `workflow_dispatch`.

The repository comes from the CI platform (`GITHUB_REPOSITORY`), else from the URL of the `origin`
remote. When neither names one, both commands fail with the code `repository`. The install action
downloads the latest toleo release and verifies its signature and checksum before it runs it, except
in `pedromvgomes/toleo`, whose action builds toleo from the checked-out commit.

## toleo repo sync

Writes every pipeline file that is missing and rewrites a drifted managed file. A scaffold that
exists is never touched. Overwriting a drifted managed file is confirmed on the terminal, or with
`--yes` when standard input is not one; without either it fails with the code `confirm` and writes
nothing. A declined confirmation writes nothing and exits zero.

```sh
toleo repo sync
toleo repo sync --dry-run
toleo repo sync --yes --json
```

| Flag | Meaning |
|---|---|
| `--yes` | Overwrite a drifted managed file without asking. |
| `--dry-run` | Print each file that would be created or updated, write none, and exit zero. |
| `--json` | Print the result as a JSON document. |

## toleo repo check

Compares the pipeline files with what `.toleo.yaml` and the workspace render and lists each file as `ok`,
`drifted`, `missing` or `outdated`. A scaffold that exists is `ok` whatever it holds, bar its
`toleo-scaffold-contract` line: when that is missing or names any version other than 2 or 3, the
scaffold is `outdated`, and the message names it and the accepted versions. `repo sync` never rewrites a scaffold, so its owner updates it by hand. It exits non-zero,
with the code `drift`, when any file is not `ok`.

```sh
toleo repo check
toleo repo check --json
```

| Flag | Meaning |
|---|---|
| `--json` | Print the result as a JSON document. |

## toleo go

Groups the commands only Go modules have. A release itself runs through the commands every language
shares; these serve the steps around it that only Go needs. No other language has such a group: `toleo
generic` and `toleo typescript` are unknown commands.

## toleo go mirror

Groups the commands of a Go module served through a mirror, a repository holding the module at its
root that the module's import path points at. The mirror must hold, at each version, exactly the
files whose hashes toleo recorded for the release.

## toleo go mirror export

Writes the files of a module's planned release into a directory, for the mirror to commit. They are
the files of the module zip toleo hashed for the release in `.toleo/release.yaml`: the module
directory at the release commit, the last commit that touched the plan, under the go command's zip
rules, plus the repository root's `LICENSE` when the directory has none. The files are read through
`git archive`, never from the working tree, and their modes are not carried. It refuses when the
directory's tree at the release commit is not the one the plan recorded, or when `.gitattributes`
makes the archived `go.mod` differ from the one git stores. A module the plan does not release
writes nothing. `--commit` names the release commit instead, which a ship step retried after a later
release merged needs, since the plan at `HEAD` is then the later release's. The commit must be a
release commit, the last one that touched the plan, else the `plan` error: a later commit can change
the root `LICENSE` or `.gitattributes`, which the module's hashes depend on. A plan at that commit
that does not release the module is also the `plan` error. The `commit` of the JSON data is then the
full revision.

```sh
toleo go mirror export --module libs/foo --out ../foo-mirror
toleo go mirror export --module libs/foo --out ../foo-mirror --dry-run
```

| Flag | Meaning |
|---|---|
| `--module` | The directory of the Go module to export, relative to the repository root. |
| `--out` | The empty directory to write the module's files to, created when it does not exist. |
| `--commit` | The release commit to export from, instead of the last commit that touched the plan; it must be one. |
| `--dry-run` | Write nothing and report the hashes. |
| `--json` | Print the result as a JSON document. |

## toleo version

Prints the version and build information.

```sh
toleo version
toleo version --json
```

| Flag | Meaning |
|---|---|
| `--json` | Print the build information as JSON. |

## toleo update

Updates toleo by replacing the running executable with a release. A release is installed only
after its `checksums.txt` verifies against the minisign key the binary embeds. Without flags,
toleo is updated to its latest release after a confirmation. A release below the highest version
applied or running is refused unless `--allow-downgrade` is given; `--to` alone does not lift that.
A development build and an install an external manager owns, such as Homebrew or Nix, are not
updated.

Releases come in three channels, each receiving everything the ones before it do: `stable`, then
`beta`, then `edge`.

With `--check`, nothing is installed: the result is printed on standard output, and the exit code is
`10` when a newer release exists and `0` when toleo is up to date.

```sh
toleo update
toleo update --check
toleo update --to v1.2.3 --yes
toleo update --channel beta
```

| Flag | Meaning |
|---|---|
| `--check` | Report whether a newer release exists, without installing it. |
| `--to` | Install this release version, such as `v1.2.3`, instead of the latest. |
| `--channel` | Follow this release channel for this run: `stable`, `beta` or `edge`. |
| `--allow-downgrade` | Install a release below the highest version applied or running. |
| `-y`, `--yes` | Update without asking for confirmation. |

## toleo completion

Writes the completion script of a shell to standard output. The install script runs it for the
shell it finds and saves the result where that shell loads completions from. Each shell has its own
subcommand, and `toleo completion <shell> --help` describes how to load the script by hand. None
needs a configuration or a repository.

## toleo completion bash

Writes the bash completion script.

```sh
source <(toleo completion bash)
```

| Flag | Meaning |
|---|---|
| `--no-descriptions` | Leave the descriptions out of the completions. |

## toleo completion zsh

Writes the zsh completion script.

```sh
source <(toleo completion zsh)
```

| Flag | Meaning |
|---|---|
| `--no-descriptions` | Leave the descriptions out of the completions. |

## toleo completion fish

Writes the fish completion script.

```sh
toleo completion fish | source
```

| Flag | Meaning |
|---|---|
| `--no-descriptions` | Leave the descriptions out of the completions. |

## toleo completion powershell

Writes the PowerShell completion script.

```sh
toleo completion powershell | Out-String | Invoke-Expression
```

| Flag | Meaning |
|---|---|
| `--no-descriptions` | Leave the descriptions out of the completions. |
