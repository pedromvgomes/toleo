package initcmd

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync"
	"testing"
	"time"

	cli "go.vipengele.org/cli/core"
	"go.vipengele.org/cli/spec"
	"golang.org/x/crypto/nacl/box"

	"github.com/vipengele/modyard/internal/appsetup"
	"github.com/vipengele/modyard/internal/output"
)

// appKey is an RSA key generated for the test run, the App's private key.
var appKey = sync.OnceValue(func() []byte {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
})

// pemMarker is a line of the private key's body that no other output has a reason to hold.
func pemMarker() string { return strings.Split(string(appKey()), "\n")[1] }

const (
	userToken = "user-token-placeholder"
	appState  = "abababababababababababababababababababababababababababababababab"
)

// repeatReader is an endless source of the byte 0xab, so the state token is known.
type repeatReader struct{}

func (repeatReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 0xab
	}
	return len(p), nil
}

// fakeGitHub is the REST API of an --app run: the owner lookup, the manifest conversion,
// the installation and the Actions secrets.
type fakeGitHub struct {
	t   *testing.T
	srv *httptest.Server

	ownerType    string
	ownerStatus  int
	convStatus   int
	notInstalled int // installation checks answered not found before the App is installed
	keyStatus    int
	putStatus    int
	pub, priv    *[32]byte

	mu     sync.Mutex
	calls  []string
	auth   map[string]string
	puts   map[string]putBody
	checks int
}

type putBody struct {
	EncryptedValue string `json:"encrypted_value"`
	KeyID          string `json:"key_id"`
}

func newFakeGitHub(t *testing.T) *fakeGitHub {
	t.Helper()
	pub, priv, err := box.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeGitHub{
		t: t, ownerType: "Organization", ownerStatus: 200, convStatus: 201, keyStatus: 200, putStatus: 201,
		pub: pub, priv: priv, auth: map[string]string{}, puts: map[string]putBody{},
	}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeGitHub) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	key := r.Method + " " + r.URL.Path
	f.calls = append(f.calls, key)
	f.auth[key] = r.Header.Get("Authorization")
	switch key {
	case "GET /users/acme":
		w.WriteHeader(f.ownerStatus)
		_, _ = fmt.Fprintf(w, `{"type":%q}`, f.ownerType)
	case "POST /app-manifests/the-code/conversions":
		w.WriteHeader(f.convStatus)
		_, _ = fmt.Fprintf(w, `{"id":42,"slug":"modyard-repo","pem":%q}`, appKey())
	case "GET /repos/acme/repo/installation":
		f.checks++
		if f.checks <= f.notInstalled {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		_, _ = io.WriteString(w, `{"id":7,"app_slug":"modyard-repo","app_id":42}`)
	case "GET /repos/acme/repo/actions/secrets/public-key":
		w.WriteHeader(f.keyStatus)
		_, _ = fmt.Fprintf(w, `{"key_id":"key-1","key":%q}`, base64.StdEncoding.EncodeToString(f.pub[:]))
	case "PUT /repos/acme/repo/actions/secrets/" + appsetup.DefaultAppIDName,
		"PUT /repos/acme/repo/actions/secrets/" + appsetup.DefaultPrivateKeyName,
		"PUT /repos/acme/repo/actions/secrets/CUSTOM_ID":
		var body putBody
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.puts[strings.TrimPrefix(r.URL.Path, "/repos/acme/repo/actions/secrets/")] = body
		w.WriteHeader(f.putStatus)
	default:
		w.WriteHeader(http.StatusNotImplemented)
	}
}

func (f *fakeGitHub) called(key string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.calls {
		if c == key {
			return true
		}
	}
	return false
}

// opened is what the fake browser saw.
type opened struct {
	mu   sync.Mutex
	urls []string
	// startPage is the form the loopback server served.
	startPage string
}

func (o *opened) list() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]string(nil), o.urls...)
}

