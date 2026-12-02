# modyard

modyard is a release tool for multi-module Go monorepos. Each module keeps its own version;
`modyard release` proposes the next versions from Conventional Commits and opens a release pull
request that carries the updated `go.mod` files and changelogs; merging it tags every module in
dependency order and publishes its GitHub Release.

**Status: under development.**

## Use in GitHub Actions

The repository root is a composite action that installs a signature- and checksum-verified modyard
release and runs one command:

```yaml
- uses: vipengele/modyard@v1
  with:
    command: check
```

`version` selects the release (by default the one matching the ref the action is used at),
`app-id` and `private-key` authenticate as a GitHub App, and `version: source` builds from a
checkout instead of downloading. The inputs and outputs are documented in [`action.yml`](action.yml).

The decisions behind the release model are recorded in [`docs/adr/`](docs/adr/README.md).
