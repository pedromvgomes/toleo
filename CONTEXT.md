# Toleo
A release pipeline for repositories of one or many modules, in any language, on any forge and CI platform.

## Language
**Module**:
A unit of a repository that is versioned and released independently, identified by its directory and released under its own tags, whatever its language. A repository has one or several.
_Avoid_: Package, component, project

**Language**:
The ecosystem a **Module** belongs to; it decides how the **Module**'s manifest is read and how the tree is made consistent with unreleased versions.
_Avoid_: Ecosystem, kind

**Language adapter**:
The implementation of a **Language**: it loads a **Module** and runs the four **Stages**.
_Avoid_: Plugin, driver

**Stage** (of a language adapter):
One of *prepare*, *resolve*, *verify* and *check*, called by the pipeline at a fixed point. Loading a **Module** is not a stage.

**Generic**:
The **Language** of a **Module** that is versioned only by its tags: it has no manifest, dependencies or lockfile and runs no **Stage**.

**Distribution**:
How consumers obtain a **Module**: `registry`, `assets` or `tag`. It selects which verification applies.
_Avoid_: Fetchable, artifact kind

**Mirror**:
A repository that holds one **Module**'s files at its root and is where consumers fetch that **Module** from; its tags carry no tag prefix.
_Avoid_: Split repo, vanity repo

**Language command**:
A command only one **Language** has, run as `toleo <language> …`; the commands that release a repository are never one.
_Avoid_: Plugin command, language flag

**Forced release**:
A release of a **Module** the user names that has no changes since its latest tag, because the tag cannot be reused: a published version is immutable, so the only remedy for a tag whose served files are wrong is a new version.
_Avoid_: Re-release, republish, retag

**Joined release**:
A release of a **Module** made only because the range it requires excludes a sibling's new version, so the repository could not be installed without it.
_Avoid_: Cascade (that is `bump_on`), forced dependent

**Channel**:
Who a release is meant for: *stable*, *beta* or *edge*. The version's pre-release suffix names it, and a version without one is stable.
_Avoid_: Track, stream, pre-release type

**Beta**:
The **Channel** of a reviewed candidate for the next stable version, numbered `1.2.0-beta.1`, `1.2.0-beta.2`, released from the default branch.
_Avoid_: rc, alpha, preview

**Edge**:
The **Channel** of an unreviewed branch, released so it can be tried in a real environment before it is merged. An edge version never counts when another release's version is decided.
_Avoid_: Nightly, snapshot, canary

**Promotion**:
The stable release of a version whose latest release is a **Beta**.
_Avoid_: Graduation, finalizing

**Base**:
The branch a release is made from; the default branch unless the user names another.

**Hotfix**:
A stable patch release from a **Base** other than the default branch, numbered from the versions in that branch's own history. It is not a **Channel**.
_Avoid_: Backport, maintenance release

**Pipeline**:
The generated release workflow of a repository: a chain of jobs (build, tag, ship, announce) for each **Module**, gated by the release plan, in which a **Module** waits for the **Modules** it requires.

**Extension point**:
A stage of the **Pipeline** that toleo calls but the repository owner writes: build, ship and validate. toleo creates each once and never rewrites it; it never builds or tests a **Module** itself.

**Toolchain**:
What a **Language** needs installed to run its stages, reported by the **Language adapter** and set up by the **CI platform**.

**Forge**:
Where pull requests, Releases and their assets live.

**CI platform**:
What runs the generated pipeline, and its permission and token model.

## Flagged ambiguities
**"Module"** — also Go's unit, a Go module being one kind of **Module** here.
Resolution: **Module** is the general concept; write "Go module" when the Go unit is meant. ADR 0022's word "package" means a **Module**.

## Example dialogue
> **Dev:** The docs folder has no manifest. How does it get released?
> **Domain expert:** It is a **Module** of **Language** **Generic**: its tags are its version, its **Distribution** is `tag`, and no **Stage** runs.
> **Dev:** And the tool's own binary, a Go module?
> **Domain expert:** **Language** Go, **Distribution** `assets`: it is released as files on the Release, not through the registry.
> **Dev:** And a Go module whose import path points at another repository?
> **Domain expert:** That repository is its **Mirror**. The go command still resolves the module, so its **Distribution** is `registry`; the repository's ship step fills the **Mirror**, and ADR 0031 names the **Language command** that gives it the files toleo hashed.