// appDepsFor returns process boundaries that reach f, with a browser that follows the
// loopback server's start page and redirects back to its callback with a fixed code.
func appDepsFor(t *testing.T, f *fakeGitHub) (appDeps, *opened) {
	t.Helper()
	o := &opened{}
	now := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	d := appDeps{
		run:         func(string, ...string) ([]byte, error) { return nil, errors.New("no git") },
		ghAuthToken: func() (string, error) { return userToken, nil },
		http:        f.srv.Client(),
		apiBase:     f.srv.URL,
		webBase:     "https://github.example.test",
		goos:        "linux",
		clock: appsetup.Clock{
			Now:   func() time.Time { return now },
			Sleep: func(_ context.Context, d time.Duration) error { now = now.Add(d); return nil },
		},
		rand: repeatReader{},
	}
	d.start = func(name string, args ...string) error {
		if name != "xdg-open" || len(args) != 1 {
			t.Errorf("start(%q, %q)", name, args)
		}
		o.mu.Lock()
		o.urls = append(o.urls, args[0])
		o.mu.Unlock()
		if !strings.HasSuffix(args[0], "/start") {
			return nil
		}
		resp, err := http.Get(args[0])
		if err != nil {
			t.Error(err)
			return nil
		}
		page, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		o.mu.Lock()
		o.startPage = string(page)
		o.mu.Unlock()
		cb := strings.TrimSuffix(args[0], "/start") + "/callback?code=the-code&state=" + appState
		go func() {
			if resp, err := http.Get(cb); err == nil {
				_ = resp.Body.Close()
			}
		}()
		return nil
	}
	return d, o
}

// executeApp executes "init --app" with args, through the process boundaries d.
func executeApp(t *testing.T, vars map[string]string, d appDeps, args ...string) result {
	t.Helper()
	var stdout, stderr bytes.Buffer
	env := &spec.Env{
		WorkDir: t.TempDir(),
		Stdout:  &stdout,
		Stderr:  &stderr,
		LookupEnv: func(key string) (string, bool) {
			v, ok := vars[key]
			return v, ok
		},
		Terminal: func(spec.Stream) bool { return false },
	}
	cmd := Command()
	cmd.Run = func(ctx context.Context, inv *spec.Invocation) error { return runApp(ctx, inv, d) }
	app := cli.New(spec.Identity{Name: "modyard", Owner: "vipengele", Repo: "modyard", EnvPrefix: "MODYARD", DirName: "modyard"})
	app.Add(cmd)
	code := app.ExecuteArgs(env, append([]string{Name, "--" + AppFlag.Name()}, args...))
	return result{code: code, stdout: stdout.String(), stderr: stderr.String()}
}

var repoVars = map[string]string{"GITHUB_REPOSITORY": "acme/repo"}

// noKey fails the test when the private key shows up in any output of r.
func noKey(t *testing.T, r result) {
	t.Helper()
	if strings.Contains(r.stdout, pemMarker()) || strings.Contains(r.stderr, pemMarker()) {
		t.Errorf("the private key reached the output:\nstdout: %s\nstderr: %s", r.stdout, r.stderr)
	}
}

func TestAppCreatesInstallsAndStoresTheSecrets(t *testing.T) {
	f := newFakeGitHub(t)
	f.notInstalled = 2
	d, o := appDepsFor(t, f)
	got := executeApp(t, repoVars, d)
	if got.code != 0 {
		t.Fatalf("exit %d: %s", got.code, got.stderr)
	}
	noKey(t, got)

	want := "created the GitHub App modyard-repo (ID 42) and installed it on acme/repo\n" +
		"stored the secrets MODYARD_APP_ID and MODYARD_APP_PRIVATE_KEY\n"
	if got.stdout != want {
		t.Errorf("stdout = %q, want %q", got.stdout, want)
	}
	urls := o.list()
	if len(urls) != 2 || !strings.HasSuffix(urls[0], "/start") || urls[1] != "https://github.example.test/apps/modyard-repo/installations/new" {
		t.Errorf("opened %v", urls)
	}
	if !strings.Contains(o.startPage, "/organizations/acme/settings/apps/new") {
		t.Errorf("start page does not post to the organization:\n%s", o.startPage)
	}
	for _, line := range []string{"Waiting for GitHub to redirect back", "Installed GitHub App modyard-repo on acme/repo"} {
		if !strings.Contains(got.stderr, line) {
			t.Errorf("stderr lacks %q:\n%s", line, got.stderr)
		}
	}

	for _, key := range []string{"GET /users/acme", "GET /repos/acme/repo/actions/secrets/public-key",
		"PUT /repos/acme/repo/actions/secrets/MODYARD_APP_ID", "PUT /repos/acme/repo/actions/secrets/MODYARD_APP_PRIVATE_KEY"} {
		if f.auth[key] != "Bearer "+userToken {
			t.Errorf("%s authenticated with %q, want the user's token", key, f.auth[key])
		}
	}
	if auth := f.auth["GET /repos/acme/repo/installation"]; auth == "Bearer "+userToken || strings.Count(auth, ".") != 2 {
		t.Errorf("the installation was checked with %q, want the App's JWT", auth)
	}
	if f.checks != 3 {
		t.Errorf("installation checks = %d, want 3", f.checks)
	}
	secrets := map[string]string{appsetup.DefaultAppIDName: "42", appsetup.DefaultPrivateKeyName: string(appKey())}
	for name, value := range secrets {
		body := f.puts[name]
		sealed, err := base64.StdEncoding.DecodeString(body.EncryptedValue)
		if err != nil || body.KeyID != "key-1" {
			t.Fatalf("%s put = %+v, %v", name, body, err)
		}
		if opened, ok := box.OpenAnonymous(nil, sealed, f.pub, f.priv); !ok || string(opened) != value {
			t.Errorf("%s does not open to the App's value", name)
		}
	}
}

