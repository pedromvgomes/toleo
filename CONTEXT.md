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
