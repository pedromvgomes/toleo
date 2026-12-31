# Configuration: `.toleo.yaml`

toleo reads one file, `.toleo.yaml`, at the repository root. `toleo init` writes it, listing
every Go module and every package of the repository's npm, pnpm or yarn workspace, when the repository
has none, and never rewrites it afterwards.

Every problem in the file is reported at once, each as `file:line: key: message`, where the key is
the dotted path of the offending entry such as `modules[1].tag_prefix`. The schema is defined by
[ADR 0003](adr/0003-toleo-yaml-schema-v1.md).

## A complete file

```yaml
version: 1
defaults:
  bump_on: all
  initial_version: v0.1.0
release:
  branch: toleo/release
pipeline:
  default_branch: main
  stages:
    build:
      permissions: {}
    ship:
      permissions: {}
exclude:
  - examples/demo
modules:
  - path: libs/foo
    tag_prefix: libs/foo
    bump_on: [libs/bar]
    initial_version: v0.1.0
    bootstrap_sha: 0123abcd
    float_major: true
    latest: true
    language: go
    distribution: registry
  - path: libs/bar
    language: go
```

## Rules for the whole file

- The file is a YAML mapping. Only the keys below are accepted: an unknown key and a repeated key
  are errors.
- `version` is the only required key.
- A key that holds text must hold a string: a null value is an error, so an empty string is
  written `""`.
- A path is slash-separated and relative to the repository root, with no `..`, no empty element and
  no trailing slash. `.` is the root itself.
- A version is valid semver with a leading `v`, such as `v0.1.0` or `v1.2.3-rc.1`.

## Top-level keys

