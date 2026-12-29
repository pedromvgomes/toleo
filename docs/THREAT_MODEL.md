# Threat model

Read this before writing, reviewing or triaging code that touches access, secrets, logging, untrusted
input or network exposure. To report a vulnerability, see [SECURITY.md](../SECURITY.md).

Paths under `internal/` are in `source/toleo/`.

## What this is and where it runs

toleo is a command-line tool. A maintainer runs it in a clone to open a release pull request, and the
GitHub Actions pipeline it generates runs it to tag modules and publish their Releases. Nothing listens
on a network. This repository also publishes the signed binary that `toleo update`, `install.sh` and the
pipelines of other repositories install, so what is released here runs there with permission to write.

## What we protect

1. The release signing key, `MINISIGN_KEY`: it decides which binary every toleo installation and every
   generated pipeline accepts.
2. The ability to tag and publish in a repository that uses toleo: the pipeline's token, and
   the user's own GitHub token when they run it.
3. The credentials of the cleanup app, which can bypass branch protection (ADR 0032).
4. The meaning of a release: that a tag holds what its merged release pull request showed.
5. Registry credentials: `NPM_TOKEN`, and those inside a `GOPROXY` or `GOSUMDB` URL.

## Who is trusted

- **The maintainers** of a repository, with everything its release can do.
- **The person who runs or configures toleo**, with their environment and what their account can do.
- **What is merged to the default branch**: its configuration, manifests, release plan and commit messages.
- **The owner's other tools**, such as `gt` and `lydite`, which run in this repository's CI.

Trust in a party does not extend to the content of a change under review. That is untrusted whoever
wrote it, and so are forks, issue text and anything fetched from the network.

## Untrusted input

The read-only commands (`status`, `check`, `graph`, `verify` and `repo check`) may be run on a checkout
nobody has reviewed. They must not run its code, let it make them write outside it, or disclose anything
to a place it chooses.

| Input | Enters at | Before it is used |
|---|---|---|
| A pull request that carries a release plan | `.github/workflows/toleo.yml` | the jobs that install and run toleo start only for a branch of the same repository, with `contents: read` and no secret passed; review of its tree is the trust boundary (ADR 0028) |
| Values from the plan and the configuration, in a generated workflow | `internal/platform/githubactions` | reach a script through `env:`, never as an expression inside `run:` (`TestNoExpressionReachesARunScript`) |
| The files a build uploads | the `tag` job | nothing is tagged unless exactly the files the build reported arrived |
| A downloaded toleo release | the install action, `install.sh`, `toleo update` | the signature of `checksums.txt` is verified first, then the archive's SHA-256, and only then is it installed (ADR 0026) |
| Links in GitHub's answers | `internal/github/rest.go` | a next page on another host is refused, so the token does not follow it |
| A package's `publishConfig.registry` | `internal/language/typescript/verify.go` | `NPM_TOKEN` goes only to the registry `NPM_REGISTRY` names, else npmjs.org, and only over https or to loopback |

## Secrets and releases

- **A stored secret of this repository is used only through a GitHub environment that is protected to
  `main`.** The token GitHub issues to each job is not a stored secret.
- The build stage is given no secret and no write permission, and the configuration refuses one
  (`internal/config/parse.go`).
- `MINISIGN_KEY` is a secret of the `release` environment, and only the signing step reads it
  (`TestSelfReleaseReadsOnlyTheMinisignSecretsAndOnlyToSign`).
- The release signature is for the files the build stage produced, and for nothing else.
- The cleanup job's app token is narrowed to contents and pull requests, and its credentials come from
  the environment `pipeline.bot` names (ADR 0032).
- This repository releases only by merging the pull request `toleo release` opens. No tag or Release is
  made by hand.

## Logs, errors and telemetry

toleo sends no telemetry. In its output, its errors, CI logs and what it posts to GitHub:

- **May be recorded:** opaque internal IDs. An API method that takes an ID assumes it receives an opaque
  one, so that ID is safe to log. Passing an email address, a name or another contact detail as an ID is
  the caller's error.
- **Only redacted:** whole request or user objects.
- **Never:** tokens, keys and other credentials, and contact details, email addresses included.

## Mechanisms to reuse

- **The GitHub token** is resolved only by `internal/github` (`ResolveToken`), and no error carries it.
- **A URL that may hold credentials** is redacted before it is printed: `RedactURLs` in
  `internal/output`. `redactable` in `internal/language/golang/tidy.go` refuses a proxy URL whose
  credentials it cannot cut. `ParseRemoteURL` in `internal/github` never repeats a remote URL.
- **A subprocess** gets an argument list, never a shell string: `internal/git`, `RunGo` in
  `internal/publish`.
- **A value written into a workflow** goes through `yamlScalar` or `exprString` in
  `internal/platform/githubactions/render.go`.
- **An action** in a rendered or release workflow is pinned to a full commit
  (`TestEveryUsesIsPinnedToACommitWithAVersionComment`).

## Accepted risks

| Risk | Why it is accepted | Holds as long as |
|---|---|---|
| A generated pipeline installs the newest toleo release, not a pinned one | a fix reaches every repository without a pull request (ADR 0026) | the signature and the checksum are verified before the binary runs |
| The cleanup job merges a pull request nobody reviewed | the lines it removes would otherwise wait for a person (ADR 0032) | the diff is exactly the expected `go.work` removals, and the merge is bound to the commit toleo pushed |
| CI runs the owner's own tools at moving versions, such as the `gt` workflows at `v5` | they have the same owner as this repository | every third-party action and download is pinned |
| Dependabot's minor and patch updates merge without a person reading them | the waiting period and the checks stand in for one | both stay in place, and a major update needs a person |
| Commit text reaches a changelog, and the pull request and Release made from it, unescaped | odd text there is cosmetic | it is only shown as text |
| `TOLEO_ALLOW_UNSIGNED=1` makes `install.sh` accept the checksum alone | the person installing chose it (`README.md`) | it stays off by default |
| Once added, a dependency is trusted in every job, its install scripts included, even where a job publishes or signs | adding a dependency means vetting it | it was vetted when it was added |

## Judging a finding

1. Does the attacker it needs already hold a trusted position above, without going through a change
   under review? Then it is a correctness bug at most, not a vulnerability.
2. Does untrusted input reach something it can harm, without the handling stated above? Then it is a
   vulnerability.
3. Is its whole harm an accepted risk, under the stated condition? Then it is settled.
4. Is it not covered here? Say so, and judge it on its own.