func TestAppUnderThePersonalAccount(t *testing.T) {
	f := newFakeGitHub(t)
	f.ownerType = "User"
	d, o := appDepsFor(t, f)
	if got := executeApp(t, repoVars, d); got.code != 0 {
		t.Fatalf("exit %d: %s", got.code, got.stderr)
	}
	if !strings.Contains(o.startPage, "/settings/apps/new") || strings.Contains(o.startPage, "/organizations/") {
		t.Errorf("start page = %s", o.startPage)
	}
}

func TestAppWithOrgSkipsTheOwnerLookup(t *testing.T) {
	f := newFakeGitHub(t)
	d, o := appDepsFor(t, f)
	got := executeApp(t, repoVars, d, "--org", "other", "--app-id-secret", "CUSTOM_ID", "--private-key-secret", appsetup.DefaultPrivateKeyName, "--timeout", "30s")
	if got.code != 0 {
		t.Fatalf("exit %d: %s", got.code, got.stderr)
	}
	if f.called("GET /users/acme") {
		t.Error("the owner was looked up")
	}
	if !strings.Contains(o.startPage, "/organizations/other/settings/apps/new") {
		t.Errorf("start page = %s", o.startPage)
	}
	if _, ok := f.puts["CUSTOM_ID"]; !ok || !strings.Contains(got.stdout, "stored the secrets CUSTOM_ID and MODYARD_APP_PRIVATE_KEY") {
		t.Errorf("puts = %v, stdout = %q", f.puts, got.stdout)
	}
}

func TestAppJSONResult(t *testing.T) {
	f := newFakeGitHub(t)
	d, _ := appDepsFor(t, f)
	got := executeApp(t, repoVars, d, "--json")
	if got.code != 0 {
		t.Fatalf("exit %d: %s", got.code, got.stderr)
	}
	noKey(t, got)
	var env struct {
		Schema  int       `json:"schema"`
		Command string    `json:"command"`
		Data    AppResult `json:"data"`
	}
	if err := json.Unmarshal([]byte(got.stdout), &env); err != nil {
		t.Fatalf("decode %q: %v", got.stdout, err)
	}
	want := AppResult{Mode: ModeApp, Repo: "acme/repo", Org: "acme", AppID: 42, AppSlug: "modyard-repo", InstallationID: 7,
		Secrets: []string{appsetup.DefaultAppIDName, appsetup.DefaultPrivateKeyName}}
	if env.Schema != output.SchemaVersion || env.Command != Name || fmt.Sprint(env.Data) != fmt.Sprint(want) {
		t.Errorf("envelope = %+v, want data %+v", env, want)
	}
}

// failClient is an HTTP client whose every request fails the test.
func failClient(t *testing.T) *http.Client {
	t.Helper()
	return &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		t.Errorf("unexpected request %s %s", r.Method, r.URL)
		return nil, errors.New("unexpected request")
	})}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// untouchedDeps are process boundaries whose every use fails the test.
