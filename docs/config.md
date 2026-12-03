# Configuration: `.toleomoja.yaml`

toleomoja reads one file, `.toleomoja.yaml`, at the repository root. `toleomoja init` writes it, listing
every Go module of the repository, when the repository has none, and never rewrites it afterwards.

Every problem in the file is reported at once, each as `file:line: key: message`, where the key is
the dotted path of the offending entry such as `modules[1].tag_prefix`. The schema is defined by
[ADR 0003](adr/0003-toleomoja-yaml-schema-v1.md).

## A complete file

```yaml
version: 1
defaults:
  bump_on: all
  initial_version: v0.1.0
release:
  branch: toleomoja/release
pipeline:
  source: release
  default_branch: main
  go_version: ""
  build_command: go build ./...
  test_command: go test ./...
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
    fetchable: true
  - path: libs/bar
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
| `release` | mapping | `branch: toleomoja/release` | Settings of the release pull request. |
| `pipeline` | mapping | the defaults of [`pipeline`](#pipeline) | Settings of the generated CI workflow. |
| `exclude` | list of paths | empty | Directories whose `go.mod` files are not workspace modules. |
| `modules` | list of mappings | empty | The workspace modules. |

### `version`

```yaml
version: 1
```

Required, and an integer equal to `1`. toleomoja refuses a file whose version it does not know.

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
| `release.branch` | string | `toleomoja/release` | The branch the release pull request is made from. |

```yaml
release:
  branch: release/next
```

`toleomoja check` runs the release-branch checks when this branch is checked out.

### `pipeline`

Optional, and additive at `version: 1`: a file without it takes every default below.

| Key | Type | Default | Meaning |
|---|---|---|---|
| `pipeline.source` | `release` or `local` | `release` | Where the generated workflow takes toleomoja from. `local` calls this repository's own reusable workflows and builds toleomoja from source. |
| `pipeline.default_branch` | non-empty string | `main` | The branch whose pushes publish releases. |
| `pipeline.go_version` | string | `""`: the highest `go` directive among the workspace modules | The Go version the workflow sets up. |
| `pipeline.build_command` | non-empty string | `go build ./...` | Builds a module, run in its directory. |
| `pipeline.test_command` | non-empty string | `go test ./...` | Tests a module, run in its directory. |
| `pipeline.stages.build.permissions` | mapping of permission to `read` or `write` | empty | GitHub permissions the build stage holds beyond `contents: read`. |
| `pipeline.stages.ship.permissions` | mapping of permission to `read` or `write` | empty | GitHub permissions the ship stage holds beyond `contents: read`. |

```yaml
pipeline:
  source: local
  default_branch: trunk
  go_version: "1.24"
  build_command: go build -v ./...
  test_command: go test -race ./...
  stages:
    build:
      permissions:
        packages: read
    ship:
      permissions:
        id-token: write
```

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
toleomoja looks for modules ([ADR 0004](adr/0004-discovery-explicit-list.md)).

```yaml
exclude:
  - examples/demo
  - testdata
```

Validation: each entry is a valid path, and no entry may cover a module listed in `modules`
(`excludes the listed module "..."`). `.` covers every module, so it is an error whenever any module is listed.

### `modules`

A list of mappings, one per module. Modules are an explicit list: a `go.mod` that is not listed is
not released, and `toleomoja check` reports it.

## Module keys

| Key | Type | Default | Meaning |
|---|---|---|---|
| `path` | path | none, required | The module's directory. |
| `tag_prefix` | string | `path` | What precedes the version in the module's tag names. |
| `bump_on` | `all` or list of module paths | `defaults.bump_on` | Dependencies whose release forces a patch release of this module. |
| `initial_version` | semver string | `defaults.initial_version` | The first version suggested for the module. |
| `bootstrap_sha` | hexadecimal commit id | unset | Where the history of an untagged module starts. |
| `float_major` | boolean | `false` | Keep a floating major tag current. |
| `fetchable` | boolean | `true` | Whether the go command can fetch the module from its origin. |

### `path`

Required. The module's directory, for example `libs/foo`, or `.` for a module at the repository
root. Paths must be unique across `modules`.

### `tag_prefix`

```yaml
modules:
  - path: libs/foo               # tags: libs/foo/v1.2.3
  - path: source/toleomoja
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
the module's `go.mod`. An entry that is not a `go.mod` edge fails `toleomoja check` (check id
`bump-on-edge`) and `toleomoja graph`.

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

A boolean, `false` unless set. When `true`, `toleomoja publish` moves a floating major tag
`<prefix>vN` (`vN` for an empty prefix) to each release of the module from `v1.0.0` on. See
[versioning](versioning.md#floating-major-tags).

### `fetchable`

A boolean, `true` unless set. Set it to `false` for a module the go command cannot fetch, such as a
module whose path is not its directory in the repository. Nothing that needs the module's released
versions to resolve from the network is done for it: no `go.sum` lines in its dependents, no seeded
proxy entry and no network verification, and its dependents' requires of it are left unbumped.

## Errors

A problem is reported with the line it is on. Examples of messages:

| Message | Cause |
|---|---|
| `version: is required` | The `version` key is missing. |
| `version: must be 1` | An unknown schema version. |
| `modules[0].path: is required` | A module entry without a path. |
| `modules[1].path: duplicates modules[0].path` | The same path listed twice. |
| `modules[1].tag_prefix: duplicates modules[0].tag_prefix "libs/"` | Two modules share a prefix. |
| `modules[0].bump_on[0]: "x" is not a listed module` | `bump_on` names an unlisted module. |
| `exclude[0]: excludes the listed module "x"` | An exclusion covers a module. |
| `modules[0].float_major: must be true or false` | A value of the wrong type. |
| `modules[0].bootstrap_sha: must be a hexadecimal commit id, not "main"` | A branch name instead of a commit. |
| `defaults.initial_version: invalid semver "1.0"` | A version without the leading `v`. |
| `pipeline.source: must be "release" or "local", not "remote"` | An unknown pipeline source. |
| `pipeline.stages.deploy: unknown key` | A stage other than `build` and `ship`. |
| `pipeline.stages.ship.permissions.contents-write: unknown key` | Not a GitHub permission name. |
| `pipeline.stages.ship.permissions.contents: must be "read" or "write", not "none": ...` | A permission value that would narrow the baseline. |
| `pipeline.stages.build.permissions.contents: the stage is credential-free and may not write` | A write permission on the build stage. |
| `pipeline.build_command: must not be empty` | An empty command or branch. |
