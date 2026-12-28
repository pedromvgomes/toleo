---
about: "two tests fail for environment reasons alone: one as root, one on git 2.43"
saw:
  - source/toleo/internal/checkcmd/check_test.go
  - source/toleo/internal/git/gittest/repo_test.go
---

`TestUnreadableTreeFailsTheScan` (checkcmd/check_test.go) makes a directory with mode 000 and expects the scan
to fail on it. Root reads such a directory, so the test fails for uid 0, which is what a cloud container runs as.

`TestRepoCommitIsHermetic` (git/gittest/repo_test.go) expects `%aI` to print UTC as `Z`. git 2.43 prints
`+00:00` and git 2.51 prints `Z`, so it fails on Ubuntu 24.04's packaged git.

Both pass as a non-root user with git 2.51 first on `PATH`. Neither failure says anything about a change.