func untouchedDeps(t *testing.T) appDeps {
	t.Helper()
	return appDeps{
		run:         func(string, ...string) ([]byte, error) { t.Error("git ran"); return nil, errors.New("git ran") },
		ghAuthToken: func() (string, error) { t.Error("the token was resolved"); return "", errors.New("token") },
		http:        failClient(t),
		goos:        "linux",
		start:       func(string, ...string) error { t.Error("a program started"); return errors.New("started") },
		clock: appsetup.Clock{
			Now:   func() time.Time { t.Error("the clock was read"); return time.Time{} },
			Sleep: func(context.Context, time.Duration) error { t.Error("the clock slept"); return nil },
		},
		rand: failReader{t},
	}
}

type failReader struct{ t *testing.T }

func (r failReader) Read([]byte) (int, error) {
	r.t.Error("randomness was read")
	return 0, errors.New("read")
}

func TestAppDryRunStartsNothing(t *testing.T) {
	got := executeApp(t, repoVars, untouchedDeps(t), "--dry-run")
	if got.code != 0 {
		t.Fatalf("exit %d: %s", got.code, got.stderr)
	}
	for _, want := range []string{
		"would create a GitHub App for acme/repo:\n  1. start a loopback server",
		"\n  2. confirm the App's creation on GitHub; its owner is the repository owner when that is an organization, your GitHub account otherwise\n",
		"\n  5. store the App id",
		"as the secret MODYARD_APP_ID and the private key as the secret MODYARD_APP_PRIVATE_KEY of acme/repo",
		`"name": "modyard-repo"`,
		`"redirect_url": "http://127.0.0.1:{port}/callback"`,
	} {
		if !strings.Contains(got.stdout, want) {
			t.Errorf("stdout lacks %q:\n%s", want, got.stdout)
		}
	}
}

func TestAppDryRunJSONNamesTheOrganization(t *testing.T) {
	got := executeApp(t, repoVars, untouchedDeps(t), "--dry-run", "--json", "--org", "other")
	if got.code != 0 {
		t.Fatalf("exit %d: %s", got.code, got.stderr)
	}
	var env struct {
		Data AppResult `json:"data"`
	}
	if err := json.Unmarshal([]byte(got.stdout), &env); err != nil {
		t.Fatalf("decode %q: %v", got.stdout, err)
	}
	d := env.Data
	if d.Mode != ModeAppDryRun || d.Org != "other" || d.Manifest == nil || d.Manifest.RedirectURL != dryRunRedirect || len(d.Steps) != 5 || d.AppID != 0 {
		t.Errorf("data = %+v", d)
	}
	if !strings.Contains(d.Steps[1], "the organization other") {
		t.Errorf("steps = %v", d.Steps)
	}
}

func TestAppResolvesTheRepositoryFromTheOriginRemote(t *testing.T) {
	d := untouchedDeps(t)
	d.run = func(dir string, args ...string) ([]byte, error) {
		if strings.Join(args, " ") != "remote get-url origin" || dir == "" {
			t.Errorf("git %v in %q", args, dir)
		}
		return []byte("git@github.com:acme/repo.git\n"), nil
	}
	got := executeApp(t, nil, d, "--dry-run")
	if got.code != 0 || !strings.Contains(got.stdout, "for acme/repo:") {
		t.Errorf("got %+v", got)
	}
}

