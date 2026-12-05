---
about: "where the CI environment variables are read, and why ResolveRequest carries TempDir and ResolveRepo takes a hint"
saw:
  - "source/toleo/internal/platform/githubactions/githubactions.go"
  - "source/toleo/internal/language/stages.go"
  - "source/toleo/internal/github/auth.go"
---

`GITHUB_ENV`, `GITHUB_SERVER_URL`, `GITHUB_RUN_ID`, `GITHUB_REPOSITORY` and `RUNNER_TEMP` are read only in
`source/toleo/internal/platform/githubactions/githubactions.go`, through a `Lookup` built per command run from
`inv.Env.LookupEnv`; an unset and an empty variable are both "not provided". `language` imports only `config`, so
`language.ResolveRequest` in `source/toleo/internal/language/stages.go` carries the runner temp directory as
`TempDir` instead of a platform. `github.ResolveRepo` in `source/toleo/internal/github/auth.go` takes the
repository hint string the platform reports. `ExportEnv` appends to the env file itself, so a test makes the
write fail with a path under a non-directory rather than through a seam. The tokens `GH_TOKEN` and `GITHUB_TOKEN`
stay in `github`.
