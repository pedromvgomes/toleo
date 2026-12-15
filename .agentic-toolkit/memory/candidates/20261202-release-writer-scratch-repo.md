---
about: "how the release writer computes go.sum and tree hashes, and why the root module's tree cannot match the plan file"
saw:
  - "source/toleomoja/internal/release/write.go"
  - "source/toleomoja/internal/gosum/zip.go"
---

`Writer.compute` in `source/toleomoja/internal/release/write.go` never touches the real repository's
index: it builds a throwaway bare repository that borrows objects through alternates, seeds its
index with `read-tree <Head>`, stages the changed files with `hash-object -w --path`, and per release
level runs `write-tree`, `commit-tree`, then `gosum.ArchiveWithRunner` and `ModuleZip`/`Hashes`.
Plan-file tree hashes are `TreeHash(finalCommit, dir)`. `git.Runner` cannot pass environment
variables, which is why `GIT_INDEX_FILE` is not used.

The archive is limited to the releasing module directories plus the root `LICENSE` when present
(`source/toleomoja/internal/gosum/zip.go`, the variadic `paths` of `ArchiveWithRunner`), because
`ModuleZip` reads only a module's own directory and the root `LICENSE`. A module zip reading another
root file requires the pathspec list in `write.go` to grow with it.

The root module "." cannot match: `.toleomoja/release.yaml` lives inside its tree and zip but holds the
tree hashes, so its recorded tree and its zip hash in a dependent's go.sum are computed without the
plan file.