func TestAppFailures(t *testing.T) {
	tests := []struct {
		name  string
		setup func(*fakeGitHub, *appDeps)
		vars  map[string]string
		args  []string
		code  string
		want  string
	}{
		{name: "no repository", vars: map[string]string{}, code: output.CodeInternal, want: "resolve repository from origin remote"},
		{name: "bad timeout", args: []string{"--timeout", "soon"}, code: CodeUsage, want: "--timeout is not a positive duration"},
		{name: "zero timeout", args: []string{"--timeout", "0s"}, code: CodeUsage, want: "--timeout is not a positive duration"},
		{name: "no token", setup: func(_ *fakeGitHub, d *appDeps) {
			d.ghAuthToken = func() (string, error) { return "", errors.New("no gh") }
		}, code: output.CodeInternal, want: "no gh"},
		{name: "owner lookup status", setup: func(f *fakeGitHub, _ *appDeps) { f.ownerStatus = 500 }, code: output.CodeInternal, want: "look up acme: GitHub returned status 500"},
		{name: "owner lookup transport", setup: func(_ *fakeGitHub, d *appDeps) {
			d.http = &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
				return nil, errors.New("connection refused")
			})}
		}, code: output.CodeInternal, want: "look up acme"},
		{name: "owner lookup request", setup: func(_ *fakeGitHub, d *appDeps) { d.apiBase = "http://\x7f" }, code: output.CodeInternal, want: "look up acme"},
		{name: "app creation", setup: func(f *fakeGitHub, _ *appDeps) { f.convStatus = 500 }, code: output.CodeInternal, want: "exchange app manifest code"},
		{name: "installation never happens", setup: func(f *fakeGitHub, _ *appDeps) { f.notInstalled = 1 << 30 }, args: []string{"--timeout", "1m"},
			code: output.CodeInternal, want: "the GitHub App modyard-repo is created: the GitHub App modyard-repo was not installed on acme/repo within 1m0s"},
		{name: "public key", setup: func(f *fakeGitHub, _ *appDeps) { f.keyStatus = 500 }, code: output.CodeInternal,
			want: "the GitHub App modyard-repo is created and installed, but its credentials are not stored: fetch the repository public key"},
		{name: "secret", setup: func(f *fakeGitHub, _ *appDeps) { f.putStatus = 500 }, code: output.CodeInternal,
			want: "but its credentials are not stored: store secret MODYARD_APP_ID"},
	}
	for _, tt := range tests {
		for _, asJSON := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/json=%v", tt.name, asJSON), func(t *testing.T) {
				f := newFakeGitHub(t)
				d, _ := appDepsFor(t, f)
				if tt.setup != nil {
					tt.setup(f, &d)
				}
				vars := tt.vars
				if vars == nil {
					vars = repoVars
				}
				args := append([]string(nil), tt.args...)
				if asJSON {
					args = append(args, "--json")
				}
				got := executeApp(t, vars, d, args...)
				noKey(t, got)
				if got.code == 0 {
					t.Fatalf("succeeded: %+v", got)
				}
				if asJSON {
					var env output.ErrorEnvelope
					if err := json.Unmarshal([]byte(got.stdout), &env); err != nil {
						t.Fatalf("decode %q: %v", got.stdout, err)
					}
					if env.Error.Code != tt.code || !strings.Contains(env.Error.Message, tt.want) {
						t.Errorf("error = %+v, want %s %q", env.Error, tt.code, tt.want)
					}
				} else {
					// The framework prints a wrapped error as a chain of lines.
					for _, part := range strings.Split(tt.want, ": ") {
						if !strings.Contains(got.stderr, part) {
							t.Errorf("stderr lacks %q:\n%s", part, got.stderr)
						}
					}
				}
			})
		}
	}
}

func TestOwnerLookup(t *testing.T) {
	tests := []struct {
		name    string
		status  int
		body    string
		apiBase string
		want    bool
		err     string
	}{
		{name: "organization", status: http.StatusOK, body: `{"type":"Organization"}`, want: true},
		{name: "user", status: http.StatusOK, body: `{"type":"User"}`},
		{name: "status", status: http.StatusNotFound, body: `{"type":"Organization"}`, err: "look up acme: GitHub returned status 404"},
		{name: "unreadable", status: http.StatusOK, body: "not json", err: "look up acme: response is not valid JSON"},
		{name: "request", apiBase: "http://\x7f", err: "look up acme"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var header http.Header
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.URL.Path != "/users/acme" {
					t.Errorf("request = %s %s", r.Method, r.URL.Path)
				}
				header = r.Header.Clone()
				w.WriteHeader(tt.status)
				_, _ = io.WriteString(w, tt.body)
			}))
			t.Cleanup(srv.Close)
			base := srv.URL
			if tt.apiBase != "" {
				base = tt.apiBase
			}
			got, err := appDeps{http: srv.Client(), apiBase: base}.ownerIsOrg(context.Background(), userToken, "acme")
			if got != tt.want {
				t.Errorf("isOrg = %v, want %v", got, tt.want)
			}
			if tt.err == "" {
				if err != nil {
					t.Fatal(err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tt.err) {
				t.Fatalf("err = %v, want %q", err, tt.err)
			}
			if tt.apiBase != "" {
				return
			}
			for k, v := range map[string]string{
				"Accept":        "application/vnd.github+json",
				"Authorization": "Bearer " + userToken,
				"User-Agent":    "modyard",
			} {
				if got := header.Get(k); got != v {
					t.Errorf("%s = %q, want %q", k, got, v)
				}
			}
		})
	}
}

