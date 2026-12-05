# 0022. A polyglot release pipeline for any forge and CI platform

Status: accepted, superseded in part by [0026](0026-the-release-pipeline-is-rendered-into-each-repository.md) (the actions repository), [0028](0028-the-release-pipeline-is-a-job-chain-per-module-over-two-seams.md) (the order of the seams) and [0027](0027-the-tool-is-named-toleo-and-lives-under-a-personal-account.md) (the name).

Date: 2026-12-03

## Context

The tool releases Go multi-module repositories on GitHub. The repositories it is for also hold
TypeScript, and Rust later, next to the Go; a single-product repository is the same flow with one
package. What makes the release a pipeline (a reviewed release pull request, the plan, building
before tagging, draft Releases, a recovery sweep, floating major tags) does not depend on Go. Only
the work of making the repository consistent with versions that do not exist yet, and of proving them
afterwards, does, and it is the part [ADR 0019](0019-go-sum-before-tag.md) added for Go.

## Decision

- **Scope.** A consistent release pipeline for any language and any CI platform, from a
  single-product repository to a monorepo where it orders the dependencies. Go and TypeScript on
  GitHub are supported first; Rust and other platforms are added by contribution. It is a release
  pipeline, not a task runner or a workspace manager: builds stay in the repository's own build stage.
- **A language is a module.** A language adapter implements four stages, and the pipeline calls them
  at fixed points:
  - *prepare*, in the release pull request: stamp the planned versions, rewrite the requirements on
    sibling packages and refresh the integrity or lock data, so the tree is consistent with versions
    that do not exist yet;
  - *resolve before publish*, in the build stage: let a build resolve planned versions that are not
    published;
  - *verify*, after the release is public: prove the released version resolves through the channel
    consumers use;
  - *check*, in CI: rules that keep the repository releasable.
  Go implements all four (`go.mod` and `go.sum` rewriting, the seeded proxy, `GOPROXY=direct`
  verification, the guardrails). A `generic` language is a folder versioned only by its tags and
  implements none of them. TypeScript and Rust sit between. The contract is drawn from Go, generic
  and TypeScript together, so it is neither as wide as Go nor as narrow as generic.
- **Configuration is data, composition is internal.** Each package states `language` and
  `distribution`. `distribution` is how consumers get it: `registry` (the ecosystem's registry),
  `assets` (the Release's files) or `tag` (the git tag only). The pair selects which stages run and
  which verification applies; a language gives each a default, and reads its manifest where the
  manifest says (npm `private`, Cargo `publish`). `fetchable` is replaced by `distribution`. Which
  strategies a pair runs is a registry in code, not something a configuration composes.
- **A forge and a CI platform are separate seams.** The forge is pull requests, Releases and their
  assets, with the capabilities it declares (a draft Release is one); the CI platform is the
  generated pipeline and its permission and token model. GitHub implements both. What is consistent
  across platforms is the model, not the files: the phases plan, build, tag, ship and announce, the
  plan file, conventional-commit versioning, the JSON interface and the recovery sweep.
- **The interfaces are drawn from what exists.** The language contract comes from Go, generic and
  TypeScript, and the platform contract from GitHub; the platform contract stays experimental until a
  second platform exists. Each interface ships a contract test every implementation passes. New
  languages and platforms are packages in the repository, registered in one place; there is no
  plugin protocol.
- **The action and the reusable workflows live in their own repository,** `actions`, as the lydite
  actions do. A composite `setup` action installs the tool: it resolves the newest release within the
  actions' own major, downloads it with retries (up to three attempts for a transient status, none for
  a 404), verifies the minisign signature of `checksums.txt` and then the archive's checksum, and only
  then runs it. Callers pin the floating major. Before the tool is 1.0 callers pin the exact tag, as a
  v0 has no floating tag. The actions repository releases itself as a `generic` package.
- **The name.** The tool, its organisation, its binary, its configuration file and its generated files
  share one name, `toleomoja`, so the GitHub organisation, the module path and the action path agree.
  The first release of the tool is made by hand, signed with the release key, and followed at once by
  a release through the pipeline that exercises it.

## Alternatives considered

- **Policies named in the configuration** (`GoBinaryModule`, `GoLibrary`): the names fuse language
  and distribution, so they multiply with every language, and listing strategies makes the machinery
  public configuration whose order is ambiguous.
- **`artifact: binary | library`:** it describes the thing, not what the consumer does, and has no
  place for a package consumed by tag alone.
- **Action and workflows in the tool's repository:** one version pin, but every caller needs the
  tool's ref plumbing, and a v0 tool cannot be pinned by a floating major.
- **A plugin protocol for languages:** a versioned wire contract before there is a second implementer.
- **A nightly end-to-end repository:** effort out of proportion to a repository released this
  often; it is added if it proves its value.

## Consequences

- [ADR 0021](0021-build-before-tag-draft-releases-one-shot-module-versions.md)'s decision that the
  tool is Go-only is superseded; its pipeline and its one-shot versions stand.
- A package of any language is released by the same pull request, plan, tags and Releases, and
  `toleomoja repo sync` generates one pipeline for all of them.
- The tool is GitHub-first by design. A second platform is a new implementation of the platform
  seam, not a change to the model.
- A vanity-path Go module the go command cannot resolve fits none of the three distributions
  cleanly; it is settled when such a repository adopts the tool.