| Key | Type | Default | Meaning |
|---|---|---|---|
| `version` | integer | none, required | The schema version. Must be `1`. |
| `defaults` | mapping | `bump_on` unset, `initial_version: v0.1.0` | Values a module takes when it sets none. |
| `release` | mapping | `branch: toleo/release` | Settings of the release pull request. |
| `pipeline` | mapping | the defaults of [`pipeline`](#pipeline) | Settings of the generated CI workflow. |
| `exclude` | list of paths | empty | Directories whose `go.mod` files are not workspace modules. |
| `modules` | list of mappings | empty | The workspace modules. |

### `version`

```yaml
version: 1
```

Required, and an integer equal to `1`. toleo refuses a file whose version it does not know.

### `defaults`

| Key | Type | Default | Meaning |
|---|---|---|---|
| `defaults.bump_on` | `all` or list of module paths | unset: a module bumps only on its own changes | The `bump_on` of every module that does not set its own. |
| `defaults.initial_version` | semver string | `v0.1.0` | The first version suggested for a module that has no release. |

```yaml
defaults:
  bump_on: all
  initial_version: v0.2.0
```

### `release`

| Key | Type | Default | Meaning |
|---|---|---|---|
| `release.branch` | string | `toleo/release` | The branch the release pull request is made from. |

```yaml
release:
  branch: release/next
```

`toleo check` runs the release-branch checks when this branch is checked out.

### `pipeline`

Optional, and additive at `version: 1`: a file without it takes every default below.

| Key | Type | Default | Meaning |
|---|---|---|---|
| `pipeline.default_branch` | non-empty string | `main` | The branch whose pushes publish releases. |
| `pipeline.stages.build.permissions` | mapping of permission to `read` or `write` | empty | GitHub permissions the build stage holds beyond `contents: read`. |
| `pipeline.stages.ship.permissions` | mapping of permission to `read` or `write` | empty | GitHub permissions the ship stage holds beyond `contents: read`. |
| `pipeline.bot` | mapping | unset | The GitHub App the cleanup job runs as. When set, the generated workflow gains a final cleanup job that runs `toleo publish --cleanup` as that app. |
| `pipeline.bot.environment` | non-empty string | required with `bot` | The GitHub environment that holds the app's credentials. |
| `pipeline.bot.id_variable` | non-empty string | required with `bot` | The variable holding the app's client id. Its name must be a plain identifier, or rendering fails. |
| `pipeline.bot.key_secret` | non-empty string | required with `bot` | The secret holding the app's private key. Its name must be a plain identifier, or rendering fails. |

```yaml
pipeline:
  default_branch: trunk
  stages:
    build:
      permissions:
        packages: read
    ship:
      permissions:
        id-token: write
```

`pipeline` has no key for the toolchain, the build command or the test command, and none for where
toleo comes from: the build and ship stages are the repository's own workflows and hold the commands,
and the pipeline installs the toleo release that verifies, or builds toleo from source in toleo's own
repository. An unknown key, `source`, `go_version`, `build_command` and `test_command` included, is
an error.

Only the stages `build` and `ship` exist. A permission name is one of the GitHub Actions
`permissions` keys: `actions`, `attestations`, `checks`, `contents`, `deployments`, `discussions`,
`id-token`, `issues`, `models`, `packages`, `pages`, `pull-requests`, `repository-projects`,
`security-events` and `statuses`.

Permissions are additive only. Every stage holds `contents: read` as its baseline, and the listed
permissions are added to it, so a stage can raise a permission but never narrow the baseline:
`none` is not a value. The build stage is credential-free, so none of its permissions may be
`write`.

### `exclude`

A list of paths. A `go.mod` in an excluded directory, or anywhere beneath it, is ignored when
toleo looks for modules ([ADR 0004](adr/0004-discovery-explicit-list.md)).

```yaml
exclude:
  - examples/demo
  - testdata
```

Validation: each entry is a valid path, and no entry may cover a module listed in `modules`
(`excludes the listed module "..."`). `.` covers every module, so it is an error whenever any module is listed.

### `modules`

A list of mappings, one per module. Modules are an explicit list: a `go.mod` that is not listed is
not released, and `toleo check` reports it.

## Module keys

| Key | Type | Default | Meaning |
|---|---|---|---|
| `path` | path | none, required | The module's directory. |
| `language` | string | none, required | The module's language: `go`, `generic` or `typescript`. |
| `distribution` | string | the language's default | How the module's releases reach their consumers: `registry` or `assets` for `go`, `tag` or `assets` for `generic`, `registry`, `tag` or `assets` for `typescript`. |
| `tag_prefix` | string | `path` | What precedes the version in the module's tag names. |
| `bump_on` | `all` or list of module paths | `defaults.bump_on` | Dependencies whose release forces a patch release of this module. |
| `initial_version` | semver string | `defaults.initial_version` | The first version suggested for the module. |
| `bootstrap_sha` | hexadecimal commit id | unset | Where the history of an untagged module starts. |
| `float_major` | boolean | `false` | Keep a floating major tag current. |
| `latest` | boolean | `true` | Whether the module's GitHub Releases may be marked "Latest". |

### `path`

Required. The module's directory, for example `libs/foo`, or `.` for a module at the repository
root. Paths must be unique across `modules`.

### `tag_prefix`

```yaml
modules:
  - path: libs/foo               # tags: libs/foo/v1.2.3
  - path: source/toleo
    tag_prefix: ""               # tags: v1.2.3
```

The prefix of the module's tag names: the tag is the prefix followed by `v1.2.3`. It defaults to the
module's `path`, and to the empty prefix for the module at `.`. A trailing slash is optional, so
`libs/foo` and `libs/foo/` are the same prefix. An empty string means bare `vX.Y.Z` tags, which Go
requires for a module at the repository root. Prefixes must be unique across `modules`; a
duplicate is an error.

### `bump_on`

```yaml
modules:
  - path: libs/app
    bump_on: [libs/core, libs/util]
  - path: libs/cli
    bump_on: all
```

Either the string `all` or a list of module paths ([ADR 0005](adr/0005-dependents-policy.md)).
A release of any listed dependency gives this module an automatic patch bump, and `all` does the
same for every workspace dependency. Without `bump_on` a module bumps only on its own changes.
Requires are rewritten to the planned versions whatever `bump_on` says.

Validation: each listed path must be a module in `modules`, and each must be a direct `require` of
the module's `go.mod`. An entry that is not a `go.mod` edge fails `toleo check` (check id
`bump-on-edge`) and `toleo graph`.

### `initial_version`

