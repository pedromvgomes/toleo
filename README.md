# toleomoja

toleomoja is a release tool for multi-module Go monorepos. Each module keeps its own version;
`toleomoja release` proposes the next versions from Conventional Commits and opens a release pull
request that carries the updated `go.mod` files and changelogs; merging it tags every module in
dependency order and publishes its GitHub Release.

Nobody creates a tag or a GitHub Release by hand. A release is `toleomoja release` followed by
merging the pull request it opens; a tag no release plan produced is a version no changelog records
and whose `go.sum` lines nothing verified.

**Status: under development.**

## Install

Download the archive for your platform (`toleomoja_<os>_<arch>.tar.gz`) from the
[GitHub Releases](https://github.com/toleomoja/toleomoja/releases) of this repository, extract
`toleomoja` and put it on your `PATH`. The module path is the repository rather than the directory, so
`go install` cannot fetch it.

Every release carries `checksums.txt`, the SHA-256 of each archive, and `checksums.txt.minisig`,
its [minisign](https://jedisct1.github.io/minisign/) signature. To verify by hand, check the
signature with toleomoja's public key, then the archive against the checksum list:

```sh
minisign -V -P RWSuder7AXeLxaLFBGGYsDp3yk7CvbXLGB0LjYNMIbXHPHfMp1c0q/J9 \
  -m checksums.txt -x checksums.txt.minisig
sha256sum --check --ignore-missing checksums.txt
```

That key is the one embedded from
[`source/toleomoja/internal/app/minisign.pub`](source/toleomoja/internal/app/minisign.pub).

Once installed, `toleomoja update` replaces the binary with the latest release, and installs it only
after `checksums.txt` verifies against the embedded key (`toleomoja update --check` reports whether
a newer release exists). The [GitHub Action](docs/ci.md) performs the same two checks before it runs
a downloaded binary.

## Quickstart

From nothing to an automated release, in five steps. Run them in a clone of your repository, with
the `gh` CLI or a `GH_TOKEN` able to open pull requests on it.

1. **Install toleomoja**, as above.
2. **`toleomoja init`** writes `.toleomoja.yaml` listing every Go module, the `go.work` joining them,
   and the `/go.work` and `/go.work.sum` lines of `.gitignore`. Review `.toleomoja.yaml`, then commit
   it and the `.gitignore` change. Never commit `go.work` or `go.work.sum`.
3. **`toleomoja repo sync`** writes the release pipeline into `.github/workflows/`: `toleomoja.yml`,
   which toleomoja owns, and `toleomoja-build.yml` and `toleomoja-ship.yml`, which are yours to fill with
   the build of your release files and the publishing of them. Commit and merge the three. See
   [docs/ci.md](docs/ci.md) for the pipeline, its contract and branch protection.
4. **`toleomoja release`**, on an up-to-date default branch, asks which modules to release and at
   which versions, then opens the release pull request from the `toleomoja/release` branch.
5. **Merge the release pull request.** The push to the default branch builds the release, tags
   every module, runs your ship stage and publishes its GitHub Release.

## How a release flows

```
feature pull requests          conventional commits merge into the default branch
        |
        v
toleomoja release               selects modules and versions, opens the release pull request
        |                     (go.mod requires, go.sum, changelogs, .toleomoja/release.yaml)
        v
release pull request CI       builds and tests each planned module against the planned versions of
        |                     its dependencies, level by level, and runs `toleomoja check --release`
        v
merge                         a push to the default branch
        |
        v
plan, build, tag, ship,       builds the release, tags every module in dependency order with a
announce                      draft GitHub Release, runs your ship stage, then publishes the
                              Releases and verifies the versions resolve
```

## Reference

- [Configuration](docs/config.md): `.toleomoja.yaml`.
- [Commands](docs/commands.md): every command and flag.
- [JSON output](docs/json.md): the `--json` envelope and each command's data.
- [Versioning](docs/versioning.md): how versions are suggested, majors and floating tags.
- [CI](docs/ci.md): the reusable workflow and the composite action.
- [Agents](docs/agents.md): teaching coding agents to release with toleomoja.
- [Decisions](docs/adr/README.md): the reasoning behind the release model.
