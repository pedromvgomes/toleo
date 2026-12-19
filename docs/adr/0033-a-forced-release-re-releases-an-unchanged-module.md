# 0033. A forced release re-releases an unchanged module

Status: accepted. Relates to [0005](0005-dependents-policy.md).

Date: 2026-12-19

## Context

toleo releases a module only when it has commits of its own, a `bump_on` dependency that releases, or
a major migration. A published version is immutable, so a tag whose served files differ from the
checksum database cannot be repaired, and the only fix is a new version of a module that has no
changes. In one repository three tags failed checksum verification, and no newer version of any of
them existed to move to.

## Decision

- **`toleo release --force <modules>` releases the named modules whether or not they changed.** Each
  releases as at least a patch, or as its initial version when untagged, with the reason `override`,
  which marks a module released solely because it was forced: one that also changed or cascades keeps
  that reason. The changelog carries a generated line saying why.
- **A forced module counts as releasing**, so [0005](0005-dependents-policy.md) applies unchanged:
  `bump_on` dependents cascade, and a dependent that releases in the same plan has its require
  rewritten. A dependent that only requires it is not released, and the release reports it.
- **The JSON schema does not change version.** The reason gains a value and the report a field.

## Alternatives rejected

- **Rewriting every dependent's require and releasing it.** One run would repair a repository, but it
  releases modules nobody named and overrides 0005, where a module releases on its own changes or a
  declared `bump_on`.
- **No cascade from a forced module.** A `bump_on` dependent would then disagree with its dependency's
  version, which the workspace validation exists to prevent.
- **Inferring the force from `--bump` on an unchanged module.** A stale or mistyped `--bump` in a
  script would silently release a module nobody meant to release.

## Consequences

`go mod tidy` resolves a module that does not release from the checksum database, so releasing a
module that requires a broken version fails until that version's module is forced too. The failure
names `--force`; forcing every broken module in one run is the working procedure.