A semver string. The first version suggested for a module with no tags. See
[versioning](versioning.md#first-releases).

### `bootstrap_sha`

```yaml
modules:
  - path: libs/moved
    bootstrap_sha: 9fceb02d0ae598e95dc970b74767f19372d61af8
```

A hexadecimal commit id, full or abbreviated. The history of an untagged module starts there
instead of at the commit that added its `go.mod`. Use it for a module that was moved or imported
with history, so it does not inherit unrelated commits. Any other value is an error.

### `float_major`

A boolean, `false` unless set. When `true`, `toleo publish` moves a floating major tag
`<prefix>vN` (`vN` for an empty prefix) to each release of the module from `v1.0.0` on. See
[versioning](versioning.md#floating-major-tags).

### `latest`

A boolean, `true` unless set. `toleo publish` reads it at the release commit, so setting it later
does not affect a release already merged but not yet published. When `false`, `toleo publish` never
asks GitHub to mark a Release of the module "Latest". See [versioning](versioning.md#latest).

### `language`

Required. The language of the module's ecosystem: `go`, `generic` or `typescript`. Any other value
is an error.

A `generic` module is a folder with no manifest, versioned by its tags alone. Its name is its
directory, it requires nothing, so no other module has it as a dependency and `bump_on` cannot name
it, and every major is admitted, so a `v2.0.0` tag is its latest version and no release migrates it.
It is shown in `toleo status` and `toleo graph`, released with a changelog and a plan entry, tagged
and given a GitHub Release like any module, and no language stage runs for it: nothing is pinned,
sealed, resolved, verified or checked, and `go.work` leaves it out. The history of an untagged
generic module starts at the first commit under its directory.

A `typescript` module is a package of an npm, pnpm or yarn workspace (yarn v1 or berry), and its
`path` is the package's directory:

- It is read from its `package.json`. `name` is required and is what its siblings require it by;
  `version` is informational. Its requirements are the entries of `dependencies`,
  `devDependencies`, `peerDependencies` and `optionalDependencies` that name another package of the
  workspace. A requirement is exact only when its specifier is a bare version such as `1.3.0`,
  which `toleo verify` resolves against the tag `v1.3.0`; a range such as `^1.2.0`, `workspace:^`,
  `file:`, `link:` and `*` are edges of the graph but resolve against no tag. Every major is
  admitted, so a package never migrates.
- Its workspace root is the nearest directory above it, itself included, whose `package.json` has a
  `workspaces` key or that holds a `pnpm-workspace.yaml`. The lockfile at the root names the
  manager: `package-lock.json` is npm, `pnpm-lock.yaml` is pnpm, and `yarn.lock` is yarn, v1 or
  berry by its header. A workspace with no lockfile, with more than one, or with one of another
  manager (`bun.lock`, `npm-shrinkwrap.json`) is an error that names the files.
- A release stamps each released package's `version`, moves the specifier of each requirement on
  another released package to its planned version keeping its form (`^1.2.0` and `workspace:^1.2.0`
  become `^1.3.0` and `workspace:^1.3.0`, an exact version stays exact), extends a range that
  excludes that version (see [how the range changes](versioning.md#how-the-range-changes)), and
  edits the lockfile so that `npm ci`, `pnpm install --frozen-lockfile` and
  `yarn install --immutable` accept the tree. Only the entries of workspace packages change,
  and an npm or yarn lockfile loses the registry copy of a sibling that a moved requirement
  resolved to; a yarn berry one also loses what only that copy needed, and a yarn one keeps a copy
  that another package needs. An installed package that the release leaves on a version it excludes
  [is reported](versioning.md#installed-packages-that-exclude-the-new-version) in an npm workspace,
  and makes yarn berry refuse the lockfile.
  No package manager runs: the lockfile is edited, never regenerated. `lerna.json` is
  ignored, so a lerna repository works when lerna runs on one of the three managers with its own
  versioning off.
- A requirement on a package of another workspace is a requirement on a published package, even when
  both packages are in the repository: it is no edge of the graph, and a release leaves its specifier
  and lockfile entry alone, because the registry does not hold the new version yet. Move it once the
  new version is published, as for any other dependency.
- `toleo init` lists the packages that the root's `workspaces` (or `pnpm-workspace.yaml`
  `packages`) globs match.

### `distribution`

```yaml
modules:
  - path: libs/foo
    language: go                 # distribution: registry
  - path: source/toleo
    language: go
    distribution: assets
```

How the module's releases reach their consumers, from the values its language supports
([ADR 0025](adr/0025-a-go-module-distributed-as-assets-is-not-resolved-by-the-go-command.md)). It
defaults to the language's default; a pair the language does not support is an error that names the
supported ones, such as `go: registry, assets`.

| Language | Default | Supported |
|---|---|---|
| `go` | `registry` | `registry`, `assets` |
| `generic` | `tag` | `tag`, `assets` |
| `typescript` | `registry`, or `tag` when `package.json` says `"private": true` | `registry`, `tag`, `assets` |

`tag` publishes nothing beyond the tag and its GitHub Release; `assets` also attaches built files
to the Release. `registry` is a Go module the go command resolves, from the proxy or through a
mirror that serves it: its released versions resolve from the network, so its dependents carry
`go.sum` lines for it, the seeded proxy serves it and `publish --verify` resolves it. `assets` is a
Go module the go command does not resolve, whatever mirror it is behind: nothing that needs its
released versions to resolve from the network is done for it, so there are no `go.sum` lines in its
dependents, no seeded proxy entry and no network verification, and a require of it is never bumped.
An `assets` Go module is itself tidied when it releases: `go mod tidy` runs with `GOWORK=off` over
its committed files only, so its own dependencies must resolve through the environment's `GOPROXY`
and credentials, except the planned versions of the `registry` modules releasing below it. A
releasing Go module, `assets` or `registry`, that requires an `assets` module is refused with the
code `tidy`. A resolvable Go module declared `assets` loses its `go.sum` lines and verification.

A `typescript` package takes its default from its manifest: `tag` when `private` is `true`, since a
private package is never published, and `registry` otherwise. Declaring `registry` for a private
package is an error.

### A Go module behind a mirror

A mirror is a repository that holds one module at its root, which the module's import path points
at. Its contract with the monorepo:

- At each version the mirror holds exactly the files `toleo go mirror export` writes, which are the
  files of the module zip toleo hashed for the release. Anything else in a mirror's tree makes the
  go command's hashes differ from the `go.sum` lines toleo recorded.
- The module's directory is exported at the release commit, plus the repository root's `LICENSE`
  when the directory has no `LICENSE` of its own.
- The bytes are reproduced without the monorepo's `.gitattributes`, since the mirror does not have
  it. A `go.mod` that the attributes convert (for instance a line-ending or filter attribute) is
  refused with `drift`, because the mirror would hold other bytes than the ones hashed.
- File modes are not carried: the go command's zip does not record them.

See [`toleo go mirror export`](commands.md#toleo-go-mirror-export).

## Errors

A problem is reported with the line it is on. Examples of messages:

| Message | Cause |
|---|---|
| `version: is required` | The `version` key is missing. |
| `version: must be 1` | An unknown schema version. |
| `modules[0].path: is required` | A module entry without a path. |
| `modules[0].language: is required` | A module entry without a language. |
| `modules[0].language: unknown language "cobol": use one of generic, go, typescript` | A language toleo does not support. |
| `modules[0].distribution: "tag" is not supported for go; supported: go: registry, assets` | A distribution the language does not support. |
| `modules[1].path: duplicates modules[0].path` | The same path listed twice. |
| `modules[1].tag_prefix: duplicates modules[0].tag_prefix "libs/"` | Two modules share a prefix. |
| `modules[0].bump_on[0]: "x" is not a listed module` | `bump_on` names an unlisted module. |
| `exclude[0]: excludes the listed module "x"` | An exclusion covers a module. |
| `modules[0].float_major: must be true or false` | A value of the wrong type. |
| `modules[0].latest: must be true or false` | A value of the wrong type. |
| `modules[0].bootstrap_sha: must be a hexadecimal commit id, not "main"` | A branch name instead of a commit. |
| `defaults.initial_version: invalid semver "1.0"` | A version without the leading `v`. |
| `pipeline.source: unknown key` | A key the pipeline no longer reads: `source`, `go_version`, `build_command` and `test_command` are removed. |
| `pipeline.stages.deploy: unknown key` | A stage other than `build` and `ship`. |
| `pipeline.stages.ship.permissions.contents-write: unknown key` | Not a GitHub permission name. |
| `pipeline.stages.ship.permissions.contents: must be "read" or "write", not "none": ...` | A permission value that would narrow the baseline. |
| `pipeline.stages.build.permissions.contents: the stage is credential-free and may not write` | A write permission on the build stage. |
| `pipeline.default_branch: must not be empty` | An empty branch. |
| `pipeline.bot.key_secret: is required` | A `bot` that lacks `environment`, `id_variable` or `key_secret`; each must also be non-empty. |
