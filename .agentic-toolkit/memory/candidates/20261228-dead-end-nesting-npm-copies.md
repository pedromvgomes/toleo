---
about: "Dead end: moving a dropped npm registry copy below the packages that still need it cannot be made right from the lockfile alone"
saw:
  - source/toleo/internal/language/typescript/lock_npm.go
---

`lock_npm.go` was tried with a worklist that re-placed the copy at `<dependent>/node_modules/<name>`, and it was replaced by a
refusal. Each case needed its own exception: a dependency cycle of alternating versions never ends; a peer dependency given a copy
of its own is a private second instance, where a fresh `npm install` fails with ERESOLVE; and for a local `file:` directory npm
writes a nested copy that `npm ci` does not install. Order matters too, since npm sorts the keys by the English collation.
