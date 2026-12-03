# Spike: go.sum before the tag

Evidence for [ADR 0019](../../adr/0019-go-sum-before-tag.md): can toleomoja write correct `go.sum`
lines for a workspace module version that is not tagged yet, and can a dependent build with
`GOWORK=off` against that version before it exists?

This directory is a throwaway prototype. It has its own `go.mod`, is not part of
`source/toleomoja`, and no CI workflow builds or tests it.

## Run it

```bash
bash docs/spikes/gosum-before-tag/run.sh        # exits 0 when every check holds
KEEP=1 bash docs/spikes/gosum-before-tag/run.sh # keeps the temporary directory
```

It needs `go` and `git`, and network access to `proxy.golang.org` only to build the tool
(`golang.org/x/mod`). The scenario itself runs under a temporary directory with `GOENV=off`, a
private `GIT_CONFIG_GLOBAL` and a fresh `GOMODCACHE` per step, so no global Go or git
configuration is read or changed. [RESULTS.md](RESULTS.md) is a recorded run.

## What it does

`main.go` is a small tool on `golang.org/x/mod`:

| Command | Does |
|---|---|
| `zip -src mirror` | Builds the module zip the way the go command does for a git origin: `git archive` in a throwaway bare repository that borrows the objects and whose `info/attributes` disables `export-ignore` and `export-subst`, then adds the repository root's `LICENSE` when the module has none. |
| `zip -src vcs` | `zip.CreateFromVCS` from `golang.org/x/mod`. |
| `zip -src dir` | `zip.CreateFromDir` from `golang.org/x/mod`. |
| `sum` | Prints the two `go.sum` lines: `dirhash.HashZip` of the zip and `dirhash.Hash1` over the go.mod. |
| `seed` | Writes `<module>/@v/{list,<v>.info,<v>.mod,<v>.zip}` for a `file://` GOPROXY. |
| `ls`, `cat` | List or print a zip's files. |

`run.sh` drives one release end to end:

1. A repository with `libs/a`, `libs/c` and `services/b` (which requires `libs/a`); `v0.1.0` of
   both libraries is tagged and pushed to a local bare remote. `libs/a` carries the zip edge
   cases: no `LICENSE` of its own, a `vendor/` directory, a nested module, a symlink, a
   gitignored and an untracked file, and files marked `export-ignore`, `export-subst` and
   `eol=crlf`.
2. A release branch changes `libs/a` and `libs/c`, then a release commit rewrites
   `services/b` to require the untagged `libs/a v0.2.0` with `go.sum` lines computed locally.
3. Question 2: `services/b` builds and tests with `GOWORK=off`, `GOFLAGS=-mod=mod` and
   `GOPROXY=file://<seeded>,https://proxy.golang.org`, and leaves `go.mod`/`go.sum` unchanged.
4. The branch is squash-merged; all three modules are tagged `v0.2.0` on the squash commit and
   pushed atomically.
5. Questions 1 and 3: `go mod download -json` with `GOPROXY=direct` reports the hashes, which
   are compared with each local method, and the zips' file lists are compared.
6. Question 4: a fresh clone builds, tests and verifies `services/b` with `GOPROXY=direct`,
   `-mod=readonly` and the `go.sum` committed before the tags existed.

The module paths carry a `.git` qualifier (`example.com/repo.git/libs/a`), so `GOPROXY=direct`
asks git for `https://example.com/repo.git` instead of fetching a go-get meta tag. The private
gitconfig maps that URL onto the local bare remote, and `GIT_ALLOW_PROTOCOL=https:file` lets
the go command use it. The qualifier is part of the module path both sides hash, so it changes
nothing about the comparison.
