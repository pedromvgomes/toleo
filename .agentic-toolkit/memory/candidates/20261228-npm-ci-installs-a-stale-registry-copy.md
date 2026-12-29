---
about: "npm ci never rejects a package-lock.json whose nested registry copy no longer satisfies the requirement: it exits 0 and installs the wrong version, so sealNPM has to get it right itself"
saw:
  - source/toleo/internal/language/typescript/lock_npm.go
  - source/toleo/internal/language/typescript/lock_test.go
---

Measured with npm 10.9.9. When a workspace package's range excludes a sibling, npm nests the registry copy at
`<dir>/node_modules/<name>`. If the range then moves back onto the workspace's version and the entry stays, `npm ci` exits 0
and installs the old copy. If the entry goes while another installed package resolved to it and excludes the new version,
`npm ci` also exits 0; only `npm ls` reports it. `npm install --package-lock-only` itself drops the copy without nesting it for
that other package. The same silence holds for an installed package that resolves to the workspace link itself when the release moves
the version out of its range. A local `file:` directory is the exception: `npm ci` reads its `package.json` and fails with
`Missing: <name>@<version> from lock file`.

`sealNPM` (`lock_npm.go`) therefore drops the copy as npm does, and `unmetByNPM` compares the lockfile before and after to list every
reachable requirement that held before and does not after. `Loader.ExcludedRequires` hands them to `release.Prepare`, which reports
them as `unmet_requirements` and blocks nothing. The cases are in `lock_test.go`, `TestAReleaseReports...`.
