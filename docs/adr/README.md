# Architecture decision records

Each record states one decision that shapes toleo, the alternatives considered, and its
consequences. Records are numbered and named `NNNN-<kebab-title>.md`. A decision that replaces
another is recorded as a new ADR that supersedes it.

| ADR | Title | Status |
|---|---|---|
| [0001](0001-build-our-own-engine.md) | Build our own engine | accepted |
| [0002](0002-release-pr-carries-final-go-mod.md) | Release mechanics: the release pull request carries the final go.mod | accepted, superseded in part by [0032](0032-release-tidies-the-go-modules-and-a-bot-app-cleans-up-go-work.md) |
| [0003](0003-toleo-yaml-schema-v1.md) | `.toleo.yaml` schema v1 | accepted |
| [0004](0004-discovery-explicit-list.md) | Discovery: explicit list | accepted |
| [0005](0005-dependents-policy.md) | Dependents policy | accepted, superseded in part by [0034](0034-releases-have-a-channel-and-a-base.md) |
| [0006](0006-release-token-per-repository-github-app.md) | Release token: a per-repository GitHub App | superseded by [0020](0020-no-github-app-an-optional-token.md) |
| [0007](0007-versioning-below-1-0.md) | Versioning below 1.0 | accepted |
| [0008](0008-major-v2-plus-is-automated.md) | Major v2+ is automated | accepted |
| [0009](0009-initial-release.md) | Initial release | accepted |
| [0010](0010-pre-release-channels-deferred.md) | Pre-release channels deferred | superseded by [0034](0034-releases-have-a-channel-and-a-base.md) |
| [0011](0011-squash-merge-attribution.md) | Squash-merge attribution | accepted |
| [0012](0012-release-notes-and-zero-manual-steps.md) | Release notes and zero manual steps | accepted, superseded in part by [0021](0021-build-before-tag-draft-releases-one-shot-module-versions.md) |
| [0013](0013-toolchain.md) | Toolchain | accepted |
| [0014](0014-libraries.md) | Libraries | accepted |
| [0015](0015-agentic-integration-through-agentic-toolkit.md) | Agentic integration through agentic-toolkit | accepted |
| [0016](0016-machine-interfaces.md) | Machine interfaces | accepted |
| [0017](0017-self-release-by-dogfooding.md) | Self-release by dogfooding | accepted, superseded in part by [0021](0021-build-before-tag-draft-releases-one-shot-module-versions.md) and [0026](0026-the-release-pipeline-is-rendered-into-each-repository.md), restored in part by [0029](0029-the-forge-follows-the-release-flow-and-toleo-builds-itself-from-source.md) |
| [0018](0018-architecture.md) | Architecture | accepted |
| [0019](0019-go-sum-before-tag.md) | go.sum before the tag | accepted |
| [0020](0020-no-github-app-an-optional-token.md) | No GitHub App; an optional token | accepted, superseded in part by [0032](0032-release-tidies-the-go-modules-and-a-bot-app-cleans-up-go-work.md) |
| [0021](0021-build-before-tag-draft-releases-one-shot-module-versions.md) | Build before tag, draft releases, one-shot module versions | accepted, superseded in part by [0022](0022-a-polyglot-release-pipeline-for-any-forge-and-ci.md) and [0028](0028-the-release-pipeline-is-a-job-chain-per-module-over-two-seams.md) |
| [0022](0022-a-polyglot-release-pipeline-for-any-forge-and-ci.md) | A polyglot release pipeline for any forge and CI platform | accepted, superseded in part by [0026](0026-the-release-pipeline-is-rendered-into-each-repository.md), [0028](0028-the-release-pipeline-is-a-job-chain-per-module-over-two-seams.md) and [0027](0027-the-tool-is-named-toleo-and-lives-under-a-personal-account.md) |
| [0023](0023-actions-repository-contract-and-first-releases.md) | The actions repository's contract with the tool, and the first releases | accepted, superseded in part by [0026](0026-the-release-pipeline-is-rendered-into-each-repository.md) and [0029](0029-the-forge-follows-the-release-flow-and-toleo-builds-itself-from-source.md) |
| [0024](0024-typescript-lockfiles-are-edited-not-regenerated.md) | TypeScript lockfiles are edited, not regenerated | accepted, superseded in part by [0034](0034-releases-have-a-channel-and-a-base.md) |
| [0025](0025-a-go-module-distributed-as-assets-is-not-resolved-by-the-go-command.md) | A Go module distributed as assets is not resolved by the go command | accepted, extended by [0031](0031-a-go-module-served-through-a-mirror-is-a-registry-module.md), superseded in part by [0032](0032-release-tidies-the-go-modules-and-a-bot-app-cleans-up-go-work.md) |
| [0026](0026-the-release-pipeline-is-rendered-into-each-repository.md) | The release pipeline is rendered into each repository | accepted, superseded in part by [0028](0028-the-release-pipeline-is-a-job-chain-per-module-over-two-seams.md) and [0029](0029-the-forge-follows-the-release-flow-and-toleo-builds-itself-from-source.md) |
| [0027](0027-the-tool-is-named-toleo-and-lives-under-a-personal-account.md) | The tool is named `toleo` and lives under a personal account | accepted |
| [0028](0028-the-release-pipeline-is-a-job-chain-per-module-over-two-seams.md) | The release pipeline is a job chain per module over two seams | accepted, superseded in part by [0029](0029-the-forge-follows-the-release-flow-and-toleo-builds-itself-from-source.md) |
| [0029](0029-the-forge-follows-the-release-flow-and-toleo-builds-itself-from-source.md) | The forge follows the release flow, and toleo builds itself from source | accepted |
| [0030](0030-a-command-only-one-language-has-lives-under-that-language.md) | A command only one language has lives under that language | accepted |
| [0031](0031-a-go-module-served-through-a-mirror-is-a-registry-module.md) | A Go module served through a mirror is a registry module | accepted |
| [0032](0032-release-tidies-the-go-modules-and-a-bot-app-cleans-up-go-work.md) | Release tidies the Go modules, and a bot app cleans up go.work | accepted |
| [0033](0033-a-forced-release-re-releases-an-unchanged-module.md) | A forced release re-releases an unchanged module | accepted |
| [0034](0034-releases-have-a-channel-and-a-base.md) | A release has a channel and a base | accepted |
| [0035](0035-a-release-from-another-branch-runs-the-default-branchs-workflow.md) | A release from another branch runs the default branch's workflow | proposed |
| [0036](0036-the-release-plan-tells-the-ship-stage-the-channel.md) | The release plan tells the ship stage the channel | accepted |
