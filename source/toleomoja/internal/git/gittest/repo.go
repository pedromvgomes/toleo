package gittest

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/toleomoja/toleomoja/internal/git"
)

// Repo is a real repository in a temporary directory, driven by the git binary under a
// hermetic environment: no user or system configuration, fixed identity and dates, no
// signing, and none of the GIT_* variables that would redirect git to another repository.
type Repo struct {
	tb  testing.TB
	dir string
}

// hermeticEnv is the process environment without GIT_* variables, plus fixed git settings.
func hermeticEnv() []string {
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "GIT_") {
			env = append(env, kv)
		}
	}
	return append(env,
		"GIT_CONFIG_GLOBAL="+os.DevNull,
		"GIT_CONFIG_SYSTEM="+os.DevNull,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_COUNT=2",
		"GIT_CONFIG_KEY_0=commit.gpgsign",
		"GIT_CONFIG_VALUE_0=false",
		"GIT_CONFIG_KEY_1=tag.gpgsign",
		"GIT_CONFIG_VALUE_1=false",
		"GIT_AUTHOR_NAME=Test Author",
		"GIT_AUTHOR_EMAIL=author@example.com",
		"GIT_AUTHOR_DATE=2024-01-01T00:00:00Z",
		"GIT_COMMITTER_NAME=Test Committer",
		"GIT_COMMITTER_EMAIL=committer@example.com",
		"GIT_COMMITTER_DATE=2024-01-01T00:00:00Z",
	)
}

// hermeticRunner is a git.Runner that runs git under hermeticEnv.
func hermeticRunner(dir string, args ...string) ([]byte, error) {
	// The binary is the constant "git", started without a shell, and every argument comes from test code.
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...) // #nosec G204 -- constant binary, no shell, trusted arguments
	cmd.Env = hermeticEnv()
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("%w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return stdout.Bytes(), nil
}

// NewRepo initialises an empty repository on branch "main" in a directory tb removes when
// the test ends.
func NewRepo(tb testing.TB) *Repo {
	tb.Helper()
	r := &Repo{tb: tb, dir: tb.TempDir()}
	r.Run("init", "-q", "-b", "main")
	return r
}

// Path returns the repository's working directory.
func (r *Repo) Path() string { return r.dir }

// Git returns a git.Exec for the repository that runs git under the hermetic environment.
func (r *Repo) Git() *git.Exec { return git.NewWithRunner(r.dir, hermeticRunner) }

// Runner returns the git.Runner the repository's git runs through, for code that takes a
// runner rather than a git.Git.
func (r *Repo) Runner() git.Runner { return hermeticRunner }

// Run runs git with args in the repository, returns its trimmed standard output and fails
// the test when git fails.
func (r *Repo) Run(args ...string) string {
	r.tb.Helper()
	out, err := hermeticRunner(r.dir, args...)
	if err != nil {
		r.tb.Fatalf("git %s: %v", strings.Join(args, " "), err)
	}
	return strings.TrimSpace(string(out))
}

// Write writes content to path, relative to the repository, creating its directories.
func (r *Repo) Write(path, content string) {
	r.tb.Helper()
	full := filepath.Join(r.dir, path)
	if err := os.MkdirAll(filepath.Dir(full), 0o750); err != nil {
		r.tb.Fatalf("create directory for %s: %v", path, err)
	}
	if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
		r.tb.Fatalf("write %s: %v", path, err)
	}
}

// Commit stages files, including deletions, commits the index with message and returns the
// new SHA. It commits even when nothing changed.
func (r *Repo) Commit(message string, files ...string) string {
	r.tb.Helper()
	if len(files) > 0 {
		r.Run(append([]string{"add", "--all", "--"}, files...)...)
	}
	r.Run("commit", "-q", "--allow-empty", "-m", message)
	return r.Run("rev-parse", "HEAD")
}

// Tag creates a lightweight tag at HEAD.
func (r *Repo) Tag(name string) {
	r.tb.Helper()
	r.Run("tag", name)
}

// AnnotatedTag creates an annotated tag at HEAD.
func (r *Repo) AnnotatedTag(name, message string) {
	r.tb.Helper()
	r.Run("tag", "-a", "-m", message, name)
}

// AddBareRemote creates an empty bare repository, registers it as the remote name and
// returns its path.
func (r *Repo) AddBareRemote(name string) string {
	r.tb.Helper()
	path := r.tb.TempDir()
	r.Run("init", "-q", "--bare", "-b", "main", path)
	r.Run("remote", "add", name, path)
	return path
}
