# Versioning

Every module has its own version. toleo reads a module's commits, suggests the next version, and
lets the person releasing confirm or override it (`toleo release --bump`). A release is stable or a
[beta](#betas-and-promotion).

## Bump rules

toleo reads each commit as a [Conventional Commit](https://www.conventionalcommits.org). A module
takes the largest bump among its commits since its last stable version:

| Commit | Bump |
|---|---|
| breaking change (`!` after the type, or a `BREAKING CHANGE` footer) | major |
| `feat` | minor |
| `fix` | patch |
| any other commit, including one that is not a Conventional Commit | patch |

A commit that does not follow Conventional Commits still counts as a change and suggests a patch.
Only the header and the last paragraph of the body, where footers sit, are read; a squash commit's
bullet list is ignored.

### Below 1.0

For a module whose last stable version is below `v1.0.0` ([ADR 0007](adr/0007-versioning-below-1-0.md)):

| Commit | Suggested bump |
|---|---|
| breaking change (`!` or a `BREAKING CHANGE` footer) | minor |
| `feat` | minor |
| `fix` | patch |
| any other commit, including one that is not a Conventional Commit | patch |

toleo never suggests `v1.0.0`. A module reaches 1.0 only by an explicit override, for example
`toleo release --bump libs/foo=v1.0.0`. Any version greater than the current one is accepted as an
override; a version that is not valid semver, or not greater, is refused.

Below 1.0, a consumer can read a minor bump as "may break" and a patch bump as "should not".

### Latest

`toleo publish` asks GitHub to show a Release as "Latest" only when its version is stable and no
higher stable version of its module is tagged, across majors. A pre-release never is, and neither is
a patch of an older line, such as `v1.1.1` released after `v1.2.0`. It is worked out from the tags
each time a Release is published.

"Latest" on GitHub belongs to the whole repository, while this is decided per module. With several
modules, the last newest-stable release published holds the mark.

To keep one module's Release the repository's "Latest", set [`latest: false`](config.md#latest) on
every other module:

```yaml
modules:
  - path: cli
    language: go
  - path: libs/core
    language: go
    latest: false
```

It has three limits:

- The key is read at the release commit, so a release whose plan merged before the key was set can
  still take the mark when published. Move the mark by hand on GitHub then.
- A toleo release that does not know the key refuses a file that has it, so set it only once the
  repository runs a release with it.
- toleo only never asks for the mark. It removes none a Release already holds, and what GitHub shows
  when no other Release holds it is GitHub's choice.

## Betas and promotion

([ADR 0034](adr/0034-releases-have-a-channel-and-a-base.md).) `toleo release --beta` releases the
next beta of each module, and a plain `toleo release` makes it final:

| After | Command | Version |
|---|---|---|
| `v1.1.0` and a `feat` | `toleo release --beta` | `v1.2.0-beta.1` |
| a `fix` | `toleo release --beta` | `v1.2.0-beta.2` |
| a breaking change | `toleo release --beta` | `v2.0.0-beta.1` |
| | `toleo release` | `v2.0.0` |

A module is on a beta when its latest release has a pre-release suffix. It has two starting points,
which are the same for a module that is not:

- **Whether there is anything to release** depends on the commits since its latest release.
- **Which version** depends on every commit since its last stable version: that version moved by
  their largest bump, at least a patch, and never below the version the latest beta leads to, such
  as `v2.0.0` for a typed `v2.0.0-beta.1`. A module with no stable version leads to its
  [initial version](#first-releases), with the same floor: `v0.1.0-beta.1`, then `v0.1.0`.

A beta's own release commit, one that touches `.toleo/release.yaml` and carries one of the module's
pre-release tags, is not among the commits since the last stable version.

With `--beta`, the modules that release are those changed since their latest release, and the ones
cascading, joining, forced or moved by a [major migration](#major-migrations), each as a
pre-release. With no such module there is nothing to release.

A plain release also **promotes** every module on a beta, changed or not, with the reason
`promotion` when nothing else releases it. A promoted module counts as releasing, so its
[`bump_on`](#dependents-and-bump_on) dependents cascade. `--skip` or a deselection leaves a module
on its beta.

A pre-release counts only where its commit is in the history being released, so a release from
another `--base` branch neither promotes it nor builds on it. Its version stays taken, and the next
beta skips it: with `v1.2.0-beta.1` tagged on another branch, `--beta` after `v1.1.0` gives
`v1.2.0-beta.2`. A taken version that is typed, or a stable one that is suggested, is not skipped: at a
prompt it is asked again, and from flags it is refused with the code `version`, where
`--bump <module>=<version>` names a free one.

The notes of a beta list the commits since the latest release. Those of a stable version list
everything since the last stable one, and the beta sections stay in the `CHANGELOG.md`.

`--bump <module>=major|minor|patch` counts from the last stable version, with the same floor, and
gives the next beta under `--beta`: on `v1.2.0-beta.2` after `v1.1.0`, `patch` and `minor` lead to
`v1.2.0` and `major` to `v2.0.0`. A stable version typed for a `--beta` run is refused with the code
`usage`.

Betas are released from the default branch only: `--beta` with a `--base` naming another is refused
with the code `usage`, and so is `--beta --no-pr` while another branch is checked out. The release
pipeline also needs a
[ship workflow that handles channels](ci.md#moving-a-ship-workflow-from-contract-2-to-3). Betas and
stable releases share the release branch, so a run of one replaces the open pull request of the
other.

### Pre-releases and channels

A version with a pre-release suffix of any kind is on the `beta` channel, any other on the `stable`
channel, and `toleo publish` marks the GitHub Release of a beta as a pre-release. A pre-release is
never given a floating major tag.

A suffix other than `-beta.N`, such as `-rc.1`, is a beta too. When `-beta.1` would order below the
latest release, the next beta increments the existing suffix: `toleo release --beta` after
`v1.2.0-rc.1` gives `v1.2.0-rc.2`. A module whose latest tag is `v1.3.0-rc.1`, after `v1.2.0`, is
on a beta: a plain release promotes it to `v1.3.0` without new commits, and a new `feat` leads to
`v1.3.0`, not `v1.4.0`.

## What counts for a module

([ADR 0011](adr/0011-squash-merge-attribution.md).) In a squash-merging repository each pull request
lands as one commit, which may touch several modules.

- A commit counts for every module whose files it touches. A file belongs to the innermost module
  directory containing it, so files in a nested module do not count for the enclosing one.
- In a commit that touches `.toleo/release.yaml`, the plan itself counts for no module, and neither
  do the files listed under its `written` key as of that commit. `toleo release` lists there each file it
  writes outside the modules it releases: with the git `blob` hash of what it wrote, or, for a
  lockfile, with no hash. A file listed with a hash counts as soon as its content in that commit is
  not what the release wrote. A listed lockfile counts only when the commit deletes it, so that a
  package manager can rewrite it on the release branch: an edit made by hand to that lockfile, in that
  commit, is not seen. Every other file in that commit counts, and in any other commit every file
  does.
- The commit's type, its `!` and its `BREAKING CHANGE` footer apply to every module it touches. The
  footer is seen when the squash message includes the pull request body.
- During `toleo release` the person releasing can change the bump a commit implies for any one
  module, for a commit that is breaking for one module and a fix for another.
- The commit subject is the note line in every touched module's release notes.

A cross-cutting commit therefore appears in every module it touched, with the same note line. A
`BREAKING CHANGE` written only in the pull request body is lost unless the repository's squash
message includes the body.

## Dependents and `bump_on`

([ADR 0005](adr/0005-dependents-policy.md).) A dependency edge exists when one workspace module's
`go.mod` requires another.

- `bump_on: [paths]` on a module, or in `defaults`, makes a release of any listed dependency give
  this module an automatic patch bump. `bump_on: all` does the same for every workspace dependency.
  `toleo status` shows such a module as `cascade`.
- Without `bump_on`, a module releases only on its own changes, or to be
  [promoted](#betas-and-promotion). A module that only has a changed
  dependency is shown as `affected` and does not release, unless it
  [joins the release](#joining-a-release).
- Requires are always rewritten. When a module releases in the same plan as one of its dependencies,
  its `require` line for that dependency is rewritten to the planned version, whatever its `bump_on`
  says.
- A `bump_on` entry that is not a `go.mod` edge of the module is a configuration error, which
  `toleo check` reports instead of ignoring it. A `generic` module has no edges, so `bump_on` cannot
  name it. The edges of a `typescript` package are its requirements on other packages of its
  workspace, in any dependency section and whatever the specifier.

## Forced releases

([ADR 0033](adr/0033-a-forced-release-re-releases-an-unchanged-module.md).) A published version is
immutable: the go command and the checksum database hold the bytes of the first tag, so a tag whose
served files differ from what they recorded can never be repaired, and no newer version exists to
move to while the module has no changes. `toleo release --force libs/foo` releases the module anyway.

- A forced module releases as at least a patch of its last stable version, or as its initial
  version when it has none, and as the next beta of that under `--beta`. `--bump` still chooses
  another version. A forced module is not offered in the
  selection.
- Its changelog section says `Forced release; no changes since vX.Y.Z`, and the plan records the
  reason `override`. A forced module that also changed or cascades keeps that reason, and one on a
  beta that a plain release makes stable is a [promotion](#betas-and-promotion), with that reason and
  its notes.
- A forced module counts as releasing, so the `bump_on` rules above apply: its `bump_on`
  dependents cascade, and a dependent that releases in the same plan has its `require` rewritten.
  A dependent that only requires it, and does not [join](#joining-a-release), does not release and
  keeps the broken version; `toleo release`
  lists it in `unreleased_dependents` and in the pull request, and force it too to move it.
- `go mod tidy` resolves every module that does not release from the checksum database, so a
  releasing module that requires a broken version fails with the code `tidy`. Force every module
  whose version is broken, and the modules that require them, in one run.
- `toleo status` shows an unchanged module as it is, forced or not: forcing is a choice of one run.

## Joining a release

([ADR 0034](adr/0034-releases-have-a-channel-and-a-base.md).) In an npm or yarn workspace a release can leave a sibling's range
behind: `^1.1.0` holds neither `1.2.0-beta.1` nor `2.0.0`. A module whose requirement excludes the
version a sibling releases as joins the release, with its range updated. This overrides `--skip`, a
deselection and `bump_on`, and applies in turn to the modules that exclude its new version. In a
pnpm workspace, and for Go and generic modules, nothing joins.

- A joined module with no reason of its own releases with the reason `joined`, as at least the next
  patch of its last stable version, or as its initial version when it has none. `--bump` still
  chooses another version.
- A joined module counts as releasing, so its `bump_on` dependents cascade. `--skip` or a
  deselection leaves such a dependent out, unless it joins too.
- When the sibling's version is a pre-release, the joined module is
  [suggested one](#suggested-pre-releases) too, whether or not it also changed.
- A workspace package that is not a TypeScript module, including one in the directory of a module of
  another language, gets its range updated and is not released.

### Installed packages that exclude the new version

An installed package can require a package of the workspace, and a release cannot change what it
requires. In an npm workspace such a package can end up on a version it excludes: it resolves to the
workspace's `x`, which moves to a version outside its range, or it shared a registry copy of `x` that
the release drops from `package-lock.json` because the workspace package that held the copy moves to
the workspace's `x`. npm drops that copy too when the range changes.

The release goes ahead. The output, the pull request and `unmet_requirements` in the JSON list each
such requirement, those of a local `file:` directory included. One that excluded the version it had
before the release is not listed, although `npm ls --all` reports it as invalid.

- For an installed package `npm ci` succeeds and reports nothing, and the package runs with the
  workspace's `x`. Update it to a version that accepts the new `x`, or hold the release of `x` until
  there is one.
- For a local directory `npm ci` fails with `Missing: x@<version> from lock file`. Change the range in
  the directory's `package.json` to accept the new `x`, run `npm install`, and release again.

Nothing is listed in a yarn workspace. With yarn v1, `yarn install --frozen-lockfile` links the
workspace's `x` for the installed package without an error. With yarn berry, `yarn install --immutable`
refuses the lockfile, and `yarn install` on the release branch adds the registry copy. Amend the
release commit with it: a commit of its own counts as a change of the module that holds the lockfile.

### Suggested pre-releases

A module is suggested a pre-release when it joins a sibling releasing as one, and also when it
releases for a reason of its own and its requirement on such a sibling, once updated, needs a
pre-release: a stable version would be [refused](#stable-versions-and-pre-releases). In Go that is
every requirement the release updates, since it takes the exact version. In an npm, pnpm or yarn
workspace it depends on the range: `^1.2.0-beta.1` needs one, and `^1.1.0 || ^1.2.0-beta.1` keeps a
stable alternative, so its module is still suggested a stable version.

The suggestion is the version the module would otherwise take with `-beta.1`, such as
`v1.0.1-beta.1`, or, when that is not above its latest release, the latest with its last number
incremented (`v1.0.1-beta.1` to `v1.0.1-beta.2`, `v1.2.0-rc.1` to `v1.2.0-rc.2`; a suffix that does
not end in a number gets `.1`).

### How the range changes

In an npm or yarn workspace the specifier changes in `package.json` and in the lockfile. A pnpm
workspace moves single versions only.

- A single version, such as `^1.1.0`, `~1.1.0` or `1.1.0`, takes the new version and keeps its
  operator and its `workspace:` prefix.
- Any other range that excludes the version gets ` || ^<version>` at the end: `>=1.0.0` becomes
  `>=1.0.0 || ^1.2.0-beta.1`. One that admits it stays, unless the version is stable and every
  alternative of the range has a lower or exact bound on a pre-release: then
  `>=1.2.0-beta.1 <2.0.0` becomes `>=1.2.0-beta.1 <2.0.0 || ^1.2.0`.
- A last alternative that is a caret on a pre-release is replaced by the next pre-release the range
  excludes. When the sibling is stable it is dropped, if the rest of the range admits the version,
  and otherwise becomes `^<version>`.
- A range that bounds nothing, such as `>=0.0.0`, excludes every pre-release. In an npm workspace
  `*` and an empty specifier are the exception, admitting every version, and any other such range
  that excludes the version becomes `*`. yarn links none of them to a pre-release, so in a yarn
  workspace `*` and an empty specifier exclude it too, and each becomes `^<version>`: the `*` does
  not return on promotion. Behind `workspace:`, `*` admits every version in both, and any other
  such range that excludes the version becomes `workspace:*`.

A package that toleo doesn't release gets the new range and nothing else, and only when its range
excludes the version.

A caret without a pre-release of its own excludes every pre-release, so one beta takes such
dependents onto a beta. Their `^1.1.0` becomes `^1.2.0-beta.1`, and they can't release a stable
version until the sibling is promoted. A range written like `^1.1.0 || ^1.2.0-beta.1` admits the
beta and keeps a stable alternative: its module doesn't join and can release as stable. When that
module releases together with the stable `1.2.0`, the last alternative is dropped and the remaining
single version moves, giving `^1.2.0`.

## Stable versions and pre-releases

A module planned at a stable version never requires a pre-release of a sibling. `toleo release`,
`toleo check --release` and `toleo publish` refuse it with the guardrail `prerelease-dependency`,
which names the module, the requirement and the fix: release the sibling as stable too, or, when
it is already tagged at a stable version at or above that pre-release, move the requirement to it
in an ordinary change first. In a [promotion](#betas-and-promotion), releasing the sibling as stable
means not leaving it out with `--skip` or a deselection; toleo does not move the requirement to a
sibling that does not release. When the sibling releases as stable in the same plan and the range is
one toleo leaves as it is, as in a pnpm workspace, edit the range to accept that version, such as
by adding `|| ^1.2.0`. A module planned at a pre-release may require pre-releases.

- A Go requirement counts when the version it requires is a pre-release.
- A TypeScript requirement, in any dependency section, on a TypeScript module of the same
  workspace counts when every alternative of its range has a lower or exact bound on a
  pre-release, so `>=1.0.0 || ^1.2.0-beta.1` does not. A bare `workspace:*`, `workspace:^` or
  `workspace:~` counts when the `version` in the sibling's `package.json` is a pre-release. A
  requirement on a workspace package that is not a TypeScript module is not judged.

## First releases

([ADR 0009](adr/0009-initial-release.md).) A module with no tags has no previous release to measure
changes from.

- The history of an untagged module starts at the commit that added its `go.mod`, or at its
  `bootstrap_sha` when one is configured.
- The suggested first version is `v0.1.0`, or the module's `initial_version`, or the one in
  `defaults`, when set.

A `generic` module has no manifest, so the history of an untagged one starts at the first commit
under its directory. A `typescript` package has a `package.json`, but its `version` there is
informational: its releases are its tags, and a `version` the manifest has is stamped from the plan. A module that moved, or was imported with history, sets `bootstrap_sha` to avoid inheriting
unrelated commits. Adopting toleo in an existing repository needs no tags beforehand. A module
with tags only of an earlier major than its module path admits starts after the latest of those
tags.

## Major migrations

([ADR 0008](adr/0008-major-v2-plus-is-automated.md).) Go's semantic import versioning requires a
module at major version 2 or higher to carry a `/vN` suffix on its module path, and every importer
must use that path. A major bump is therefore a code change across the module and everything in the
repository that imports it, not only a new tag. toleo automates it:

- A bump to major version 2 or higher rewrites the module path in `go.mod` to end in `/vN`, and
  rewrites the imports in the module itself and in its workspace dependents.
- The module stays in its folder (the major-branch layout); no `vN/` subdirectory is created.
- Tags are `<prefix>/vN.x.y`.

Under `--beta`, the first beta of the new major migrates the module, and its promotion has nothing
left to move. The last stable version of such a module is in the earlier major.

A major release pull request carries the import-path rewrite, which reviewers see as part of the
release. Consumers outside the repository still update their own imports, as Go requires. Tag names
for a major release keep the module's prefix, so `<prefix>/v2.0.0` resolves to the module path
ending in `/v2`.

`toleo release` asks for confirmation of a migration. Scripted, `--migrate` names the modules whose
module path may move, or `--yes` accepts it. The dependents are released too, the pull request body
marks the migration, and `toleo status --json` carries `major_migration`. The guardrail
`major-path-mismatch` rejects a release whose major disagrees with its module path.

When looking for a module's latest release, only tags within the major its module path admits count:
a path ending in `/vN` takes only `vN` tags, and a path with no suffix takes `v0` and `v1` tags. A
`generic` module admits every major, so its latest tag of any major counts and it never migrates,
and neither does a `typescript` package, whose name pins no major.

A release of a `typescript` package stamps its `version` in `package.json`, moves its requirements on
the other released packages (`^1.2.0` to `^1.3.0`, an exact version to the new exact version, and
`workspace:*`, `workspace:^`, `workspace:~`, `file:`, `link:` and, outside yarn, `*` untouched; see
[how a range changes](#how-the-range-changes)) and edits the workspace lockfile of npm, pnpm or yarn
to match. See [configuration](config.md#language).

## Floating major tags

A module with `float_major: true` in `.toleo.yaml` keeps a floating major tag, `<prefix>vN`
(`vN` for an empty prefix), pointing at its latest release of that major, such as `libs/foo/v1`.
`toleo publish` moves it to the release commit with a force-push of that one tag when the release
is published: after the version tags are pushed in a bare run, and after the draft Release is
published under `--finalize`. `--assets` publishes nothing, so it moves no floating tag.

- It floats only from `v1.0.0` on and never for a pre-release: a `v0` release does not move a
  floating tag.
- Only releases published by the run float: those whose tags a bare run creates, and those whose
  Releases `--finalize` publishes. A run that finds every one of them done moves nothing.
- A failure moving the floating tag leaves the version tags pushed, and the next run does not retry
  it; the error says which tags to move by hand.
- The moved tags are the `floated` field of `toleo publish --json`.

## The scaffold contract version

The pipeline `toleo repo sync` renders calls three scaffolds the repository owns: `toleo-build.yml`,
`toleo-ship.yml` and `toleo-validate.yml`. Each carries a `# toleo-scaffold-contract: N` line, where
`N` is the version of the contract between the managed workflow and the scaffolds: the inputs the
workflow passes and what a scaffold must do with them. toleo raises `N` when that contract changes
in what a scaffold has to handle. The current `N` is 3, and 2 is accepted too. `toleo repo check`
fails a scaffold whose line is missing or names any other `N`, naming the scaffold and the accepted
versions, and `toleo repo sync` never rewrites a scaffold, so its owner updates it by hand. The
contract version is independent of the module versions and of the JSON `schema`. See [CI](ci.md#the-scaffold-contract).
