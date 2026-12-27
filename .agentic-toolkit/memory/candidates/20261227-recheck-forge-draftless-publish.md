---
about: "re-checked: a draftless forge's PublishRelease still finalizes the staged release"
saw:
  - source/toleo/internal/forge/forgetest/fake.go
targets: forge-without-drafts-publish-finalizes-staged
verdict: still-true
---

fake.go `PublishRelease` (:301) makes a staged release final when the Fake has no drafts; `Plan`
(publish/stage.go:41) treats not-found or not-Final as unfinished.
