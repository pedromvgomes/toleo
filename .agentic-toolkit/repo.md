# Toleo

The `pedromvgomes/toleo` repo: a release tool for multi-module Go monorepos — independent versions
per module, conventional-commit release pull requests, and dependency-ordered tagging.

## Layout

- Nothing at the repository root builds: all code lives under `source/`.
- `source/toleo` is the one Go module, with its own `go.mod` and `go.sum`. Its declared path is
  the repository, `github.com/pedromvgomes/toleo`, not the directory, so imports read
  `github.com/pedromvgomes/toleo/internal/...`. The toolchain therefore cannot `go install` it;
  toleo ships as signed release binaries. Run Go commands from that directory, or with
  `go -C source/toleo`.
- `source/toleo/cmd/toleo` is the binary: a shell that builds the App and exits with its code.
- Everything else lives under `source/toleo/internal/`. toleo is a tool, not a library, and no
  other module may import its packages, not even by mistake. `internal/app` builds the App on
  `go.vipengele.org/cli` (the framework gt uses) with `version` and `update`. A new command is a
  `spec.Command` added there, or in a package of its own under `internal/`.
- `internal/output` is how a command prints its result: a versioned JSON envelope (`SchemaVersion`)
  behind `--json`, a `Printer` for human or JSON output, a typed `Error` with stable codes, and an
  `Effects` helper whose `DryRun` records what `--dry-run` would do instead of doing it. Commands
  add `JSONFlag` and `DryRunFlag` and read them with `PrinterFor` and `EffectsFor`. Each command's
  data is part of the JSON interface, so changing its shape bumps `SchemaVersion`.
  `RedactURLs` cuts the URLs of a text to what holds no credential, for the go command's
  diagnostics and the dry-run diffs of `release`.
- `internal/git` is how toleo reaches a repository: a `Git` interface (tags, log, file and tree
  reads, `ListTree`, branches, fetching, tagging, pushing, moving a floating tag, restoring paths, status)
  implemented by running the `git` binary through an injectable `Runner` (`RunGit` runs it in the
  C locale, so callers can match its English diagnostics). `git.FS(g, rev)` is an
  `fs.FS` over a revision, built from `ShowFile` and `ListTree`. Callers depend on the interface; tests use `internal/git/gittest`, which has an
  in-memory `Fake` and a helper that builds a real temporary repository. The contract test there
  holds the two to the same behaviour, so a change to one is a change to both.
