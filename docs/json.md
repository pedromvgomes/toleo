# JSON interface

Every command except `update` accepts `--json` and prints one JSON document on standard output
instead of text ([ADR 0016](adr/0016-machine-interfaces.md)). Scripts and agents read that document;
the text output is for people and is not a stable interface.

## The envelope

A successful command prints:

```json
{
  "schema": 10,
  "command": "graph",
  "data": {}
}
```

| Field | Type | Meaning |
|---|---|---|
| `schema` | integer | The version of the JSON interface. Currently `10`. |
| `command` | string | The command's name: `init`, `graph`, `status`, `check`, `verify`, `release`, `exec`, `publish`, `repo sync` or `repo check`. |
| `data` | object | The command's result, described per command below. |

A failed command prints an error envelope in place of `data` and exits non-zero:

```json
{
  "schema": 10,
  "command": "publish",
  "error": {
    "message": "tag libs/foo/v1.2.3 already exists on another commit",
    "code": "tag-conflict"
  }
}
```

| Field | Type | Meaning |
|---|---|---|
| `error.message` | string | For a person to read. Its wording is not stable. |
| `error.code` | string | Stable. A script branches on this. |

An error that carries no code of its own has the code `internal`.

Lists are empty arrays, never `null`, unless a field below says otherwise. A field marked
"absent" is omitted from the document rather than set to an empty value.

`--dry-run` reports go to standard error when `--json` is set, so standard output holds only the
envelope.

### Schema version policy

`schema` identifies the shape of the interface:

- Fields are added without a version bump. A consumer ignores fields it does not know.
- A field that lists a fixed set of values, such as `reason`, may gain a value without a version bump. A consumer handles a value it does not know.
- Removing a field, or changing its name, type or meaning, bumps `schema`. A consumer that checks
  `schema` knows the fields it reads are still there.

The stable error `code` values and the check and guardrail ids (`id` fields) are part of the
interface under the same rule.

## `toleo version --json`

`version` does not print the envelope. It prints the build information:

```json
{
  "schema": 1,
  "version": "v1.2.3",
  "commit": "39729bba26a2732f9977994109b81ea96b049972",
  "date": "2026-12-02T15:17:15Z",
  "go": "go1.27.4",
  "os": "darwin",
  "arch": "arm64",
  "dev": false
}
```

Its `schema` is the build-information document's own and is independent of the envelope's.

## `graph`

Error codes: `config`, `workspace`.

| Field | Type | Meaning |
|---|---|---|
| `modules` | list of module | Ordered by level, then directory. |
| `levels` | list of list of string | The directories at each level, in order. |

Each module:

| Field | Type | Meaning |
|---|---|---|
| `path` | string | The module's directory relative to the repository root. |
| `module` | string | The module path from its `go.mod`. |
| `go` | string | The `go` directive's value, absent when there is none. |
| `toolchain` | toolchain | The tool the module's release stages need installed, absent when they need none. |
| `tag_prefix` | string | What precedes the version in the module's tag names. |
| `language` | string | The module's language. |
| `distribution` | string | How the module's releases reach their consumers. |
| `level` | integer | The dependency level. Level 0 depends on no other workspace module. |
| `requires` | list of require | The direct workspace dependencies, ordered by directory. |

Each toolchain has `name` (string, such as `go`) and `version` (string, the version the module asks
for). A Go module with a `go` directive reports `go` at that version; a `typescript` or `generic`
module reports none.

Each require: `path` (string, the dependency's directory), `version` (string, the version the
`require` names) and `bump_on` (boolean, true when a release of the dependency forces a patch
release of the requiring module).

## `status`

Error codes: `config`, `workspace`, `git`.

| Field | Type | Meaning |
|---|---|---|
| `head` | string | The SHA the status is computed at. |
| `modules` | list of module | Ordered by directory. |

Each module:

| Field | Type | Meaning |
|---|---|---|
| `path` | string | The module's directory. |
| `module` | string | The module path from its `go.mod`. |
| `tag_prefix` | string | The tag prefix. |
| `language` | string | The module's language. |
| `distribution` | string | How the module's releases reach their consumers. |
| `current` | string | The latest released version, empty when there is none. |
| `stable` | string | The last stable version, empty when there is none. It differs from `current` when the module is on a beta. |
| `next` | string | The version a plain `toleo release` would give the module, empty when it does not release. For a module on a beta it is the version the beta is promoted to. |
| `next_beta` | string | The version `toleo release --beta` would give the module, empty when it would not release. |
| `promotes` | boolean | The module is on a beta, which a plain release makes stable. |
| `bump` | string | `none`, `patch`, `minor` or `major`. |
| `major_migration` | object or `null` | Set when `next` enters a major the module path does not carry: `from` (integer, the path's major, 1 without a suffix) and `to` (integer). |
| `level` | integer | The dependency level, `-1` when a dependency cycle leaves the workspace without levels. |
| `changed` | boolean | The module has commits of its own since its latest release. |
| `cascade` | boolean | A `bump_on` dependency's release forces a release. |
| `affected_by` | list of string | The changed modules the module reaches through requires. It names every changed one, whether or not it causes a `cascade`: a `cascade` that a promotion causes has the promoted module's name only when that module changed too. |
| `commits` | list of commit | The module's own commits since its latest release, newest first. |

Each commit: `sha`, `subject`, `type` (the Conventional Commit type, empty when the subject is not
conventional) and `breaking` (boolean).

## `check`

Error codes: `config`, `workspace`, `check`, `failed`.

| Field | Type | Meaning |
|---|---|---|
| `checks` | list of finding | The findings, in the order the checks ran. |
| `ok` | boolean | True when no finding is an error. |

Each finding:

| Field | Type | Meaning |
|---|---|---|
| `id` | string | The id of the check that reported it. |
| `severity` | string | `error`, `warning` or `info`. Only an error fails the run. |
| `module` | string | The module's directory, empty when the finding is about the workspace. |
| `message` | string | For a person to read. |

Check ids: `unlisted-module`, `bump-on-edge`, `go-directive-lower`, `go-directive-divergent`,
`release-guardrails`, `plan-invalid`, `changed-not-planned`, `tree-drift`, `pipeline-drift` and
`ship-contract`. A `ship-contract` finding is an error naming the planned pre-releases, and stable versions of an
older line, that have no
tag and the ship workflow that does not handle them; it is reported only on the release branch or
with `--release`. A
`pipeline-drift` finding is an error naming a pipeline file that is drifted or missing, with
`toleo repo sync` as the fix, or a scaffold that is outdated, with the contract version it must
name; it is reported only on the release branch or with `--release`. A finding of
`release-guardrails` is a release guardrail violation; the guardrail ids are `replace-directive`,
`local-path`, `pseudo-version`, `unreleased-dependency`, `stale-dependency`, `go-directive-lower`,
`major-path-mismatch`, `prerelease-dependency` (a module planned at a stable version
[requires a sibling's pre-release](versioning.md#stable-versions-and-pre-releases), Go or
TypeScript) and `workspace-unreadable` (the guardrails cannot read the workspace).

## `verify`

Error codes: `config`, `workspace`, `git`, `failed`.

| Field | Type | Meaning |
|---|---|---|
| `violations` | list of violation | Guardrail violations at HEAD, sorted by module. |
| `requires` | list of require | Every require of a workspace module on another. |
| `modules` | list of module | Ordered by directory. |
| `order` | list of list of string | The dependency levels a release would tag, leaving out levels with no changed, cascading or promoted module. |
| `ok` | boolean | True when there is no violation and every require is resolved. |

A violation has `id` (the guardrail id), `module` (the directory) and `detail`. A require has
`module` (the requiring directory), `requires` (the required directory), `version` and `resolved`
(true when the version exists as a tag of the required module). A module has `path`, `tag` (its
latest tag, empty when it has none) and `changed_since_tag` (true when its tree at HEAD differs from
its tree at `tag`; a module with no tag counts as changed).

## `init`

Error codes: `no-modules`, plus `usage` and `invalid-plan` for `--release`. The shape of `data`
depends on `mode`, which is its first field.

### Workspace files

`mode` is `apply`, `dry-run` or `check`.

| Field | Type | Meaning |
|---|---|---|
| `mode` | string | `apply`, `dry-run` or `check`. |
| `actions` | list of action | The files that change, in the order init writes them. Empty when every file is up to date. |
| `hint` | string | Advice about the agentic toolkit manifest. Absent when there is none. |

An action has `file` (relative to the repository root) and `change` (`create` or `update`).

### `--release`

`mode` is `release` or `release-dry-run`.

| Field | Type | Meaning |
|---|---|---|
| `mode` | string | `release` or `release-dry-run`. |
| `env` | object of string | The environment by variable: `GOWORK` always, and `GOFLAGS`, `GOPROXY` and `GONOSUMDB` when the plan has planned versions, plus `GONOPROXY` and an empty `GOPRIVATE` when the environment sets either. |
| `github_env` | string | The file the environment is appended to. Absent when `GITHUB_ENV` is unset. |
| `proxy_dir` | string | The module proxy directory. Absent when nothing is planned. |
| `proxy` | list of version | The planned versions the proxy serves, in plan order. |
| `go_work_ignored` | boolean | True when the repository has a `go.work`, which `GOWORK=off` leaves unused. |

Each proxied version has `module`, `version`, `dir` (the module's directory) and `files` (the
proxy's files for it, relative to the proxy directory).

## `release`

Error codes: `usage`, `guard`, `force` (`--force` names a module that is not in the workspace), `tidy` (`go mod tidy` failed in a releasing module, or the module requires one distributed as assets), `ship-contract` (a pre-release, or a stable version of an older line, while the ship workflow names a scaffold contract below 3 or none, or the workflow cannot be read).

| Field | Type | Meaning |
|---|---|---|
| `head` | string | The SHA the release is prepared at. |
| `dry_run` | boolean | True when nothing was written. |
| `releases` | list of release | Ordered by level, then directory. Empty when nothing releases. |
| `skipped` | list of skip | The modules that changed, that a `bump_on` dependency's release cascades to, or that are on a beta in a run without `--beta`, and that do not release, ordered by directory. |
| `unreleased_dependents` | list of dependent | The direct dependents of a forced module that do not release with it, so they still require the version it replaces. Empty when there are none. |
| `updated_ranges` | list of dependent | The requirements, of workspace packages that are not TypeScript modules and whose `package.json` git tracks, that exclude a released version: their ranges are updated and the packages are not released. Empty when there are none. |
| `unmet_requirements` | list of dependent | The requirements, of installed packages and local `file:` directories of an npm workspace, that held what they resolved to and that the release leaves on a [version they exclude](versioning.md#installed-packages-that-exclude-the-new-version). Empty when there are none. |
| `changes` | list of change | The files written, or that would be written in a dry run. |
| `base` | string | The branch the pull request merges into. Absent with `--no-pr`. |
| `branch` | string | The release branch. Absent with `--no-pr`. |
| `commit` | string | The release commit's message. Absent when nothing is committed. |
| `pull_request` | object | The release pull request. Absent with `--no-pr` or when nothing releases. |

Each release:

| Field | Type | Meaning |
|---|---|---|
| `path` | string | The module's directory. |
| `module` | string | The module path it publishes under: the new path of a migrated module. |
| `migrated_from` | string | The module path before a major migration. Absent for any other release. |
| `previous` | string | The latest released version, a beta included. |
| `version` | string | The version being released. |
| `level` | integer | The dependency level. |
| `tree` | string | The git tree hash of the module directory in the release commit. |
| `reason` | string | `changed`, `cascade`, `promotion` for a module released only to make its beta stable, `override` for a module released only because it was forced with `--force`, or for a module on a beta given another pre-release without changes, or `joined` for a module released only because a requirement of its excludes a sibling's new version. More values may appear without a `schema` bump. |
| `notes` | string | The release notes. |
| `joined` | list of dependent | The requirements that make the module [join the release](versioning.md#joining-a-release). Empty when there are none. |

A skip has `path` and `reason`. A dependent has `path` (its directory), `requires` (the directory
of the required module) and `version` (what it requires of it: the version of the forced module in
`unreleased_dependents`, and the specifier as the manifest writes it in `joined`, `updated_ranges` and
`unmet_requirements`, where it is empty for one that is not a version range, such as a URL, and `path`
is the package's place in the lockfile, such as `node_modules/foo`). A change has `file` and `diff`
(a unified diff, set in a dry run only, in which every URL is cut to its scheme and host, and a
percent-encoded one to its scheme, except in a `CHANGELOG.md`). The pull request has `action` (`create` or `update`), `number` and `url` (both absent in a
dry run that would open it), `title` and `body`.

## `exec`

Error codes: `usage`, `config`, `workspace`, `module`, `plan`, `git`, `failed`.

| Field | Type | Meaning |
|---|---|---|
| `results` | list of result | The modules that ran, ordered by level, then directory. Empty when none ran, as under `--dry-run`. |
| `ok` | boolean | True when every module that ran exited 0. |

Each result: `path` (the module's directory), `level`, `exit_code` (the command's exit status, or
`-1` when it could not be started or did not exit by itself) and `duration_ms` (integer).

## `publish`

Error codes: `plan`, `config`, `workspace`, `git`, `branch`, `drift`, `guard`, `tag-conflict`,
`notes`, `github`, `usage`, `assets` (an `--assets` directory that cannot be attached), `requirement-untagged` (a
`--module` run whose module requires a planned release that has no tag), `ship-contract` (a pending pre-release, or stable version of an older line, or under `--plan` and `--assets` an unfinished one, while the ship workflow at HEAD names a scaffold contract below 3 or none), `cleanup` (a `--cleanup` pull request left open unmerged, or a working tree that cannot be cleaned up), and for
verification `verify`, `unresolved`, `mismatch`, `build`.

| Field | Type | Meaning |
|---|---|---|
| `released` | list of release | The tags this run created, in level order. |
| `swept` | list of release | The tags that existed without a GitHub Release and got one this run, in level order: a draft under `--assets`, else a published one. |
| `published` | list of release | The tags whose draft GitHub Release this run published, in level order. |
| `drafts` | list of draft | The draft Releases `--assets` created or reused and the files it attached, in level order. Empty without `--assets`. |
| `floated` | list of float | The floating major tags this run moved to the release commit, or in a dry run would move. |
| `cleanup` | object | What `--cleanup` removed. Absent without `--cleanup`. |
| `verification` | object | What `--verify` found. Absent without `--verify` and in a dry run. |

Each release has `path`, `module`, `version`, `tag`, `level` and `release_url` (empty in a dry
run). Each draft has `tag`, `release_url` (empty in a dry run that would create it) and `assets`
(the names of the files attached). Each float has `tag` and `commit`. Every list is present, and
empty rather than null when it holds nothing.

`cleanup` has `branch` (`toleo/cleanup`, empty when nothing was removed), `pull_request` (`number` and
`url`, absent when nothing was removed; zero in a dry run that would open it), `removed` (the
replaces removed from `go.work`, each `<module> <version> => <dir>`, empty rather than null when
none) and `merged` (true once the pull request is merged, false in a dry run). When the pull request
is left open, the run fails with the code `cleanup` and the message names it.

`verification` has:

| Field | Type | Meaning |
|---|---|---|
| `verified` | list of verified | The versions in the order they were given. |
| `ok` | boolean | True when every version matches. |
| `error` | object | `message` and `code`: why the verification could not finish. Absent when it finished, matching or not. |

Each verified version has `tag`, `language` (the module's language, `go` or `typescript`) and
`matches`. What else it carries depends on the language:

| Language | Fields | `matches` is true when |
|---|---|---|
| `go` | `sum` (the hash of the module zip) and `gomod_sum` (the hash of the `go.mod`) | the hashes the go command downloads equal the ones computed from the release commit, and every `go.sum` line of the version in a workspace dependent at the release commit holds them; a module with no workspace dependent is checked against the release commit alone |
| `typescript` | `registry` (the registry that serves the version) and, when the registry records one, `git_head` (the commit it was built from) | the registry serves the version and records no `git_head` or the release commit; it has no `sum` or `gomod_sum` |

Only the modules whose distribution is `registry` are verified; a `tag` or `assets` module is not
listed.

With `--verify-only`, `data` is the `verification` object itself.

With `--plan`, `data` is what publishing has left to do:

| Field | Type | Meaning |
|---|---|---|
| `pending` | list of entry | The planned versions whose tag does not exist, in level order. |
| `unfinished` | list of entry | The planned versions whose tag exists and whose GitHub Release is a draft or missing, in level order. |

Each entry has `tag`, `module`, `path`, `version`, `level`, `commit`, `channel` and `latest`.
`commit` is the release commit: the commit that merged the plan, which the tag points to or is to
point to. `channel` is `stable`, or `beta` for a version with a pre-release suffix (`v1.2.0-rc.1`
is a beta). `latest` (boolean, always present) is true when the version is stable and no higher
stable version of the module, of any major, is among its tags and the plan's releases; floating
`vN` tags are not versions. Both lists are present and
empty, not null, when there is nothing to do. A token that cannot see draft Releases reads a draft
as missing, which is unfinished all the same.

## `go mirror export`

Error codes: `usage` (a missing flag, an `--out` that is not an empty directory, or a module that is
not a Go module of the workspace served from a registry, or sits at the root), `git`, `plan` (the
release plan is missing, does not parse or does not agree with the workspace at the release commit)
and `drift` (the module's tree at the release commit is not the one the plan hashed, or the archive
converts its `go.mod`).

| Field | Type | Meaning |
|---|---|---|
| `path` | string | The module directory, relative to the repository root. |
| `module` | string | The module path. |
| `version` | string | The planned version, empty when `released` is false. |
| `commit` | string | The release commit the files are read at. |
| `out` | string | The directory the files are written to. |
| `released` | boolean | True when the plan releases the module. When false, nothing is written and the hash fields are empty. |
| `dry_run` | boolean | True under `--dry-run`, when nothing was written. |
| `sum` | string | The `go.sum` line of the module zip, `<module> <version> h1:...`, empty when `released` is false. |
| `gomod_sum` | string | The `go.sum` line of its `go.mod`, `<module> <version>/go.mod h1:...`, empty when `released` is false. |

## `repo check`

Error codes: `config`, `workspace` (a manifest that cannot be loaded, or two modules whose paths give one job id), `repository` (neither the CI platform nor the `origin` remote names the repository), `drift` (a file is drifted, missing or outdated; `data` is printed first).

| Field | Type | Meaning |
|---|---|---|
| `compliant` | boolean | True when every file is `ok`. |
| `files` | list of file | Every pipeline file, sorted by path. |

Each file has `path` (relative to the repository root), `status` (`ok`, `drifted`, `missing` or
`outdated`) and `kind` (`managed` or `scaffold`). A scaffold is never `drifted`: it is `outdated`
when the `toleo-scaffold-contract` line it carries is missing or names any version other than 2
or 3, and `repo sync` never rewrites it.

## `repo sync`

Error codes: `config`, `workspace`, `repository`, `confirm` (a drifted managed file and neither a
terminal nor `--yes`).

| Field | Type | Meaning |
|---|---|---|
| `dry_run` | boolean | True under `--dry-run`, when nothing was written. |
| `files` | list of file | Every pipeline workflow, sorted by path, with its status before the sync, as in `repo check`. |
| `changes` | list of change | The files written, or in a dry run that would be. Empty when every file matches or the overwrite was declined. |
| `declined` | boolean | True when the overwrite of a drifted managed file was refused on the terminal, and nothing was written. |

Each change has `path` and `change` (`create` or `update`).
