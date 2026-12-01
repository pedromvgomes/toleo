package app

import (
	"bytes"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go.vipengele.org/cli/core/buildinfo"
	"go.vipengele.org/cli/spec"
	"go.vipengele.org/update"
	"go.vipengele.org/update/updatecmd"
	"go.vipengele.org/update/updatetest"
)

// testVersion is the version the App under test runs as, and servedVersion the
// release the test server publishes, which is newer.
const (
	testVersion   = "v1.0.0"
	servedVersion = "v1.1.0"
)

// newServer returns a server publishing servedVersion of the tool.
func newServer(t *testing.T) *updatetest.Server {
	t.Helper()
	id := Identity()
	return updatetest.NewServer(t, updatetest.NewRelease(t, id.Owner, id.Repo, servedVersion, id.Name))
}

// testDeps returns Deps whose every request goes to srv, whose state lives in
// a temporary directory and whose clock is fixed, for a build at testVersion.
func testDeps(t *testing.T, srv *updatetest.Server) Deps {
	t.Helper()
	id := Identity()
	return Deps{
		Build: buildinfo.Info{Version: testVersion, Commit: "0123456789abcdef0123"},
		Source: &update.GitHubSource{
			Owner:      id.Owner,
			Repo:       id.Repo,
			HTTPClient: srv.Client(),
			WebURL:     srv.WebURL(),
			APIURL:     srv.APIURL(),
		},
		StateDir:   t.TempDir(),
		HTTPClient: srv.Client(),
		Now:        func() time.Time { return time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC) },
	}
}

// result is what one execution returned and wrote.
type result struct {
	code   int
	stdout string
	stderr string
}

// run executes the App of d with args, MODYARD_HOME set to a temporary
// directory, no other variable set and no stream a terminal.
func run(t *testing.T, d Deps, args ...string) result {
	t.Helper()
	home := t.TempDir()
	var stdout, stderr bytes.Buffer
	env := &spec.Env{
		Stdout:  &stdout,
		Stderr:  &stderr,
		WorkDir: t.TempDir(),
		LookupEnv: func(key string) (string, bool) {
			if key == "MODYARD_HOME" {
				return home, true
			}
			return "", false
		},
		Terminal: func(spec.Stream) bool { return false },
	}
	code := New(d).ExecuteArgs(env, args)
	return result{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

func TestVersion(t *testing.T) {
	got := run(t, testDeps(t, newServer(t)), "version")
	if want := (result{code: 0, stdout: testVersion + " build 0123456789ab\n"}); got != want {
		t.Errorf("ExecuteArgs = %+v, want %+v", got, want)
	}
}

func TestUpdateCheckReportsTheNewerRelease(t *testing.T) {
	got := run(t, testDeps(t, newServer(t)), "update", "--check")
	if got.code != updatecmd.ExitUpdateAvailable {
		t.Errorf("exit code = %d, want %d; stderr %q", got.code, updatecmd.ExitUpdateAvailable, got.stderr)
	}
	want := "modyard " + servedVersion + " is available (current " + testVersion + ")"
	if !strings.HasPrefix(got.stdout, want) {
		t.Errorf("stdout = %q, want it to start with %q", got.stdout, want)
	}
}

func TestUpdateRefusesADevelopmentBuild(t *testing.T) {
	d := testDeps(t, newServer(t))
	d.Build.Version = "dev"
	if got := run(t, d, "update"); got.code == 0 {
		t.Errorf("ExecuteArgs = %+v, want a non-zero exit code", got)
	}
}

func TestUpdateStateFollowsTheXDGLayoutOnDarwin(t *testing.T) {
	stateHome := t.TempDir()
	d := testDeps(t, newServer(t))
	d.StateDir = ""
	c := updateConfig(d)
	c.GOOS = "darwin"
	c.Getenv = func(key string) string {
		if key == "XDG_STATE_HOME" {
			return stateHome
		}
		return ""
	}
	c.UserHomeDir = func() (string, error) { return t.TempDir(), nil }
	r, err := c.Resolved()
	if err != nil {
		t.Fatalf("Resolved: %v", err)
	}
	if want := filepath.Join(stateHome, Identity().DirName); r.StateDir != want {
		t.Errorf("StateDir = %q, want %q", r.StateDir, want)
	}
}

func TestPublicKeyIsEmbedded(t *testing.T) {
	if !strings.HasPrefix(publicKey, "untrusted comment: minisign public key") {
		t.Errorf("publicKey = %q, want the contents of minisign.pub", publicKey)
	}
}

func TestProductionReadsTheRunningBinary(t *testing.T) {
	if got, want := Production().Build, buildinfo.Read(); got != want {
		t.Errorf("Production().Build = %+v, want %+v", got, want)
	}
}

func TestNewAppPanicsOnAnInvalidUpdateConfiguration(t *testing.T) {
	d := testDeps(t, newServer(t))
	c := updateConfig(d)
	c.TrustedKeys = nil
	defer func() {
		if recover() == nil {
			t.Error("newApp did not panic on an update configuration with no trusted key")
		}
	}()
	newApp(d, c)
}