- `internal/language` is the contract between toleo and a module's language: a `Loader` (`Name`,
  `Distributions`, `Load(fsys, config.Module)`) returns a `Loaded` with the module's name, the `Root` its
  requirements resolve in (the TypeScript workspace root; empty for Go and generic), manifest
  version and path, sibling requirements (`Require{Name, Version, Exact, Indirect}`), the pinned
  major, the default distribution, the Go-only `GoVersion` and `Replaces` and the `Toolchain{Name,
  Version}` its stages need (Go reports `go` at the go directive's version; TypeScript and generic
  report none, and `languagetest.Run` checks a loader's `Fixture.Toolchain`). `RegisterLoader`
  replaces any loader of the same name. It imports only `config`, `git` and `output`. Three optional
  interfaces of a loader, found by a type assertion, say what a new version leaves behind: `Admitter`
  (whether a requirement admits a version, asked with `Admits`), `PrereleaseRequirer`
  (whether a requirement needs a pre-release once pinned to one, asked with `RequiresPrerelease`) and
  `Excluder` (the excluding requirements of workspace packages that are no TypeScript modules,
  and those of installed packages that the release leaves unmet, marked `Installed`,
  `ExcludedRequires`). A loader with none, as Go and generic are, admits every version and needs the
  pre-release it is pinned to. It also holds the violation ids that more than one `Check` stage
  reports, with `Stable` and `PrereleaseDetail` (`prerelease.go`). `internal/language/gomod` is the Go
  loader (a leaf: it imports `language` and `x/mod`, so in-package tests of the stage packages can
  register it), and `internal/language/languagetest` has the loader contract suite (`Run`), `Use`,
  which registers loaders (and the stages of a loader that is also `Stages`) for one test, and a stub
  language with no manifest, major 0 and no-op stages. `Stages` (`Prepare`, `Resolve`, `Verify`,
  `Check`, registered with `RegisterStages`) is what a language does at each stage of a release. A
  stage is given only its own language's `Unit`s with their effective distribution, an `fs.FS` and
  the `config.Config`, never a workspace, so `language` imports neither `workspace`, `checkcmd` nor
  `publish`; it does nothing for a distribution it does not serve. `Prepare` returns a `Session`
  holding one release; `PrepareRequest` also carries `Run` (the tool runner), `Getenv`, `TempDir` and
  `Files` (the files the release commit holds under a directory, so an untracked or ignored file is
  not part of the release) and `Tracked` (whether git tracks a path at the release base; nil means
  none; the Go `Pin` stage adds versioned `replace` lines to a tracked `go.work`, and the TypeScript one
  leaves alone a package that is no TypeScript module when its `package.json` is untracked). `Pin(staged)` rewrites the manifests and sibling requirements, plus
  whatever the language's tool then rewrites to keep them consistent, before the
  workspace is reloaded, and `Seal(level, tree)` writes one level's integrity and lock data from a
  `Tree` snapshot (for Go it rewrites the hashes of the go.sum lines of sealed versions that are
  already there and inserts and removes none: `go mod tidy` decides which lines a go.sum holds). `languagetest.RunStages` is the stage half of the contract suite.
  `internal/language/golang` is the Go stages: it holds what moved out of `release` (go.sum
  sealing), `initcmd` (the seeded proxy and `GOFLAGS`, `GOPROXY`, `GONOSUMDB`), `publish` (resolving
  and building released versions) and `guard` (the guardrails as `Check`); `gosum`, `modrewrite`,
  `major` and `guard` stay where they are, and `golang` reaches them. The Go `Pin` stage also runs
  `go mod tidy` (`tidy.go`) for each releasing module, level by level, with `GOWORK=off`, a seeded file
  proxy, a private module cache and one 20-minute deadline, and tidies only files tracked at the release
  commit. It reports guardrail violations before tidying, and refuses a module that requires an
  `assets`-distribution module, a tidy that adds `go.sum` lines under a releasing module's path, and a
  `GONOPROXY` or `GOPRIVATE` that covers a releasing module the go command resolves (a `registry`
  one). `assets` units are tidied too, and the go command resolves none of them. A command only one language has is a group mounted at the root as `toleo <language>`; `internal/app` mounts Go's by calling `golang.Commands()` directly, so a language has no command-group contract to implement, and only Go has a group, `toleo go`, whose `mirror export --module <dir> --out <dir>` (`mirror.go`, `commands.go`) writes the files of a module's planned release, the ones `gosum` hashed (the module directory at the release commit through `git archive`, plus the root `LICENSE` when the directory has none), for the module's mirror repository; it refuses with `plan`, `git`, `usage` or `drift`. `internal/language/generic` is
  the `generic` language, a folder with no manifest: its loader names the module after its directory
  and returns no requirements, no manifest and major 0 (every major admitted, never a migration),
  with `tag` as the default distribution and `assets` the other, and every stage returns nothing.
  `internal/language/typescript` is the `typescript` language of npm, pnpm and yarn (v1 and berry)
  workspaces: `Load` reads a package's `package.json` (name required, `private` choosing the `tag`
  default over `registry`, requirements only on sibling packages, exact only for a bare version,
  major 0), finds the workspace root and identifies the manager by its single lockfile, and
  `Discover` expands the root's workspace globs for `toleo init`. It is an `Admitter`, a
  `PrereleaseRequirer` and an `Excluder` with npm's range rules (`semver_range.go`), except that yarn reads an empty specifier
  and `*` as ranges, which exclude pre-releases, and everything admits in a pnpm workspace.
  Its `Pin` edits the `version` and the sibling specifiers textually (`edit.go` finds the byte spans
  of the JSON values), moving a range that excludes the sibling's version, in packages that are no
  TypeScript modules too, and its
  `Seal` runs once, at the first level with a package, editing the workspace's lockfile in place
  (`lock_npm.go`, `lock_pnpm.go`, `lock_yarn.go`) with no package manager: ADR 0024. In an npm or
  berry lockfile it also drops the registry copy of a sibling that a moved requirement leaves.
  `ExcludedRequires` runs `Pin` and `Seal` without writing and compares the npm lockfile before and
  after (`unmetByNPM`) to list the installed packages left on a version they exclude. Resolve does
  nothing, Verify looks a `registry` package up on its registry, and Check (`check.go`) refuses a
  stable version that requires a sibling's pre-release. A `config.Module` records `DistributionDeclared` so that a language whose
  default depends on the manifest supplies it only when the entry names none.
  `internal/app` registers the Go, generic and TypeScript loaders and stages.
- `internal/workspace` builds the module graph from the configuration and each module's manifest:
  `Load` loads each module through the loader of its language and links modules of the same
  language and `Module.Root` by `Module.Name` (the module path for Go, a `/vN` suffix included), `Levels` orders them for release
  and names the cycle when there is one, `Dependents` and `Requirements` follow edges transitively (the dependents and the requirements of a
  module, by directory), `Validate`
  checks `bump_on` against direct edges, `Module.Major` is the major the loader says the name pins
  (for Go 1, or the `/vN` suffix; 0 for a language whose names pin none), and `Scan` finds the
  `go.mod` files in a tree. A module whose language has no loader fails to load. It works
  over an `fs.FS` and never touches git.
- `internal/initcmd` is `toleo init`: it writes `.toleo.yaml` (listing every Go module) when the
  repository has none, writes the `go.work` joining the configured modules, and keeps `/go.work`
  and `/go.work.sum` in `.gitignore`, except that a tracked `go.work` and its `.gitignore` lines
  are left alone, and it fails rather than guess when git cannot say whether the file is tracked. `--dry-run` prints what it would write, `--check` fails when
  a file is out of date. It never writes `.agentic-toolkit.yaml`. `--release`
  writes none of that: it asks each language's `Resolve` stage for the environment (for Go
  `GOWORK=off`, and `GOFLAGS`, `GOPROXY` and `GONOSUMDB` with a file-based module proxy seeded with
  the planned versions of `.toleo/release.yaml`, at a location the Go `Resolve` stage chooses) and emits it by appending to the file `GITHUB_ENV`
  names, or as `export` lines when it is unset. The `go.work` holds Go modules only.
