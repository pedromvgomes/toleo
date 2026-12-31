# Changelog

## v0.8.0 - 2026-12-31

### Features

- **publish:** let a module keep its releases from being marked latest (#227) (2776c9c)

## v0.7.0 - 2026-12-29

### Features

- **release:** release betas with --beta and promote them with a plain release (#222) (996c5f7)
- **release:** release the npm and yarn dependents a new version excludes (#214) (5719b51)
- **publish:** mark pre-releases on the forge and tell the ship stage the channel (#209) (d3574fc)

### Fixes

- **typescript:** keep pnpm lockfiles in step with a release (#220) (66139b3)
- **publish:** refuse unfinished pre-releases while the ship workflow ignores channels (#211) (5b91562)

### Other changes

- **deps:** bump go.vipengele.org/update from 0.2.1 to 0.2.4 in /source/toleo (#216) (931241a)
- **deps:** bump go.vipengele.org/cli/core from 0.4.0 to 0.7.0 in /source/toleo (#218) (9462f89)

## v0.6.1 - 2026-12-22

### Fixes

- **release:** keep every released go.sum tidy (#190) (f47676f)

### Other changes

- **deps:** bump golang.org/x/mod from 0.43.0 to 0.44.0 in /source/toleo (#188) (c2a14a5)

## v0.6.0 - 2026-12-19

### Features

- **release:** add --force to release modules that have no changes (#186) (445bdca)

### Fixes

- **pipeline:** download built files only when the build reports assets (#184) (461b8ec)

## v0.5.0 - 2026-12-16

### Features

- **pipeline:** render a cleanup job that runs as the org bot app (#182) (9e2a16d)
- **publish:** add --cleanup to remove go.work replaces once the tags exist (#181) (100913b)
- **forge:** add MergePR to the forge interface (#180) (383fee7)
- **release:** add versioned go.work replaces for planned versions to a tracked go.work (#178) (75c3cd5)

## v0.4.0 - 2026-12-15

### Breaking changes

- **release:** tidy the releasing go modules before the pull request opens (#175) (6ff44df)

### Other changes

- **deps:** bump go.vipengele.org/cli/core from 0.3.0 to 0.4.0 in /source/toleo (#165) (cf13fa0)
- **toleo:** bump go toolchain to 1.27.5 (#168) (41ed783)

## v0.3.0 - 2026-12-06

### Breaking changes

- **platform:** require a module's own previous stage to succeed before tag, ship and announce (#161) (6d3aafe)
- **init:** remove --proxy-dir, the Go proxy location is chosen by the stage (#157) (9b2eb2d)

### Features

- **golang:** add toleo go mirror export and the language command groups (#160) (0bc2372)
- **publish:** check the hashes of every released go module at announce (#159) (dca22df)

### Other changes

- **release:** prove a mirror-served go module releases like a registry module (#158) (325d1a9)

## v0.2.0 - 2026-12-05

### Features

- **app:** add the completion command (#145) (0935467)
- **install:** add an install script rendered from the update configuration (#144) (1d34f13)

## v0.1.0 - 2026-12-05

### Breaking changes

- **repo:** check pipeline drift and scaffold contracts and set up module toolchains (#137) (3965004)
- **repo:** render a job chain per module through the ci-platform seam (#136) (fad2871)
- **publish:** verify typescript releases against the registry (#128) (e73b63a)
- **config:** language and distribution replace fetchable (#123) (5a8ef7e)
- rename toleomoja to toleo and record the rendered pipeline (#122) (309d5ab)

### Features

- **publish:** run the assets and finalize phases for one module with --module (#134) (dc69dae)
- **language:** add a typescript language for npm, pnpm and yarn workspaces (#127) (12bf440)
- **language:** add a generic language versioned only by its tags (#126) (03fe397)

### Fixes

- **check:** run the release checks on a detached head (#143) (97d6f41)
- **repo:** refuse to tag a module whose built files did not arrive (#140) (58cb998)

### Other changes

- **platform:** read the ci environment through an experimental platform interface (#135) (045bc3c)
- **forge:** put release and publish behind a flow-shaped forge interface (#133) (63cc905)
- **release:** run go's prepare, resolve, verify and check as language stages (#125) (8a03588)
- **workspace:** load modules through their language's loader (#124) (c1f818d)
