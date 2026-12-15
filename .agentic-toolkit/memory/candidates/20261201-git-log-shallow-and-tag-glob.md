---
about: "git.Exec history queries on shallow clones and tag globbing"
saw:
  - "source/toleomoja/internal/git/exec.go"
---

`git tag --list 'v*'` matches names with a slash (`vx/y`), because git's glob lets `*` cross `/`.
`Exec.Tags` therefore filters in Go and keeps a tag only when what follows `<prefix>v` has no slash;
without that, `Tags("")` would return module-prefixed tags such as `libs/a/v1.0.0`
(`source/toleomoja/internal/git/exec.go`).

A shallow clone marks its boundary commits as `grafted` in `%D`. `Exec` excludes real refs with
`--decorate-refs-exclude` so `%D` carries only that marker, and a Log, FirstCommitAdding or
LastCommitTouching answer that lands on a grafted commit is a `*ShallowError`: the boundary commit
appears to add and touch every file it holds (`source/toleomoja/internal/git/exec.go`).