- `internal/graphcmd` is `toleo graph`: a read-only view of the workspace built with
  `internal/workspace` — each module's path, `go` version, toolchain, tag prefix, level and direct
  requirements (with `bump_on`), plus the modules grouped by level — in human and `--json` form.
- `internal/commits` is a pure parser for Conventional Commits 1.0 messages: `Parse(subject, body)`
  returns a `Message` (type, scope, breaking flag, description, `Footer`s). A header that does not
  match the grammar yields `Conventional: false` rather than an error. Only the header and the
  body's last-paragraph footers count; a squash commit's bullet list is ignored. It does no I/O.
- `internal/version` is the pure version arithmetic: `Suggest` maps `commits.Message`s to the
  largest `Bump` (none, patch, minor, major), `Next` applies a bump to a semver (with the 0.x and
  pre-release rules), `Core` drops a version's suffixes, `Target` is the stable version a bump leads
  to from the last stable one without going below a floor, `Initial` gives a never-released module its first version, `Validate` checks
  that a proposed version is valid semver and greater than the current one, and `NeedsMigration`
  reports whether it enters a major of 2 or higher, which changes the module path. `Channel` is
  `Stable`, or `Beta` for a version with a pre-release suffix of any kind, `NextBeta` gives the
  pre-release of a version that follows the latest release and is not among the taken versions, and `StableAbove` reports whether a
  module's tag names a stable version higher than a given one. It does no I/O.
- `internal/history` reads git through `git.Git`: `Collect` gives every workspace module its latest
  release tag within the major its name pins (a Go `/vN` path takes only vN tags; no suffix
  takes v0 and v1; major 0 takes any) and the commits since. A pre-release tag whose commit is not in
  the history of the head is ignored, in any major; a stable one counts wherever it is. `Taken` holds
  the versions of all the module's tags, the ignored ones and those of any major included. A module with none within its major
  starts after the latest tag of an earlier major, else at a bootstrap start or at the first commit
  adding its manifest (its directory when the language has none). It also gives the last stable tag,
  version and the commits since (`Stable`, `StableVersion`, `SinceStable`), which differ from the
  latest ones only for a module on a beta, bar `SinceStable`, which also differs when a module with
  no tag in its major starts after a beta of an earlier one. A beta's own release commit is left out
  of both commit lists.
  `LeaveOutReleaseWrites`, which
  `Collect` runs, removes from the files of a commit that touches `.toleo/release.yaml` the plan and each
  file the plan as of that commit records under `written`, unless the commit deletes it or its blob
  differs from the recorded one; `History.ReleaseWrites` keeps what was removed, by SHA. It decides
  nothing else about what those commits mean.
- `internal/plan` is the pure change detection: `Compute` takes the workspace, the configuration and
  a `history.History` and returns, per module, whether it changed, which changed modules affect it
  through requires, whether it cascades, and its suggested next version. `MajorMigration` is set when that version enters a major of 2 or
  higher that the module name does not pin yet, and never for a module that pins none. Every
  file `history` lists in a commit counts for its innermost module (`Owner`). `Target` is the stable
  version a module leads to (from `SinceStable`, never below the core of the latest release).
  `ComputeForced` also takes the channel and the forced modules: under `version.Beta` the next
  version is `version.NextBeta` of the target, and under `version.Stable` a module on a beta
  `Promotes`, releasing whether or not it changed. It does no I/O.
- `internal/planfile` is the release plan a release pull request carries at `.toleo/release.yaml`
  (`FileName`, `SchemaVersion`): `Read` parses it from an `fs.FS` (`IsNoPlan` tells a missing file
  from a bad one) and `Parse` from bytes, `Write` renders it in a stable order so equal plans give equal bytes, `Validate`
  checks it against a `workspace.Workspace` (a release's reason is `changed`, `cascade`, `promotion`,
  `override` or `joined`), and `Pending` returns the releases whose tags are not yet in a given tag list. Its optional
  `written` list names the files the release writes outside the modules it releases, each with its git
  `blob` hash, except a lockfile, which has none. It does no git I/O.
- `internal/prompt` asks the release questions through the `Prompter` interface (`ConfirmVersion`,
  `EditNotes`, `Confirm`, `SelectModules`). `ConfirmVersion` takes a `Version` (current, last stable,
  floor, suggestion, whether the answer has to be a pre-release, and the taken versions), whose `Check` is
  the one judge of an answer: `Interactive` asks again for what it refuses, and `release` turns its
  error (`ErrStable`, `ErrTaken`) into a step. `New` returns the `huh`-based `Interactive` prompter when
  stdin is a terminal and `--yes` is not set, drawing on stderr so stdout carries only the result,
  and `Scripted` otherwise, which answers from `ScriptedAnswers` (flags) and errors naming the flag
  that would have answered a question it has no answer for. `Scripted` also has `ConfirmMigration`, found by a type assertion rather than declared on
  the interface, which `--migrate` (`ScriptedAnswers.Migrate`) answers for the named modules.
