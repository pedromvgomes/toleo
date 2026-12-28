---
about: "Dead end: moving a dropped npm registry copy below the packages that still need it cannot be made right from the lockfile alone"
saw:
  - source/toleo/internal/language/typescript/lock_npm.go
---

`lock_npm.go` was tried with a worklist that re-placed the copy at `<dependent>/node_modules/<name>`. Each case needed its own
exception: a dependency cycle of alternating versions never ends; a peer dependency given a copy of its own is a private second
instance, where a fresh `npm install` fails with ERESOLVE; and for a local `file:` directory npm writes a nested copy that `npm ci`
does not install. Order matters too, since npm sorts the keys by the English collation.

Refusing the release instead is a dead end too: it blocks every major and beta until a third-party package accepts a version that
is not published, and fixed steps can turn the copy into the workspace link, which a check of dropped copies does not see. The
release drops the copy and reports the requirements it leaves unmet.
