# 0019. go.sum before the tag

Status: accepted.

Date: 2026-12-01

## Context

[ADR 0002](0002-release-pr-carries-final-go-mod.md) (option A) has the release pull request carry
the final `go.mod` and `go.sum` of every module it releases. That requires the `go.sum` lines
for a sibling version to be written before its tag exists. It also requires a dependent to build
with `GOWORK=off` against that version in pull request CI. If either fails, ADR 0002 falls back to
option B: a staged release after the merge, with bot commits.

The spike in [`docs/spikes/gosum-before-tag/`](../spikes/gosum-before-tag/README.md) tests both
with a real release in a temporary repository. Three modules are released together: `libs/a`
with every zip edge case, `libs/c` with its own `LICENSE`, and `services/b`, which requires
`libs/a`. The release is squash-merged, and all three tags are created on that one commit. The
hashes computed before the merge are then compared with what `go mod download -json` reports via
`GOPROXY=direct`. [`RESULTS.md`](../spikes/gosum-before-tag/RESULTS.md) records a run in which all
22 checks pass.

## Findings

### 1. The hashes can be computed before the tag, but not with `golang.org/x/mod/zip` as it stands

The `/go.mod` hash is `dirhash.Hash1` over one file named `go.mod`, holding the module's go.mod
bytes. It matched for every module and every method.

The zip hash is `dirhash.HashZip` of the module zip. It matches only when the zip holds exactly
the files the go command puts in it. For a git origin, the go command builds the zip like this
(`cmd/go/internal/modfetch/codehost/git.go` `ReadZip`, `coderepo.go` `Zip`):

- It runs `git archive --format=zip` of the tagged commit and module directory with
  `core.autocrlf=input` and `core.eol=lf`.
- It runs that in a cache repository whose `info/attributes` is `* -export-subst -export-ignore`,
  so neither attribute affects the zip. Line-ending attributes such as `eol=crlf` still apply.
- When the module directory has no `LICENSE`, it adds the repository root's `LICENSE` at the
  same commit.
- `zip.Create` then applies the module zip rules.

The spike's `mirror` method repeats exactly those steps. It uses a throwaway bare repository that
borrows the source repository's objects through `objects/info/alternates`. Its zip hash matched
the go command's for all three modules. Both ready-made functions in `golang.org/x/mod/zip` gave
different hashes for `libs/a`:

- `CreateFromDir` reads the directory, not a commit. It never adds the root `LICENSE`, so it is
  wrong for any submodule without its own `LICENSE`, even over a clean checkout. Over a working
  tree it also takes untracked and gitignored files.
- `CreateFromVCS` copies the go command's root-`LICENSE` rule. However, it runs `git archive` in
  the source repository, where `export-ignore` drops files and `export-subst` rewrites them.

### 2. A dependent builds with `GOWORK=off` before the version exists

`libs/a` and `libs/c` were seeded into a `file://` proxy directory laid out as
`<module>/@v/{list,<v>.info,<v>.mod,<v>.zip}`, from the mirror zips. `services/b` requires
`libs/a v0.2.0`, which was not tagged yet. It passed `go build ./...` and `go test ./...` with
these settings:

- `GOWORK=off`
- `GOFLAGS=-mod=mod`
- `GONOSUMDB` covering the repository
- `GOPROXY=file://<dir>,https://proxy.golang.org`

The build left `go.mod` and `go.sum` unchanged, so the committed lines were already the ones the
go command wanted.

### 3. What the module zip leaves out

These are the go command's rules, confirmed by comparing file lists:

- **Excluded:**
  - nested modules (any subdirectory with its own `go.mod`)
  - `vendor/` directories
  - symlinks
  - every file outside the module directory, apart from the root `LICENSE` fallback
  - anything git does not hold at the tagged commit: untracked and gitignored files
- **Included:** `testdata/`, dotfiles such as `.gitignore`, and files marked `export-ignore`.
- **As stored:** `export-subst` files keep their content unexpanded. `eol=crlf` files carry
  CRLF.

A zip built from a directory does not follow these rules. One built by mirroring the go
command's `git archive` does: its file list and contents were identical to the direct download.

### 4. Squash merge and shared tags change nothing

The hashes were computed on the release branch head. The tags went on a different commit: the
squash commit on `main`, which carries all three `v0.2.0` tags and was pushed in one atomic push.
The hashes still matched.

The zip depends on three inputs:

- the module path and version
- the module directory's tree at the tagged commit
- the root `LICENSE` and line-ending attributes at that commit

It does not depend on the commit id or other tags. A fresh clone then built, tested and passed
`go mod verify` for `services/b` with `GOPROXY=direct` and `-mod=readonly`, using the `go.sum`
committed before the tags existed.