- `internal/statuscmd` is `toleo status`: a read-only view of what every module would release at
  HEAD (current, last stable, next and next beta version, bump, level, and whether it changed,
  cascades, is affected or is promoted),
  built from `internal/workspace`, `internal/history` and `internal/plan`; `--json` carries
  `major_migration` for a module that crosses into a new major. `--since` starts every
  module's history at one revision, `-v` lists the commits of changed modules, `--json` prints
  the envelope.
- `internal/checkcmd` is `toleo check`, the CI gate: it runs every registered `Check` and exits
  non-zero when a `Finding` has severity `Error`. The workspace checks always run; the
  release-branch checks run on the branch the configuration's `release.branch` names, or on any
  branch with `--release`. Another package adds a check with `checkcmd.Register`, which replaces a
  check of the same id, so registering twice runs it once; the `Context` carries the working
  `Dir` and `LookupEnv`, and `internal/app` registers `pipeline-drift` and `ship-contract` (both
  `Release` checks; `ship-contract` reports the planned, untagged pre-releases and stable versions of
  an older line that
  `githubactions.ShipRefusal` refuses). `changed-not-planned` also reports, under a plan with no
  pre-release, a module on a beta that is neither released nor skipped. It leaves out the
  commits that touch `.toleo/release.yaml` (those in `History.ReleaseWrites`), for the modules the plan releases only: they hold what the
  release wrote in a module, which would cascade from one that only joined. Each finding has
  a stable id, so ids are part of the `--json` interface. The built-in `release-guardrails` check
  runs each language's `Check` stage and keeps `go-directive-lower` out when the workspace check
  already reports it.
- `internal/guard` is the release guardrails over each module's `go.mod`: `Check` is pure (values
  in, `Violation`s out) and flags replace directives, local paths, pseudo-versions, unreleased or
  stale workspace dependencies, a release whose major disagrees with its module path
  (`major-path-mismatch`), a lower `go` directive than a dependency's, and a stable version that
  requires a sibling's pre-release (`prerelease-dependency`). It judges Go modules only
  and imports no command: `internal/language/golang` calls it from the Go `Check` stage, which the
  Writer, `publish`, `verify` and `check` reach through the stage registry. Each finding carries the
  violation's id.
- `internal/verifycmd` is `toleo verify`: a read-only, network-free check that HEAD is consistent
  with the existing tags. It reports the violations of each language's `Check` stage, resolves each exact workspace
  require against the tags that exist, lists the modules changed since their latest tag, and gives
  the order a plain release would tag them in, promoted modules included. It exits non-zero (code `failed`) on a violation or an
  unresolved require; `--json` prints the envelope.
- `internal/execcmd` is `toleo exec -- <command>`: it runs the command in each selected module's
  directory in `workspace.Levels` order, sequentially or, with `--parallel` (`--jobs` bounds it),
  concurrently within a level. A level with a failing module is the last level that runs.
  `--planned`, `--changed` and `--module` select the modules and are mutually exclusive; `--dry-run`
  lists what would run, and `--json` prints the envelope.
- `internal/notes` is the pure release-notes and changelog text: `Generate` groups a module's
  `commits.Message`s into a `Section` (Breaking, Features, Fixes, Other; a breaking commit appears
  under Breaking only), `Section.String` renders it, and `Prepend` and `Extract` write and read a
  version's `## ` section of a `CHANGELOG.md` (`Extract` returns `NotFoundError` as a value). It
  reads no files and runs no git commands.
- `internal/modrewrite` pins the workspace requires of a release plan, for Go modules only (the Go
  `Pin` stage calls it): `Rewrite` returns a `Change`
  (file, before, after) per `go.mod` whose requires of releasing modules differ from the planned
  versions, editing only the version so comments and formatting survive, and `Apply` writes them
  through `output.Effects` to a `WritableFS`, so `--dry-run` changes nothing. `AddWorkReplaces`
  and `RemoveWorkReplaces` edit the versioned `replace <module> <version> => ./<dir>` lines of a
  `go.work`.
- `internal/forge` is how `release` and `publish` reach a code forge: a `Forge` interface shaped by
  the release flow, not by GitHub's API (ADR 0029). Pull requests are `FindOpenPR`, `CreatePR`, `UpdatePR` and
  `MergePR(number, headSHA, method)`, which merges only while the head is `headSHA` (`ErrHeadMoved`
  otherwise, `ErrNotMergeable` when the forge refuses, and an empty `headSHA` is refused); a release is `FindRelease` (which reports `Final`), `StageRelease`, `AttachAsset`
  (which replaces a same-named asset), `FinalizeRelease` and `PublishRelease` (create already
  final in one step). Those last three release calls (`StageRelease`, `FinalizeRelease` and
  `PublishRelease`) take `Marks{Prerelease, Latest}`, which takes effect when the release is final:
  it is the latest one only when `Latest` is set and `Prerelease` is not. `Capabilities` declares what a forge can do, a draft Release being one.
  `publish` calls the same steps on every forge and never branches on a capability: what staging
  and finalizing mean on a forge without drafts is that implementation's business. `ErrNotFound`,
  `ErrUnauthorized`, `ErrHeadMoved` and `ErrNotMergeable` are the errors, and `AssetName` is the name a forge stores an attached
  asset under. `internal/forge/forgetest` has the in-memory `Fake` (`NewFake`, `WithoutDrafts`,
  with `Fail`, `Calls`, `CallsTo`, `PRs`, `Releases` and `Asset`) and `Run`, the contract suite
  every implementation passes; it takes a `testing.TB`, so a recorder can watch it fail. It checks
  which release is the latest only for a forge that also has `LatestTag() string`.
