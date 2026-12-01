# Results

A run of [`run.sh`](run.sh) on 2026-12-01 with go1.27.1 darwin/arm64 and git 2.50.1: 22 checks,
0 failed, exit 0. Hashes depend only on file contents and module paths, so they are the same on
every run; commit ids differ.

## The comparison that matters

`libs/a v0.2.0`, which has no `LICENSE` of its own and carries every zip edge case. Each local
hash was computed on the release branch, before the squash merge and before any `v0.2.0` tag
existed; `direct` is what `go mod download -json` reported with `GOPROXY=direct` after tagging.

| Source | `h1:` of the zip | `h1:` of go.mod |
|---|---|---|
| `go mod download -json`, `GOPROXY=direct`, after tagging | `h1:EdTN4l9ooOTlLJKolkOcSDfbl2lUkX4dVtmKB/7qRlY=` | `h1:76LDdoSjWCNbL3t2carLfZdbzPsqm7alrE8tRbJzd94=` |
| local, mirror of the go command's `git archive` | `h1:EdTN4l9ooOTlLJKolkOcSDfbl2lUkX4dVtmKB/7qRlY=` ✓ | `h1:76LDdoSjWCNbL3t2carLfZdbzPsqm7alrE8tRbJzd94=` ✓ |
| local, `zip.CreateFromVCS` | `h1:frNN1m4bg7LEKRmb3dLbB3I6OlOnhBbHsLLAmZSMbRk=` ✗ | ✓ |
| local, `zip.CreateFromDir`, clean clone | `h1:5Y//UcrOuNaHVBtNuyew+1uJ+vxbEA4CJ6i7exkycmk=` ✗ | ✓ |
| local, `zip.CreateFromDir`, working tree | `h1:r+k/RnreAnlaF8hq3pPh3BJ1YqI378yQ7ppokRoKehE=` ✗ | ✓ |

Why each mismatch happens, from the file-list and content comparison below:

- `CreateFromVCS` runs `git archive` in the source repository, where `export-ignore` drops
  `export-ignored.txt` and `export-subst` expands `$Format:%H$`. The go command runs
  `git archive` with both attributes disabled.
- `CreateFromDir` never adds the repository root's `LICENSE`, which the go command adds to a
  module that has none. Over a working tree it also takes untracked and gitignored files.
- `libs/c` has its own `LICENSE` and no export attributes, so all four methods agree for it.

## Output

