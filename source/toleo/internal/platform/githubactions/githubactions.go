// Package githubactions implements [platform.Platform] for GitHub Actions, which
// describes a run through environment variables. It is gated on nothing: a variable
// that is not set is a value the platform does not provide.
package githubactions

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/pedromvgomes/toleo/internal/output"
	"github.com/pedromvgomes/toleo/internal/platform"
)

// The variables of a GitHub Actions run that the platform reads.
const (
	// RepositoryVar names the repository of the run, as owner/name.
	RepositoryVar = "GITHUB_REPOSITORY"
	// ServerURLVar names the URL of the GitHub server.
	ServerURLVar = "GITHUB_SERVER_URL"
	// RunIDVar names the identifier of the run.
	RunIDVar = "GITHUB_RUN_ID"
	// TempDirVar names the temporary directory of the runner.
	TempDirVar = "RUNNER_TEMP"
	// EnvFileVar names the file the environment of the following steps is read from.
	EnvFileVar = "GITHUB_ENV"
)

// Lookup reads one environment variable and says whether it is set.
type Lookup func(key string) (string, bool)

// Platform is GitHub Actions, read through a [Lookup].
type Platform struct{ lookup Lookup }

var _ platform.Platform = Platform{}

// New returns the platform that reads its environment through lookup.
func New(lookup Lookup) Platform { return Platform{lookup: lookup} }

// FromGetenv returns the platform that reads its environment through getenv, which
// reports an unset variable as empty.
func FromGetenv(getenv func(string) string) Platform {
	return New(func(key string) (string, bool) { return getenv(key), true })
}

// get returns the value of key, and false when it is unset or empty.
func (p Platform) get(key string) (string, bool) {
	v, ok := p.lookup(key)
	return v, ok && v != ""
}

// Repository returns GITHUB_REPOSITORY.
func (p Platform) Repository() (string, bool) { return p.get(RepositoryVar) }

// TempDir returns RUNNER_TEMP.
func (p Platform) TempDir() (string, bool) { return p.get(TempDirVar) }

// RunURL returns the URL of the workflow run, which needs GITHUB_SERVER_URL,
// GITHUB_REPOSITORY and GITHUB_RUN_ID.
func (p Platform) RunURL() (string, bool) {
	server, ok := p.get(ServerURLVar)
	repo, okRepo := p.Repository()
	id, okID := p.get(RunIDVar)
	if !ok || !okRepo || !okID {
		return "", false
	}
	return strings.TrimSuffix(server, "/") + "/" + repo + "/actions/runs/" + id, true
}

// ExportEnv appends vars to the file GITHUB_ENV names, one KEY=VALUE line each. A
// value with a line break is an error, since the format cannot carry it.
func (p Platform) ExportEnv(vars []platform.Var, effects output.Effects) (string, error) {
	file, ok := p.get(EnvFileVar)
	if !ok {
		return "", nil
	}
	var lines strings.Builder
	keys := make([]string, len(vars))
	for i, v := range vars {
		if strings.ContainsAny(v.Value, "\r\n") {
			return file, fmt.Errorf("%s holds a line break, which %s cannot carry: %q", v.Key, EnvFileVar, v.Value)
		}
		keys[i] = v.Key
		fmt.Fprintf(&lines, "%s=%s\n", v.Key, v.Value)
	}
	err := effects.Do(fmt.Sprintf("append %s to %s", strings.Join(keys, ", "), file), func() error {
		if err := appendFile(file, []byte(lines.String())); err != nil {
			return fmt.Errorf("append to %s: %w", file, err)
		}
		return nil
	})
	return file, err
}

// appendFile appends data to name, creating it readable and writable by its owner
// only when it does not exist.
func appendFile(name string, data []byte) error {
	f, err := os.OpenFile(filepath.Clean(name), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	return errors.Join(err, f.Close())
}