- `internal/github` is the GitHub implementation: `REST` (`NewREST`) implements `forge.Forge` over
  the REST API. `FindRelease` looks a release up by tag through the list endpoint, which shows a
  draft only to a token with push access, so a read token sees a draft as missing, which `Plan`
  treats as unfinished. `StageRelease` creates a draft, `FinalizeRelease` publishes it and
  `AttachAsset` deletes the same-named asset before it uploads. `MergePR` merges through the
  merge endpoint with the head SHA as its guard, mapping a moved head to `ErrHeadMoved`. `ResolveRepo` takes the repository
  hint the CI platform reports as a plain value (else the origin remote), and `ResolveToken`
  (`GH_TOKEN`, `GITHUB_TOKEN`, else `gh auth token`) takes its environment as an argument. Callers depend on `forge.Forge`; tests use
  `internal/github/githubtest`, an httptest emulator of the endpoints `REST` uses (`New`, `Fail`
  per endpoint, `HideDrafts`, `Requests`, `Asset`), which `REST` passes the contract suite over.
- `internal/platform` is how commands reach the CI system they run in, an experimental interface
  (ADR 0028): `Repository`, `RunURL`, `TempDir` (each reports whether the platform provides it) and
  `ExportEnv(vars, effects)`, which appends the variables to the channel that carries them to the
  following steps and returns that target, empty when none is configured. It reads no forge
  credential: `GH_TOKEN` and `GITHUB_TOKEN` stay in `github`. `internal/platform/githubactions` is the
  one implementation, built per command run from `inv.Env.LookupEnv` (`New`), gated on nothing and
  the only place `GITHUB_ENV`, `GITHUB_SERVER_URL`, `GITHUB_RUN_ID`, `GITHUB_REPOSITORY` and
  `RUNNER_TEMP` are read. `language` imports only `config`, `git` and `output`, so `ResolveRequest` carries the runner
  temporary directory as `TempDir`. `internal/platform/platformtest` has the in-memory `Fake`
  (`NewFake(Scene)`) and `Run`, the contract suite every implementation passes. The package also
  holds `Renderer`, `Render(pipeline.Model, RenderInput{SigningKey, Repository}) ([]File, error)`,
  with `File{Path, Mode, Content}` and `Mode` (`ModeManaged` or `ModeScaffold`) and `ManagedMarker`.
  `ScaffoldContract` (3) is the version of the contract between the managed files and the scaffolds,
  and `MinScaffoldContract` (2) the oldest one still current:
  the build and ship scaffolds conclude `success` for every module the plan lists, since the tag,
  ship and announce jobs of a module run only when its previous stage and the same stage of each
  listed requirement succeeded. `ContractLine` the `# toleo-scaffold-contract: N` comment each scaffold carries and `ReadContract`
  reads it back. `githubactions.Renderer` is the GitHub one, rendering `toleo.yml`, the install
  action and the build, ship and validate scaffolds from embedded templates (delimiters `<%` and
  `%>`, since the scripts hold `[[` and `${{`). The build scaffold reports the files it uploaded in
  its `assets` output (a JSON array of `<tag>/<file>`, `[]` for none), and the tag job of a module
  refuses to tag unless the build succeeded and exactly those files arrived. Every job that installs toleo runs `toleo repo
  check` next, a `validate` job calls `toleo-validate.yml` after `release-pr`, and the announce job
  of a module with a toolchain sets it up (`toolchains` maps `go` to a pinned `actions/setup-go`,
  its version read at run time from `toleo graph --json`; an unmapped name is a render error). When `pipeline.bot` is set the
  workflow ends with a `cleanup` job that needs every module's stage jobs, mints a token from the
  App and runs `toleo publish --cleanup`.
  `platformtest.RunRender` is the contract suite of a renderer. Contract 3 is a ship scaffold that
  handles a release's channel and latest: `githubactions.ShipRefusal` refuses pre-releases and stable
  versions of an older line, with the
  code `ship-contract` (`CodeShipContract`), while `toleo-ship.yml` names a lower contract or none,
  and refuses nothing when the file does not exist (ADR 0036).
- `internal/pipeline` is the neutral model of the release pipeline: `FromWorkspace(cfg, ws)` returns
  a `Model{DefaultBranch, Build, Ship, Modules}` whose modules, ordered by path, carry a `Path`, an
  `ID` (the slug of the path, `root` for `.`, a collision between two paths an error), the
  `Toolchain` name its language reports (empty for none) and `Requires`,
  the IDs of every module reached through any chain of requires (`workspace.Requirements`). It
  knows no platform.