```text

== create the repository
warning: in the working copy of 'libs/a/crlf.txt', LF will be replaced by CRLF the next time Git touches it
go: downloading example.com/repo.git/libs/a v0.1.0
go: added example.com/repo.git/libs/a v0.1.0
warning: in the working copy of 'libs/a/crlf.txt', LF will be replaced by CRLF the next time Git touches it
main: libs/a and libs/c at v0.1.0; services/b requires libs/a v0.1.0

== release branch: feature commits

== release commit: rewrite services/b to the untagged libs/a v0.2.0
services/b/go.sum, computed before any v0.2.0 tag exists:
  example.com/repo.git/libs/a v0.2.0 h1:EdTN4l9ooOTlLJKolkOcSDfbl2lUkX4dVtmKB/7qRlY=
  example.com/repo.git/libs/a v0.2.0/go.mod h1:76LDdoSjWCNbL3t2carLfZdbzPsqm7alrE8tRbJzd94=

== compute local hashes at the release head

== question 2: build the dependent against a seeded file:// proxy, before tagging
  ./example.com/repo.git/libs/a/@v/list
  ./example.com/repo.git/libs/a/@v/v0.2.0.info
  ./example.com/repo.git/libs/a/@v/v0.2.0.mod
  ./example.com/repo.git/libs/a/@v/v0.2.0.zip
  ./example.com/repo.git/libs/c/@v/list
  ./example.com/repo.git/libs/c/@v/v0.2.0.info
  ./example.com/repo.git/libs/c/@v/v0.2.0.mod
  ./example.com/repo.git/libs/c/@v/v0.2.0.zip
  [PASS] no v0.2.0 tag exists yet
  [PASS] services/b: go build ./... (GOWORK=off, seeded proxy)
  [PASS] services/b: go test ./... (GOWORK=off, seeded proxy)
  [PASS] services/b: go.mod and go.sum unchanged by the build

== squash-merge and tag
  6e2bfe985d4b82505ae58f0a70de6daf31963091	refs/tags/libs/a/v0.1.0
  db1ad6f1cc8121690274339d907b332e2981fe3d	refs/tags/libs/a/v0.2.0
  6e2bfe985d4b82505ae58f0a70de6daf31963091	refs/tags/libs/c/v0.1.0
  db1ad6f1cc8121690274339d907b332e2981fe3d	refs/tags/libs/c/v0.2.0
  db1ad6f1cc8121690274339d907b332e2981fe3d	refs/tags/services/b/v0.2.0
  [PASS] all v0.2.0 tags point at the one squash commit
  [PASS] squash commit differs from the release head hashed above

== questions 1 and 3: GOPROXY=direct after tagging

  module      kind   h1 (zip)                                       h1 (go.mod)                                   
  libs/a      direct h1:EdTN4l9ooOTlLJKolkOcSDfbl2lUkX4dVtmKB/7qRlY= h1:76LDdoSjWCNbL3t2carLfZdbzPsqm7alrE8tRbJzd94=
              mirror h1:EdTN4l9ooOTlLJKolkOcSDfbl2lUkX4dVtmKB/7qRlY= h1:76LDdoSjWCNbL3t2carLfZdbzPsqm7alrE8tRbJzd94=
              vcs    h1:fSwOHPqKuE87GQe8MAWvhqhq9eQ+ndTBijVMkAwpPXk= h1:76LDdoSjWCNbL3t2carLfZdbzPsqm7alrE8tRbJzd94=
              clean  h1:5Y//UcrOuNaHVBtNuyew+1uJ+vxbEA4CJ6i7exkycmk= h1:76LDdoSjWCNbL3t2carLfZdbzPsqm7alrE8tRbJzd94=
              dir    h1:r+k/RnreAnlaF8hq3pPh3BJ1YqI378yQ7ppokRoKehE= h1:76LDdoSjWCNbL3t2carLfZdbzPsqm7alrE8tRbJzd94=
  libs/c      direct h1:QKoYpkQOyVdzQkhkf6pDgZ6l4YcWM2ifm9GF+p4dAwM= h1:ah0RrHHYvhEq+OQ/cCv96y4gY3JEvJ83xwESal8m9NU=
              mirror h1:QKoYpkQOyVdzQkhkf6pDgZ6l4YcWM2ifm9GF+p4dAwM= h1:ah0RrHHYvhEq+OQ/cCv96y4gY3JEvJ83xwESal8m9NU=
              vcs    h1:QKoYpkQOyVdzQkhkf6pDgZ6l4YcWM2ifm9GF+p4dAwM= h1:ah0RrHHYvhEq+OQ/cCv96y4gY3JEvJ83xwESal8m9NU=
              clean  h1:QKoYpkQOyVdzQkhkf6pDgZ6l4YcWM2ifm9GF+p4dAwM= h1:ah0RrHHYvhEq+OQ/cCv96y4gY3JEvJ83xwESal8m9NU=
              dir    h1:QKoYpkQOyVdzQkhkf6pDgZ6l4YcWM2ifm9GF+p4dAwM= h1:ah0RrHHYvhEq+OQ/cCv96y4gY3JEvJ83xwESal8m9NU=
  services/b  direct h1:qXfbPzV55MdFJHt+dfP9fK7Amq0hO6vzbpYv+kg6N4c= h1:1RZaIQOoVsx1oN3FvvyfJCMluUQ+dOlw0ee+vp7L2vI=
              mirror h1:qXfbPzV55MdFJHt+dfP9fK7Amq0hO6vzbpYv+kg6N4c= h1:1RZaIQOoVsx1oN3FvvyfJCMluUQ+dOlw0ee+vp7L2vI=
              vcs    h1:qXfbPzV55MdFJHt+dfP9fK7Amq0hO6vzbpYv+kg6N4c= h1:1RZaIQOoVsx1oN3FvvyfJCMluUQ+dOlw0ee+vp7L2vI=
              clean  h1:K8ZwxB5z8wFG7K6IkOwxiStEhZdQCT4gGOpJ60s0sao= h1:1RZaIQOoVsx1oN3FvvyfJCMluUQ+dOlw0ee+vp7L2vI=
              dir    h1:K8ZwxB5z8wFG7K6IkOwxiStEhZdQCT4gGOpJ60s0sao= h1:1RZaIQOoVsx1oN3FvvyfJCMluUQ+dOlw0ee+vp7L2vI=

  [PASS] libs/a: mirror zip h1 equals direct h1
  [PASS] libs/a: local go.mod h1 equals direct go.mod h1
  [PASS] libs/c: mirror zip h1 equals direct h1
  [PASS] libs/c: local go.mod h1 equals direct go.mod h1
  [PASS] services/b: mirror zip h1 equals direct h1
  [PASS] services/b: local go.mod h1 equals direct go.mod h1
  [PASS] libs/a: the go.sum line committed before tagging equals direct
  [PASS] libs/c: CreateFromVCS h1 equals direct h1 (no export attributes)
  [PASS] libs/a: CreateFromVCS h1 differs from direct h1 (export attributes)
  [PASS] libs/c: CreateFromDir (clean clone) h1 equals direct h1
  [PASS] libs/a: CreateFromDir (clean clone) h1 differs from direct h1
  [PASS] libs/a: CreateFromDir (working tree) h1 differs from direct h1

== question 3: libs/a zip contents
  direct (go mod download, GOPROXY=direct):
    .gitignore
    LICENSE
    a.go
    crlf.txt
    export-ignored.txt
    export-subst.txt
    go.mod
    testdata/fixture.txt
  mirror vs direct ('+' only in mirror, '-' only in direct):
    (same file list)
  vcs vs direct ('+' only in vcs, '-' only in direct):
    - export-ignored.txt
  clean vs direct ('+' only in clean, '-' only in direct):
    - LICENSE
  dir vs direct ('+' only in dir, '-' only in direct):
    - LICENSE
    + ignored.txt
    + untracked.txt
  export-subst.txt  direct   c o m m i t $ F o r m a t : % H $ \n 
  export-subst.txt  mirror   c o m m i t $ F o r m a t : % H $ \n 
  export-subst.txt  vcs      c o m m i t 2 6 b b b d 5 6 2 a 8 c f 0 0 4 8 3 6 1 a 0 a a 3 a c f 4 7 c b d 2 2 d 2 c 2 b \n
  crlf.txt          direct   o n e \r \n t w o \r \n 
  crlf.txt          mirror   o n e \r \n t w o \r \n 
  crlf.txt          vcs      o n e \r \n t w o \r \n 
  [PASS] libs/a: mirror file list equals direct

== question 4: fresh clone, GOPROXY=direct, go.sum as committed before tagging
  [PASS] services/b: go build ./... (GOPROXY=direct, -mod=readonly)
  [PASS] services/b: go test ./... (GOPROXY=direct, -mod=readonly)
  [PASS] services/b: go mod verify

== summary
  PASS  no v0.2.0 tag exists yet
  PASS  services/b: go build ./... (GOWORK=off, seeded proxy)
  PASS  services/b: go test ./... (GOWORK=off, seeded proxy)
  PASS  services/b: go.mod and go.sum unchanged by the build
  PASS  all v0.2.0 tags point at the one squash commit
  PASS  squash commit differs from the release head hashed above
  PASS  libs/a: mirror zip h1 equals direct h1
  PASS  libs/a: local go.mod h1 equals direct go.mod h1
  PASS  libs/c: mirror zip h1 equals direct h1
  PASS  libs/c: local go.mod h1 equals direct go.mod h1
  PASS  services/b: mirror zip h1 equals direct h1
  PASS  services/b: local go.mod h1 equals direct go.mod h1
  PASS  libs/a: the go.sum line committed before tagging equals direct
  PASS  libs/c: CreateFromVCS h1 equals direct h1 (no export attributes)
  PASS  libs/a: CreateFromVCS h1 differs from direct h1 (export attributes)
  PASS  libs/c: CreateFromDir (clean clone) h1 equals direct h1
  PASS  libs/a: CreateFromDir (clean clone) h1 differs from direct h1
  PASS  libs/a: CreateFromDir (working tree) h1 differs from direct h1
  PASS  libs/a: mirror file list equals direct
  PASS  services/b: go build ./... (GOPROXY=direct, -mod=readonly)
  PASS  services/b: go test ./... (GOPROXY=direct, -mod=readonly)
  PASS  services/b: go mod verify

22 checks, 0 failed
```