The other side of this is that the squash commit must have the same tree, for those inputs, as
the commit that was hashed. Another pull request merged in between could change one of them: the
module directory, the root `LICENSE` or `.gitattributes`. The released version would then not
match the committed `go.sum`. Consumers would get a checksum `SECURITY ERROR`.

### 5. monorel (v1.0.2, read from source)

- **Ordering by dependency level: no.**
  - Releases, tidies and tags run in package-name order (`plan/plan.go`,
    `internal/release/release.go`).
  - Sibling dependencies are handled by repeating seed-and-tidy up to ten times until `go.sum`
    stops changing (`internal/release/gosum.go`).
- **Rewriting sibling requires: yes.**
  - It uses `golang.org/x/mod/modfile` to drop relative `replace` directives and pin each
    sibling to its planned version, or to its latest tag when the sibling is outside the plan
    (`internal/release/gomod.go`).
  - It only rewrites modules that are themselves being released.
- **Bumping dependents: no.**
  - Only packages named in changeset files are released (`plan/plan.go`).
  - A dependent of a released module is neither bumped nor rewritten.
- **How it gets `go.sum` lines:**
  1. It seeds the developer's own `GOMODCACHE` download cache with zips from
     `zip.CreateFromDir` over the working tree (`internal/release/cacheseed.go`).
  2. It runs `go mod tidy` with `GOPROXY=off`, `GOSUMDB=off`, `GOWORK=off` and
     `GOTOOLCHAIN=local` (`internal/release/tidy.go`).

  By finding 1, that hash is wrong for a submodule without its own `LICENSE` in a repository
  that has a root one.
- **Tagging:** all tags go on the merge commit, with no commits to the default branch after the
  merge. This is the same shape as option A.

## Decision

ADR 0002 stands: option A, the release pull request carries the final `go.mod` and `go.sum`.
These rules apply to it:

- **The zip is built like the go command builds it.** toleomoja builds each module zip from a
  commit, never from a directory:
  1. Run `git archive` in a throwaway bare repository that borrows the objects, with
     `* -export-subst -export-ignore` in its `info/attributes`, and with `core.autocrlf=input`
     and `core.eol=lf`.
  2. Add the root `LICENSE` when the module has none.
  3. Apply `zip.Create`.

  toleomoja does not use `zip.CreateFromDir` or `zip.CreateFromVCS`.
- **The plan records `h1:` hashes.** `.toleomoja/release.yaml` records each released module's
  zip and `go.mod` `h1:` hashes, which are the module's tree hash in ADR 0002. A git tree hash of
  the module directory would miss the root `LICENSE` and `.gitattributes` inputs. `toleomoja check`
  and `toleomoja publish` therefore recompute the `h1:` at the commit about to be tagged, and refuse
  on any difference.
- **`publish` verifies by hash.** `publish` already resolves each version through
  `GOPROXY=direct`. It also compares the reported `Sum` and `GoModSum` with the recorded hashes.
- **The seeded proxy.** In pull request CI, toleomoja builds with the seeded proxy and environment
  from finding 2.

No backlog story needs replacing. Three of them take these rules as constraints:

- "compute go.sum entries and a seeded module proxy" takes the zip and proxy rules, and the
  spike's edge cases as test fixtures.
- "add toleomoja publish" takes the hash comparison.
- "add toleomoja init --release" records hashes the same way.

## Alternatives considered

- **`zip.CreateFromDir` over the working tree or a clean checkout.** Rejected. It does not add
  the root `LICENSE` and reads files git does not hold. It gives the wrong hash for the common
  layout: submodules sharing the repository's licence.
- **`zip.CreateFromVCS`.** Rejected. It applies `export-ignore` and `export-subst`, which the go
  command disables. It would be right for most repositories, but wrong whenever an export
  attribute touches a module.
- **Seed the module cache and run `go mod tidy` offline (monorel's approach).** Not adopted. The
  hash is still the seeding tool's own zip, so it inherits whichever zip method seeds the cache.
  Writing into the developer's `GOMODCACHE` also mixes untagged versions into a shared cache.
- **Option B (ADR 0002).** Not needed. The hashes match reliably when the zip is built as above.

## Consequences

- toleomoja depends on cmd/go's zip construction for git origins, which `golang.org/x/mod` does not
  reproduce exactly. A change to that construction in a future Go release would show up as a
  `publish` hash mismatch. Running the spike's scenario as an integration test against each
  supported Go toolchain catches it before a release does.
- A release must merge with exactly the hashed tree. Requiring the pull request branch to be up
  to date before merge keeps that true. The pre-tag `h1:` recheck refuses when it is not.
- Not covered by the spike:
  - modules whose new version adds external dependencies (their `go.sum` lines come from
    `go mod tidy` against the seeded proxy chain)
  - git LFS and other filter attributes
  - submodules
  - hosted proxies other than the go command's own `GOPROXY=direct` path, such as
    `proxy.golang.org` (which itself fetches through the go command)