- `internal/gosum` computes go.sum hashes for a workspace version before its tag exists. `Archive`
  reads the tree as `git archive` yields it to the go command (the go command archives the tagged
  commit, not a directory, so `x/mod/zip`'s `CreateFromDir` and `CreateFromVCS` are not used),
  `ModuleZip` builds one module's zip from it, and `Hashes` reads the zip and `go.mod` hashes.
  `RewriteSums` rewrites the hashes of the `go.sum` lines of planned versions, inserting none, and `SeedProxy` lays out a
  file-based module proxy (`GOPROXY=file://<dir>`) serving them. `ArchiveWithRunner` takes optional
  literal pathspecs to archive only part of the tree.
- `internal/release` is `toleo release`: `Prepare` decides the release at HEAD (selection,
  versions and notes, from flags or prompts; a module whose requirement does not admit a sibling's
  new version joins, in level order, and cascades its `bump_on` dependents; the suggested version is a
  pre-release where the module will require one; `Result.UpdatedRanges` lists the ranges moved in
  packages that are no TypeScript modules, and `Result.UnmetRequirements` the requirements of installed
  packages left on a version they exclude; `Options.Beta` (`--beta`) makes every release a
  pre-release, refusing a typed stable version and, before the first question, a ship workflow that
  `githubactions.ShipRefusal` refuses; without it, modules on a beta are promoted, with notes since
  the last stable version) and hands it to a `Writer`, which applies it to the
  working tree atomically (the manifests and lock data each language's `Prepare` session pins and
  seals, changelogs and `.toleo/release.yaml`). Its `compute` runs changelogs, migrations, each
  session's `Pin` (for Go this runs `go mod tidy`, restaging files whose staged content changes in the
  scratch repository), a reload of the workspace, each language's `Check`, each session's `Seal` per
  level, one language at a time with Go last (a Go module's zip can hold any file under its
  directory), through a `language.Tree` over a scratch repository, the tree hashes, and the plan file, whose `written` list it takes from
  the staged files that belong to no releasing module (those first staged by a `Seal` are lockfiles). `Open` is the default: on a
  clean, up-to-date base branch (`--base`, else the default branch of `origin`) it resets the
  `release.branch` branch to the base, runs `Prepare` there, commits, force-pushes, and opens or
  updates the release pull request (`PRBody`, `CommitMessage`), then switches back to the base.
  `--no-pr` stops after `Prepare`, leaving the release in the working tree. `--dry-run` records the
  changes, branch moves, push and GitHub writes without making them; a release whose `go.mod`
  files the guardrails reject fails with `CodeGuard`, and a pre-release or older-line version that
  `githubactions.ShipRefusal` refuses fails with `ship-contract` before anything is written. A confirmed version whose major is 2 or higher and differs from
  the module path's major migrates the module: its path gains `/vN`, the module's files and its dependents'
  imports and requires are rewritten, and the dependents are released too. It is confirmed through
  `Prompter.Confirm`, or `--migrate`/`--yes` when scripted; the PR body marks it, and the JSON
  release carries `migrated_from`.
