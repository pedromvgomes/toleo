# toleo

toleo is a release tool for multi-module Go monorepos. Each module keeps its own version;
`toleo release` proposes the next versions from Conventional Commits and opens a release pull
request that carries the updated `go.mod` files and changelogs; merging it tags every module in
dependency order and publishes its GitHub Release.

Nobody creates a tag or a GitHub Release by hand. A release is `toleo release` followed by
merging the pull request it opens; a tag no release plan produced is a version no changelog records
and whose `go.sum` lines nothing verified.

**Status: under development.**

## Install

On Linux and macOS, on amd64 and arm64, one command installs the latest release:

```sh
curl -fsSL https://raw.githubusercontent.com/pedromvgomes/toleo/main/install.sh | sh
```

The script downloads the archive for your platform, verifies `checksums.txt` against its minisign
signature and the archive against the checksum list, and only then places `toleo` in
`~/.local/bin` and installs the shell completion. It needs [minisign](https://jedisct1.github.io/minisign/)
to check the signature: without it, the script stops before installing anything, unless
`TOLEO_ALLOW_UNSIGNED=1` accepts the checksum alone. `TOLEO_VERSION` picks a release, such as
`v0.1.0`, `TOLEO_INSTALL_DIR` replaces `~/.local/bin`, and `TOLEO_NO_COMPLETION=1` skips the
completion. The script is rendered from toleo's own update configuration, so it trusts the key
`toleo update` trusts.

To install by hand, download the archive for your platform (`toleo_<os>_<arch>.tar.gz`) from the
[GitHub Releases](https://github.com/pedromvgomes/toleo/releases) of this repository, extract
`toleo` and put it on your `PATH`. The module path is the repository rather than the directory, so
`go install` cannot fetch it.

Every release carries `checksums.txt`, the SHA-256 of each archive, and `checksums.txt.minisig`,
its [minisign](https://jedisct1.github.io/minisign/) signature. To verify by hand, check the
signature with toleo's public key, then the archive against the checksum list:

```sh
minisign -V -P RWSuder7AXeLxaLFBGGYsDp3yk7CvbXLGB0LjYNMIbXHPHfMp1c0q/J9 \
  -m checksums.txt -x checksums.txt.minisig
sha256sum --check --ignore-missing checksums.txt
```

That key is the one embedded from
[`source/toleo/internal/app/minisign.pub`](source/toleo/internal/app/minisign.pub). How toleo
releases itself, including its first release, is in
[Releasing toleo itself](docs/ci.md#releasing-toleo-itself).

Once installed, `toleo update` replaces the binary with the latest release, and installs it only
after `checksums.txt` verifies against the embedded key (`toleo update --check` reports whether
a newer release exists). The [GitHub Action](docs/ci.md) performs the same two checks before it runs
a downloaded binary.

## Quickstart

From nothing to an automated release, in five steps. Run them in a clone of your repository, with
the `gh` CLI or a `GH_TOKEN` able to open pull requests on it.

1. **Install toleo**, as above.
2. **`toleo init`** writes `.toleo.yaml` listing every Go module and every workspace package, the `go.work` joining the Go modules,
   and the `/go.work` and `/go.work.sum` lines of `.gitignore`. Review `.toleo.yaml`, then commit
   it and the `.gitignore` change. Never commit `go.work` or `go.work.sum`.
3. **`toleo repo sync`** writes the release pipeline: `.github/workflows/toleo.yml` and the
   `.github/actions/toleo` action that installs toleo, which toleo owns, and `toleo-build.yml` and
   `toleo-ship.yml` in `.github/workflows/`, which are yours to fill with the build of your release
   files and the publishing of them. Commit and merge the four. See
   [docs/ci.md](docs/ci.md) for the pipeline, its contract and branch protection.
4. **`toleo release`**, on an up-to-date default branch, asks which modules to release and at
   which versions, then opens the release pull request from the `toleo/release` branch.
5. **Merge the release pull request.** The push to the default branch builds the release, tags
   every module, runs your ship stage and publishes its GitHub Release.

To try a version before it is final, `toleo release --beta` releases `v1.2.0-beta.1`, then
`v1.2.0-beta.2`, and a plain `toleo release` promotes it to `v1.2.0`. See
[betas and promotion](docs/versioning.md#betas-and-promotion).

## How a release flows

```
feature pull requests          conventional commits merge into the default branch
        |
        v
toleo release               selects modules and versions, opens the release pull request
        |                     (go.mod requires, go.sum, changelogs, .toleo/release.yaml)
        v
release pull request CI       builds and tests each planned module against the planned versions of
        |                     its dependencies, level by level, and runs `toleo check --release`
        v
merge                         a push to the default branch
        |
        v
plan, build, tag, ship,       builds the release, tags every module in dependency order with a
announce                      draft GitHub Release, runs your ship stage, then publishes the
                              Releases and verifies the versions resolve
```

## Reference

- [Configuration](docs/config.md): `.toleo.yaml`.
- [Commands](docs/commands.md): every command and flag.
- [JSON output](docs/json.md): the `--json` envelope and each command's data.
- [Versioning](docs/versioning.md): how versions are suggested, majors and floating tags.
- [CI](docs/ci.md): the generated pipeline, its stages and the install action.
- [Agents](docs/agents.md): teaching coding agents to release with toleo.
- [Architecture](docs/ARCHITECTURE.md): where things live and what must stay true.
- [Threat model](docs/THREAT_MODEL.md): what is trusted, and which risks are accepted. To report a
  vulnerability, see [SECURITY.md](SECURITY.md).
- [Decisions](docs/adr/README.md): the reasoning behind the release model.
