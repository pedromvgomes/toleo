---
about: "sealBerry misses sibling specifiers that real yarn berry 4 records as \"npm:^x\", so yarn install --immutable fails after any release that moves a sibling range; the berry testdata is not what yarn writes"
saw:
  - source/toleo/internal/language/typescript/lock_yarn.go
  - source/toleo/internal/language/typescript/testdata/berry/before/yarn.lock
---

`sealBerry` compares a workspace entry's dependency value with `spec.Value == r.old` (`lock_yarn.go`), where `r.old` is the manifest specifier (`^1.1.0`). yarn 4.9.2 and 4.19.0 write `zz-exp-toleo-a-nx: "npm:^1.1.0"` in the entry's `dependencies`, so it is not moved. Experiment: two-package workspace, lock from `yarn install`, `toleo release --no-pr --yes --bump packages/a=v1.2.0,packages/b=v1.0.1`, then `yarn install --immutable` fails with YN0028 (`-"npm:^1.1.0" +"npm:^1.2.0"`). Descriptor keys with `@npm:` are handled.

`testdata/berry/{before,after}` hold unprefixed values and `version: 1.2.0` on workspace entries; yarn 4.9.2 `install --immutable` on either rejects them, so the fixture test does not prove the manager accepts the output.
