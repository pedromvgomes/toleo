package github

import (
	"bytes"
	"errors"
	"fmt"
	"net/url"
	"os/exec"
	"strings"
)

// ErrNoToken is returned when no GitHub token can be found.
var ErrNoToken = errors.New("no GitHub token found")

// Repo identifies a GitHub repository.
type Repo struct {
	Owner string
	Name  string
}

// String returns "owner/name".
func (r Repo) String() string { return r.Owner + "/" + r.Name }

// ResolveRepo returns the repository named by GITHUB_REPOSITORY, else the one the origin
// remote URL points to. remoteURL is consulted only when GITHUB_REPOSITORY is empty.
func ResolveRepo(getenv func(string) string, remoteURL func() (string, error)) (Repo, error) {
	if v := strings.TrimSpace(getenv("GITHUB_REPOSITORY")); v != "" {
		owner, name, ok := strings.Cut(v, "/")
		if !ok || !validSegment(owner) || !validSegment(name) {
			return Repo{}, errors.New("GITHUB_REPOSITORY is not owner/name")
		}
		return Repo{Owner: owner, Name: name}, nil
	}
	raw, err := remoteURL()
	if err != nil {
		return Repo{}, fmt.Errorf("resolve repository from origin remote: %w", err)
	}
	return ParseRemoteURL(raw)
}

func validSegment(s string) bool {
	return s != "" && s != "." && s != ".." && !strings.ContainsAny(s, "/ \t")
}

// ParseRemoteURL extracts the repository from an https://, ssh:// or scp-style
// (git@host:owner/name) remote URL, with or without a ".git" suffix or trailing slash.
// Errors never carry the URL, which can embed credentials.
func ParseRemoteURL(raw string) (Repo, error) {
	raw = strings.TrimSpace(raw)
	var path string
	if strings.Contains(raw, "://") {
		u, err := url.Parse(raw)
		if err != nil || u.Host == "" {
			return Repo{}, errors.New("unrecognised remote URL")
		}
		path = u.Path
	} else {
		_, p, ok := strings.Cut(raw, ":")
		if !ok || !strings.Contains(raw, "@") {
			return Repo{}, errors.New("unrecognised remote URL")
		}
		path = p
	}
	path = strings.TrimSuffix(strings.Trim(path, "/"), ".git")
	owner, name, ok := strings.Cut(path, "/")
	if !ok || !validSegment(owner) || !validSegment(name) {
		return Repo{}, errors.New("remote URL is not owner/name")
	}
	return Repo{Owner: owner, Name: name}, nil
}

// ResolveToken returns GH_TOKEN, else GITHUB_TOKEN, else the output of ghAuthToken, which
// is consulted only when both variables are empty. The token never appears in an error.
func ResolveToken(getenv func(string) string, ghAuthToken func() (string, error)) (string, error) {
	for _, name := range []string{"GH_TOKEN", "GITHUB_TOKEN"} {
		if v := strings.TrimSpace(getenv(name)); v != "" {
			return v, nil
		}
	}
	tok, err := ghAuthToken()
	if err != nil {
		return "", fmt.Errorf("%w: set GH_TOKEN or GITHUB_TOKEN, or run `gh auth login`: %v", ErrNoToken, err)
	}
	if tok = strings.TrimSpace(tok); tok == "" {
		return "", fmt.Errorf("%w: set GH_TOKEN or GITHUB_TOKEN, or run `gh auth login`", ErrNoToken)
	}
	return tok, nil
}

// GhAuthToken returns the token `gh auth token` prints.
func GhAuthToken() (string, error) { return ghAuthToken(runGh) }

// ghRunner runs the gh binary with args and returns its standard output.
type ghRunner func(args ...string) ([]byte, error)

// runGh executes the gh binary found on PATH. A failing run returns an error that carries
// gh's standard error, which never holds the token.
func runGh(args ...string) ([]byte, error) {
	// The binary is the constant "gh", started without a shell, and the arguments are literals supplied by ghAuthToken.
	cmd := exec.Command("gh", args...) // #nosec G204 -- constant binary, no shell, literal arguments
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return nil, fmt.Errorf("%w: %s", err, msg)
		}
		return nil, err
	}
	return stdout.Bytes(), nil
}

func ghAuthToken(run ghRunner) (string, error) {
	out, err := run("auth", "token")
	if err != nil {
		return "", fmt.Errorf("gh auth token: %w", err)
	}
	return strings.TrimSpace(string(out)), nil
}
