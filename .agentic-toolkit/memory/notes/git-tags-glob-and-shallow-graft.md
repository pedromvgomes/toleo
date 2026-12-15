---
name: git-tags-glob-and-shallow-graft
kind: gotcha
description: git.Exec filters tags in Go because git's glob lets * cross /, and detects shallow-clone boundary commits through the grafted decoration.
anchors:
  - path: source/toleo/internal/git/exec.go
    blob: f0af30595587
confidence: verified
---

`git tag --list 'v*'` also matches `vx/y`, since git's glob lets `*` cross `/`. `Exec.Tags` therefore keeps a name only when nothing after `<prefix>v` contains a slash (`source/toleo/internal/git/exec.go:111-133`); without it `Tags("")` would return module-prefixed tags such as `libs/a/v1.0.0`.

A shallow clone's boundary commit shows `grafted` in `%D`. `graftDecoration` (`exec.go:58-61`) excludes real refs so `%D` carries only that marker. A Log, FirstCommitAdding or LastCommitTouching answer that lands on a grafted commit is a `*ShallowError` (`exec.go:173`, `:251`, `:269`), because the boundary commit appears to add and touch every file it holds.
