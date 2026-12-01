# modyard

modyard is a release tool for multi-module Go monorepos. Each module keeps its own version;
`modyard release` proposes the next versions from Conventional Commits and opens a release pull
request that carries the updated `go.mod` files and changelogs; merging it tags every module in
dependency order and publishes its GitHub Release.

**Status: under development.**

The decisions behind the release model are recorded in [`docs/adr/`](docs/adr/README.md).