- `internal/publish` is `toleo publish`: the step after a release pull request merges. `Determine`
  reads `.toleo/release.yaml` and, at the release commit (the last commit touching the plan, not
  HEAD), decides which planned versions have no tag yet; it refuses (with a stable `Code`) a plan
  that does not fit the workspace, a release commit `--branch` does not reach, a planned tag that
  sits on another commit, a module whose tree drifted from the plan, or a manifest its language's
  `Check` stage rejects; it loads the workspace at the release commit through `git.FS`. It gives each
  release its `Channel` (`version.Channel`) and `Latest` (stable, with no higher stable tag of the
  module), which are the `forge.Marks` of its GitHub Release, except that a module with `latest: false`
  (`config.Module.NeverLatest`) is never marked latest, while its `Latest` stays as computed. Before `--plan`, `--assets` or a bare run,
  the command refuses a pending release that is not `Latest` with `ship-contract` when
  `githubactions.ShipRefusal` does so for the ship workflow at HEAD; `--plan` and `--assets` refuse
  the unfinished ones too, after `Plan` and before anything is written; `--finalize` does not check.
  A bare `Publish` tags the pending versions on the release commit in `workspace.Levels`
  order, pushes them in one atomic push, then creates the GitHub Release of every planned tag that
  has none, or publishes its draft (a sweep, so a run that failed part way is finished by the next
  one). A module with `float_major` then has its floating major tag (`<prefix>vN`, from v1.0.0 on,
  never for a pre-release) moved to the release commit with a force-push of that one tag; only
  pending releases float, so a failure is not retried by the next run. The moved tags are the
  `floated` field of the JSON data. `--dry-run` records the tags and releases instead of creating
  them.
  The phases split that run so a build can sit before the tag. `--plan` (stage.go) changes nothing
  and reports `pending` (no tag) and `unfinished` (tagged, Release a draft or missing), each entry
  carrying its release `commit`, `channel` and `latest`. `--assets <dir>` tags the pending versions, gives every pending
  and unfinished tag a draft Release with the changelog section as notes, and attaches the files of
  `<dir>/<tag>/`, replacing same-named assets; the `drafts` field lists them, and a directory for
  any other tag is refused with `CodeAssets`. `--finalize` publishes the unfinished Releases (or
  those of `--tags`), creating a missing one published, then floats and verifies; the `published`
  field lists them, and it is idempotent.
  `--module <dir>` (module.go) goes with `--assets` or `--finalize` only and excludes `--tags`: it
  narrows `Result.Releases` to that module's planned release before `Plan`, so the tag step pushes
  the one pending tag and `Finalize` and `Verify` see one module. It refuses with
  `CodeRequirement` (`requirement-untagged`), in a dry run too, while a transitive requirement
  (`workspace.Requirements`) that the plan releases has no tag; a module the plan does not release
  is a successful run with nothing to do, and a path outside the workspace is `usage`.
  `--verify` (verify.go) proves each released version is what consumers get, through the `Verify`
  stage of its language (for Go in `internal/language/golang`): it resolves with
  `GOPROXY=direct`, polled with backoff until `--timeout`, and its downloaded hashes must equal
  the ones computed from its release commit (the module directory and the root LICENSE, zipped as
  the go command does) and the go.sum lines the commit records in the workspace dependents, so a
  module with no dependent is checked too; a mismatch is never retried. For TypeScript
  (`internal/language/typescript`) a `registry` package is looked up on its registry
  (`publishConfig.registry`, else npmjs.org) with the same backoff, `NPM_TOKEN` sent as a bearer
  token to `NPM_REGISTRY` (default npmjs.org) only, and passes when its `gitHead`, if the registry records one, is the release commit; the
  HTTP client and environment are seams on `language.VerifyDeps`, filled from `CommandDeps`. Each
  `verified` entry carries its `language`. `--build` also builds the released
  dependents with a clean module cache and needs HEAD at the release commit. `--verify-only --tags`
  publishes nothing. The result is the `verification` field of the JSON data, absent in a dry run;
  a verification that cannot finish after the push still prints the releases, with the failure as
  `verification.error`. Every go run gets a context bound by `--timeout`; the go command, clock,
  sleep and temp dirs are seams on `CommandDeps`.
  `--cleanup` (cleanup.go) is a phase of its own: it removes the versioned `go.work` replaces of
  released planned versions from a tracked `go.work` through a guarded commit on `toleo/cleanup`,
  opens a pull request and squash-merges it at the head SHA it pushed. It refuses with `CodeCleanup`
  when the diff is not exactly the expected removals, the head moved, the forge refuses the merge, or
  HEAD is detached; it restores `go.work` when a step fails before the branch switches back.