func TestOwnerLookupTransportFailure(t *testing.T) {
	client := &http.Client{Transport: roundTripFunc(func(*http.Request) (*http.Response, error) {
		return nil, errors.New("connection refused")
	})}
	got, err := appDeps{http: client, apiBase: "https://api.example.test"}.ownerIsOrg(context.Background(), userToken, "acme")
	if got || err == nil || !strings.Contains(err.Error(), "connection refused") {
		t.Errorf("isOrg = %v, err = %v", got, err)
	}
}

func TestOwnerLookupDefaultsToGitHub(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	got, err := appDeps{}.ownerIsOrg(ctx, userToken, "acme")
	if got || !errors.Is(err, context.Canceled) {
		t.Errorf("isOrg = %v, err = %v", got, err)
	}
}

func TestAppFlagsNeedApp(t *testing.T) {
	for _, flag := range [][]string{{"--org", "acme"}, {"--timeout", "1m"}, {"--app-id-secret", "X"}, {"--private-key-secret", "X"}} {
		got := execute(t, &spec.Env{WorkDir: t.TempDir()}, append(flag, "--json")...)
		if got.code == 0 || errorCode(t, got.stdout) != CodeUsage {
			t.Errorf("%v: %+v", flag, got)
		}
	}
	if got := execute(t, &spec.Env{WorkDir: t.TempDir()}, "--org", "acme"); got.code == 0 || !strings.Contains(got.stderr, "need --app") {
		t.Errorf("human: %+v", got)
	}
}

func TestAppExcludesTheOtherModes(t *testing.T) {
	for _, other := range [][]string{{"--check"}, {"--release"}, {"--proxy-dir", "p"}} {
		got := execute(t, &spec.Env{WorkDir: t.TempDir()}, append([]string{"--app"}, other...)...)
		if got.code == 0 {
			t.Errorf("--app %v: %+v", other, got)
		}
	}
}

func TestAppCommandUsesTheOperatingSystem(t *testing.T) {
	env := &spec.Env{WorkDir: t.TempDir(), LookupEnv: func(key string) (string, bool) {
		v, ok := repoVars[key]
		return v, ok
	}}
	got := execute(t, env, "--app", "--dry-run")
	if got.code != 0 || !strings.Contains(got.stdout, "would create a GitHub App for acme/repo") {
		t.Errorf("got %+v", got)
	}
}

func TestOSAppDeps(t *testing.T) {
	d := osAppDeps()
	if d.run == nil || d.ghAuthToken == nil || d.http == nil || d.start == nil || d.rand == nil || d.clock.Now == nil || d.goos == "" {
		t.Errorf("deps = %+v", d)
	}
}

func TestStartProcessRunsTheProgramWithoutAShell(t *testing.T) {
	var gotName string
	var gotArgs []string
	t.Cleanup(func() { command = exec.Command })
	command = func(name string, args ...string) *exec.Cmd {
		gotName, gotArgs = name, args
		return exec.Command(os.Args[0], "-test.run=^$")
	}
	if err := startProcess("open", "https://example.test/a b"); err != nil {
		t.Fatal(err)
	}
	if gotName != "open" || len(gotArgs) != 1 || gotArgs[0] != "https://example.test/a b" {
		t.Errorf("command(%q, %q)", gotName, gotArgs)
	}
}

func TestStartProcessReportsAProgramThatCannotStart(t *testing.T) {
	t.Cleanup(func() { command = exec.Command })
	command = func(string, ...string) *exec.Cmd {
		return exec.Command(string(os.PathSeparator) + "no" + string(os.PathSeparator) + "such-program")
	}
	if err := startProcess("open", "https://example.test"); err == nil {
		t.Error("no error")
	}
}
