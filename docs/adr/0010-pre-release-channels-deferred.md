# 0010. Pre-release channels deferred

Status: superseded by [ADR 0034](0034-releases-have-a-channel-and-a-base.md).

Date: 2026-12-01

## Context

Pre-release versions such as `v1.2.0-rc.1` let consumers try a release before it is final. A full
channel workflow — release candidates promoted to final, per-channel branches — touches planning,
tagging, notes and the release pull request.

## Decision

The version model accepts pre-release semantic versions: toleo parses, orders and preserves
them. Schema v1 has no channel workflow; toleo does not create or promote pre-releases.

## Alternatives considered

- **Build channels into v1.** Rejected: it multiplies the cases every part of the release flow has
  to handle before the stable flow is proven.
- **Reject pre-release versions.** Rejected: a repository with existing pre-release tags could not
  adopt toleo, and adding channels would mean changing the version model.

## Consequences

- Existing pre-release tags are read correctly when finding a module's current version.
- A channel workflow can be added later as its own decision without changing the version model.