- `internal/repocmd` is `toleo repo sync` and `toleo repo check`: it loads `.toleo.yaml` and the
  workspace, builds the `pipeline.Model` and renders it through a `platform.Renderer` (default
  `githubactions.Renderer`), after gt's split between managed and scaffold files. The workflow
  `toleo.yml` and the install action `.github/actions/toleo/action.yml` are managed: any difference
  from the rendering is `drifted`, and sync rewrites it after a confirmation (`--yes`, else a
  terminal). `toleo-build.yml`, `toleo-ship.yml` and `toleo-validate.yml` are scaffolds, created
  once and then never rewritten or deleted, so they are `ok` whatever they hold, bar one line: the
  `toleo-scaffold-contract` they carry must be from `platform.MinScaffoldContract` to the one their
  rendering names (2 or 3), else they are
  `outdated` (the status's `Problem` names the scaffold and the versions accepted) and their owner
  updates them by hand; their header comments state the contract with `toleo.yml`. `Deps.Drift`
  renders and compares for a workspace already loaded, and the app registers it as the
  `pipeline-drift` release check of `internal/checkcmd`. A manifest that cannot be loaded is a `workspace` error, not drift.
  The repository the rendering is for comes from the platform's `Repository()`, else the origin
  remote through `github.ResolveRepo`; neither is the `repository` error. The signing key is a
  `Deps` field, `app.SigningKey()`, the key line of `internal/app/minisign.pub`. Statuses are `ok`,
  `drifted`, `missing` and `outdated`; `repo check` exits non-zero on any file that is not `ok`, `--dry-run` writes nothing. It works
  on a `FS` seam over the repository root.
- `internal/config` loads and validates `.toleo.yaml`: an unknown or repeated key is an error. Each
  module declares its `language` and may declare its `distribution`; `config.Distributions` lists the
  distributions each language supports, and a pair outside it is an error.
  The optional `pipeline` key (`default_branch` and the additive `stages.build` and `stages.ship`
  `permissions`) is what `internal/pipeline` carries into the rendering, with the opt-in
  `pipeline.bot` (`environment`, `id_variable`, `key_secret`, all required): the GitHub App the
  generated `cleanup` job acts as. Without it no `cleanup` job is rendered.
- Releases are signed with the minisign key embedded from `internal/app/minisign.pub`.
- `docs/config.md`, `docs/commands.md`, `docs/json.md` and `docs/versioning.md` are the user
  reference. A test in `internal/app` (`docs_test.go`) fails when a command or flag of the App is
  missing from `docs/commands.md`, so a new command or flag is documented there in the same change.
  `README.md` carries install and the quickstart, `docs/ci.md` the generated pipeline, its stages, the install
  action and, under "Releasing toleo itself", how toleo releases itself (the `release` environment,
  `MINISIGN_KEY`, the first build and fix-forward), and `docs/agents.md` adopting the toleo
  agentic-toolkit stack.
- `.github/actions/toleo/action.yml` is the install action `toleo repo sync` renders, managed like
  the workflow. For every repository but `pedromvgomes/toleo` it installs a pinned minisign,
  downloads the latest release's archive, `checksums.txt` and `checksums.txt.minisig`, and
  installs the binary only after the signature verifies against the rendered key and the archive
  matches its listed SHA-256; for `pedromvgomes/toleo` (ADR 0029) it builds toleo from the checked-out
  commit with `CGO_ENABLED=0 GOWORK=off go -C source/toleo build`. `internal/distribution` holds
  the tests that guard this repository's pipeline: the committed files equal the rendering, the
  stages' triggers, permissions, pins and gating hold, and the key the download form trusts is the
  one `internal/app/minisign.pub` embeds. `ci-test.yml` lints the workflows, and the action through
  them, with actionlint.
- `install.sh` at the repository root is how a person installs toleo with `curl`: the POSIX-sh script
  `go.vipengele.org/update/installscript` renders from the `update.Config` toleo updates itself with,
  so it verifies `checksums.txt.minisig` against the key `internal/app/minisign.pub` embeds. Never edit
  it by hand: `internal/distribution` fails when it differs from the rendering, and
  `go -C source/toleo test ./internal/distribution -run TestInstallScript -update-install-script`
  rewrites it.
- `.github/workflows/toleo.yml` is the managed workflow `toleo repo sync` renders here: on a pull
  request or push that changes `.toleo/release.yaml`, and on `workflow_dispatch`, a `plan` job
  splits `publish --plan --json` per module, and each module the plan lists runs `build-<id>`
  (the repository's `toleo-build.yml`, which reports the files it uploaded in its `assets` output),
  `tag-<id>` (a check that exactly those files arrived, then `publish --assets --module`), `ship-<id>`
  (`toleo-ship.yml`) and `announce-<id>` (`publish --finalize --verify --module`), each only after
  the one before it and the same stage of every module it requires, both having ended `success`
  (a requirement the plan does not list is not waited for). Only `tag` and `announce` hold
  `contents: write` unless a stage's config adds it, and the optional `TOLEO_TOKEN` is the token of
  `plan`, `tag` and `announce`. `release-pr` runs `check --release` and is never a required check,
  since the workflow does not start on an ordinary pull request. Never edit it by hand; change
  `.toleo.yaml` and run `toleo repo sync`.
- `.github/workflows/toleo-build.yml` and `toleo-ship.yml` are toleo releasing itself:
  `toleo-build.yml` builds the release binaries with goreleaser
  (`source/toleo/.goreleaser.yaml`) at the release commit, before any tag exists, and uploads
  them; `toleo-ship.yml` signs `checksums.txt` with minisign and uploads the signature to the
  draft Release before `announce` publishes it. The root `.toleo.yaml` configures
  `source/toleo` with bare `vX.Y.Z` tags, `float_major`, `language: go` and `distribution: assets`: the module path is
  the repository, so the go command cannot resolve it, and the go.sum, seeded-proxy and
  network-verification steps skip it and a require of it is never bumped. It is still tidied when it
  releases, and a releasing module that requires it is refused.
- `.agentic-toolkit/catalog/` holds the agent tooling this repository publishes:
  `catalog/stacks/toleo.yaml` is the stack, its skill and instruction live in
  `catalog/skills/toleo` and `catalog/instructions/toleo-workspace.md`, and this repository's own
  `manifest.yaml` lists the same stack. `internal/distribution` tests that it is publishable.

## Coverage

The target is 100% statement coverage, enforced by lydite's `coverage.floor: 100` in
`.lydite/config.yml`. Every change ships the tests that keep it there; reach process boundaries
through seams (`app.Deps`, `main.exit`) rather than leaving them untested.

## Governance

- `.gt-repo.yaml` is the source of truth for the governance files. Edit it, then run
  `gt repo sync`; `gt repo check` reports drift. Files headed `Managed by gt` are rendered — never
  edit them by hand. `ci-preflight.yml`, `ci-build.yml` and `ci-test.yml` are this repository's own:
  gt created them once and never touches them again.
- Branch protection and merge settings come from `gt repo settings apply`. Two checks are required:
  `ci-gate` and `lydite/referral`. A referral is cleared with a `/lydite clear` comment on the pull
  request.
- `.lydite/components.yml` declares what lydite builds, tests and scans. Every Go module gets a
  component, and every module directory gets a `gomod` entry under `dependabot:` in `.gt-repo.yaml`.
- Pull requests are squash-merged and the title is the commit message, so it must be a
  Conventional Commit.
