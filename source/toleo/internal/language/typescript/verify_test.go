package typescript

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/language"
	"github.com/pedromvgomes/toleo/internal/output"
)

const releaseCommit = "0123456789abcdef0123456789abcdef01234567"

// clock is a clock whose Sleep advances Now and records the wait.
type clock struct {
	now   time.Time
	slept []time.Duration
}

func newClock() *clock { return &clock{now: time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)} }

func (c *clock) Now() time.Time { return c.now }

func (c *clock) Sleep(d time.Duration) {
	c.slept = append(c.slept, d)
	c.now = c.now.Add(d)
}

// registryServer is a registry that answers with respond and records every
// request.
type registryServer struct {
	*httptest.Server
	mu       sync.Mutex
	requests []*http.Request
}

func newRegistry(t *testing.T, respond func(n int, w http.ResponseWriter)) *registryServer {
	t.Helper()
	r := &registryServer{}
	r.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.mu.Lock()
		r.requests = append(r.requests, req)
		n := len(r.requests)
		r.mu.Unlock()
		respond(n, w)
	}))
	t.Cleanup(r.Close)
	return r
}

// publishedAs answers with the metadata of a version built from commit, and
// of one built from no commit when commit is empty.
func publishedAs(commit string) func(int, http.ResponseWriter) {
	return func(_ int, w http.ResponseWriter) {
		body := `{"name":"@acme/a","version":"1.3.0"}`
		if commit != "" {
			body = `{"name":"@acme/a","version":"1.3.0","gitHead":"` + commit + `"}`
		}
		_, _ = io.WriteString(w, body)
	}
}

// manifestFor is a tree with the package.json of packages/a naming registry
// as its publishConfig.registry, or none when it is empty.
func manifestFor(registry string) fstest.MapFS {
	pkg := `{"name":"@acme/a","version":"1.3.0"}`
	if registry != "" {
		pkg = `{"name":"@acme/a","version":"1.3.0","publishConfig":{"registry":"` + registry + `"}}`
	}
	return fstest.MapFS{"packages/a/package.json": {Data: []byte(pkg)}}
}

func targetOf(fsys fstest.MapFS) language.Target {
	return language.Target{
		Unit: language.Unit{Dir: "packages/a", Name: "@acme/a", Version: "v1.3.0", Language: config.LanguageTypeScript, Distribution: config.DistributionRegistry},
		Tag:  "packages/a/v1.3.0", Commit: releaseCommit, FS: fsys,
	}
}

func verifyDeps(c *clock, client language.HTTPClient, env map[string]string) language.VerifyDeps {
	return language.VerifyDeps{
		Now: c.Now, Sleep: c.Sleep, HTTP: client,
		Getenv: func(k string) string { return env[k] },
	}
}

func verifyOne(t *testing.T, c *clock, client language.HTTPClient, env map[string]string, target language.Target, timeout time.Duration) ([]language.Verified, error) {
	t.Helper()
	return Stages{}.Verify(context.Background(), language.VerifyRequest{
		Targets: []language.Target{target}, Options: language.VerifyOptions{Timeout: timeout}, Deps: verifyDeps(c, client, env),
	})
}

func wantError(t *testing.T, err error, code string, parts ...string) {
	t.Helper()
	var oe *output.Error
	if !errors.As(err, &oe) || oe.Code != code {
		t.Fatalf("error = %#v, want code %q", err, code)
	}
	for _, p := range parts {
		if !strings.Contains(oe.Message, p) {
			t.Errorf("message %q lacks %q", oe.Message, p)
		}
	}
}

func TestVerifyFindsAVersionBuiltFromTheReleaseCommit(t *testing.T) {
	srv := newRegistry(t, publishedAs(releaseCommit))
	c := newClock()
	got, err := verifyOne(t, c, srv.Client(), nil, targetOf(manifestFor(srv.URL+"/")), 0)
	if err != nil {
		t.Fatal(err)
	}
	want := language.Verified{Tag: "packages/a/v1.3.0", Registry: srv.URL, GitHead: releaseCommit, Matches: true}
	if len(got) != 1 || got[0].Tag != want.Tag || got[0].Registry != want.Registry || got[0].GitHead != want.GitHead || !got[0].Matches || len(got[0].Problems) != 0 {
		t.Errorf("verified = %+v, want %+v", got, want)
	}
	if len(srv.requests) != 1 || len(c.slept) != 0 {
		t.Errorf("%d requests, slept %v; want one request and no wait", len(srv.requests), c.slept)
	}
	req := srv.requests[0]
	if req.Method != http.MethodGet || req.URL.EscapedPath() != "/@acme%2fa/1.3.0" {
		t.Errorf("request = %s %s, want GET /@acme%%2fa/1.3.0", req.Method, req.URL.EscapedPath())
	}
	if req.Header.Get("Accept") != "application/json" {
		t.Errorf("Accept = %q, want application/json", req.Header.Get("Accept"))
	}
	if req.Header.Get("Authorization") != "" {
		t.Errorf("Authorization = %q, want none without NPM_TOKEN", req.Header.Get("Authorization"))
	}
}

func TestVerifyWaitsForAVersionNotPublishedYet(t *testing.T) {
	srv := newRegistry(t, func(n int, w http.ResponseWriter) {
		if n < 3 {
			http.NotFound(w, nil)
			return
		}
		publishedAs(releaseCommit)(n, w)
	})
	c := newClock()
	got, err := verifyOne(t, c, srv.Client(), nil, targetOf(manifestFor(srv.URL)), 0)
	if err != nil || len(got) != 1 || !got[0].Matches {
		t.Fatalf("Verify = %+v, %v; want a match", got, err)
	}
	if want := []time.Duration{language.InitialBackoff, 2 * language.InitialBackoff}; len(c.slept) != 2 || c.slept[0] != want[0] || c.slept[1] != want[1] {
		t.Errorf("waits = %v, want %v", c.slept, want)
	}
}

func TestVerifyFailsOnceTheTimeoutPasses(t *testing.T) {
	srv := newRegistry(t, func(_ int, w http.ResponseWriter) { http.Error(w, "gone", http.StatusInternalServerError) })
	c := newClock()
	_, err := verifyOne(t, c, srv.Client(), nil, targetOf(manifestFor(srv.URL)), 10*time.Second)
	wantError(t, err, language.CodeUnresolved, "@acme/a@1.3.0", "packages/a/v1.3.0", srv.URL, "10s", "500")
	var total time.Duration
	for _, d := range c.slept {
		total += d
	}
	if total != 10*time.Second || len(srv.requests) != 4 {
		t.Errorf("waited %v over %d requests, want 10s over 4 (waits %v)", total, len(srv.requests), c.slept)
	}
}

func TestVerifyRetriesATransportErrorAndAnUnreadableAnswer(t *testing.T) {
	var calls int
	client := roundTrip(func(r *http.Request) (*http.Response, error) {
		calls++
		switch calls {
		case 1:
			return nil, errors.New("connection reset")
		case 2:
			return response(http.StatusOK, "not json"), nil
		}
		return response(http.StatusOK, `{"gitHead":"`+releaseCommit+`"}`), nil
	})
	got, err := verifyOne(t, newClock(), client, nil, targetOf(manifestFor("https://npm.example")), 0)
	if err != nil || len(got) != 1 || !got[0].Matches || calls != 3 {
		t.Errorf("Verify = %+v, %v after %d requests; want a match after 3", got, err, calls)
	}
}

func TestVerifyReportsAGitHeadThatIsNotTheReleaseCommit(t *testing.T) {
	other := strings.Repeat("f", 40)
	srv := newRegistry(t, publishedAs(other))
	got, err := verifyOne(t, newClock(), srv.Client(), nil, targetOf(manifestFor(srv.URL)), 0)
	if err != nil || len(got) != 1 {
		t.Fatalf("Verify = %+v, %v", got, err)
	}
	if got[0].Matches || got[0].GitHead != other || len(got[0].Problems) != 1 ||
		!strings.Contains(got[0].Problems[0], other) || !strings.Contains(got[0].Problems[0], releaseCommit) {
		t.Errorf("verified = %+v, want a mismatch naming both commits", got[0])
	}
}

func TestVerifyAcceptsAVersionThatRecordsNoGitHead(t *testing.T) {
	srv := newRegistry(t, publishedAs(""))
	got, err := verifyOne(t, newClock(), srv.Client(), nil, targetOf(manifestFor(srv.URL)), 0)
	if err != nil || len(got) != 1 || !got[0].Matches || got[0].GitHead != "" {
		t.Errorf("Verify = %+v, %v; want a match without a gitHead", got, err)
	}
}

func TestVerifySendsNPMTokenAsABearerToken(t *testing.T) {
	srv := newRegistry(t, publishedAs(releaseCommit))
	if _, err := verifyOne(t, newClock(), srv.Client(), map[string]string{"NPM_TOKEN": "s3cret", "NPM_REGISTRY": srv.URL}, targetOf(manifestFor(srv.URL)), 0); err != nil {
		t.Fatal(err)
	}
	if got := srv.requests[0].Header.Get("Authorization"); got != "Bearer s3cret" {
		t.Errorf("Authorization = %q, want Bearer s3cret", got)
	}
}

func TestVerifyDoesNotWaitOutARegistryThatRefusesAccess(t *testing.T) {
	for _, status := range []int{http.StatusUnauthorized, http.StatusForbidden} {
		t.Run(http.StatusText(status), func(t *testing.T) {
			srv := newRegistry(t, func(_ int, w http.ResponseWriter) { w.WriteHeader(status) })
			c := newClock()
			_, err := verifyOne(t, c, srv.Client(), nil, targetOf(manifestFor(srv.URL)), 0)
			wantError(t, err, language.CodeVerify, "@acme/a@1.3.0", "set NPM_TOKEN")
			_, err = verifyOne(t, c, srv.Client(), map[string]string{"NPM_TOKEN": "bad", "NPM_REGISTRY": srv.URL}, targetOf(manifestFor(srv.URL)), 0)
			wantError(t, err, language.CodeVerify, "@acme/a@1.3.0", "answered", "to NPM_TOKEN")
			if strings.Contains(err.Error(), "bad") {
				t.Errorf("error %q reveals the token", err)
			}
			if len(srv.requests) != 2 || len(c.slept) != 0 {
				t.Errorf("%d requests, waits %v; want one request per run and no wait", len(srv.requests), c.slept)
			}
		})
	}
}

func TestVerifyLooksUpTheDefaultRegistryWithoutPublishConfig(t *testing.T) {
	var url string
	client := roundTrip(func(r *http.Request) (*http.Response, error) {
		url = r.URL.String()
		return response(http.StatusOK, `{}`), nil
	})
	for _, fsys := range []fstest.MapFS{
		manifestFor(""),
		{"packages/a/package.json": {Data: []byte(`{"name":"@acme/a","publishConfig":{"access":"public"}}`)}},
		{"packages/a/package.json": {Data: []byte(`{"name":"@acme/a","publishConfig":{"registry":""}}`)}},
		{"packages/a/package.json": {Data: []byte(`{"name":"@acme/a","publishConfig":{"registry":7}}`)}},
	} {
		got, err := verifyOne(t, newClock(), client, nil, targetOf(fsys), 0)
		if err != nil || len(got) != 1 || got[0].Registry != DefaultRegistry {
			t.Errorf("Verify = %+v, %v; want the default registry", got, err)
		}
		if url != DefaultRegistry+"/@acme%2fa/1.3.0" {
			t.Errorf("url = %s", url)
		}
	}
}

func TestVerifyLeavesOutWhatIsNotDistributedThroughARegistry(t *testing.T) {
	client := roundTrip(func(*http.Request) (*http.Response, error) {
		t.Error("a registry was asked about a package it does not serve")
		return response(http.StatusOK, `{}`), nil
	})
	target := targetOf(manifestFor(""))
	for _, dist := range []string{config.DistributionTag, config.DistributionAssets} {
		target.Distribution = dist
		got, err := verifyOne(t, newClock(), client, nil, target, 0)
		if err != nil || len(got) != 0 {
			t.Errorf("Verify of %s = %+v, %v; want nothing verified", dist, got, err)
		}
	}
}

func TestVerifyTakesTheDefaultDistributionAsARegistry(t *testing.T) {
	srv := newRegistry(t, publishedAs(releaseCommit))
	target := targetOf(manifestFor(srv.URL))
	target.Distribution = ""
	got, err := verifyOne(t, newClock(), srv.Client(), nil, target, 0)
	if err != nil || len(got) != 1 {
		t.Errorf("Verify = %+v, %v; want the package verified", got, err)
	}
}

func TestVerifyFailsOnAManifestItCannotRead(t *testing.T) {
	for name, fsys := range map[string]fstest.MapFS{
		"missing":   {},
		"malformed": {"packages/a/package.json": {Data: []byte(`{`)}},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := verifyOne(t, newClock(), roundTrip(nil), nil, targetOf(fsys), 0)
			wantError(t, err, language.CodeVerify, "@acme/a")
			if registry, _ := registryOf(targetOf(fsys)); registry != "" {
				t.Errorf("registry = %q, want none for a manifest that cannot be read", registry)
			}
		})
	}
}

func TestVerifyRetriesARequestItCannotBuild(t *testing.T) {
	c := newClock()
	_, err := verifyOne(t, c, roundTrip(nil), nil, targetOf(manifestFor("http://bad\\u007fhost")), 4*time.Second)
	wantError(t, err, language.CodeUnresolved, "@acme/a@1.3.0")
	if len(c.slept) == 0 {
		t.Error("a request that cannot be built was not retried")
	}
}

func TestVerifyStopsWhenTheContextIsDone(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	srv := newRegistry(t, publishedAs(releaseCommit))
	_, err := Stages{}.Verify(ctx, language.VerifyRequest{
		Targets: []language.Target{targetOf(manifestFor(srv.URL))},
		Options: language.VerifyOptions{Timeout: time.Second},
		Deps:    verifyDeps(newClock(), srv.Client(), nil),
	})
	wantError(t, err, language.CodeUnresolved)
}

// roundTrip is an [language.HTTPClient] that answers with f.
type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) Do(r *http.Request) (*http.Response, error) { return f(r) }

func response(status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Status: http.StatusText(status), Body: io.NopCloser(strings.NewReader(body))}
}

func TestTokenAllowedOnlyOverHTTPSOrLoopback(t *testing.T) {
	for registry, want := range map[string]bool{
		"https://registry.npmjs.org": true,
		"http://registry.example":    false,
		"http://localhost:4873":      true,
		"http://127.0.0.1:4873":      true,
		"http://[::1]:4873":          true,
		"http://10.0.0.5":            false,
		"http://bad\x7fhost":         false,
	} {
		if got := tokenAllowed(registry); got != want {
			t.Errorf("tokenAllowed(%q) = %v, want %v", registry, got, want)
		}
	}
}

func TestVerifyWithholdsNPMTokenFromAPlainHTTPRegistry(t *testing.T) {
	var auth string
	client := roundTrip(func(r *http.Request) (*http.Response, error) {
		auth = r.Header.Get("Authorization")
		return response(http.StatusUnauthorized, ""), nil
	})
	env := map[string]string{"NPM_TOKEN": "s3cret", "NPM_REGISTRY": "http://registry.example/"}
	_, err := verifyOne(t, newClock(), client, env, targetOf(manifestFor("http://registry.example")), 0)
	wantError(t, err, language.CodeVerify, "only over https")
	if auth != "" {
		t.Errorf("Authorization = %q, want the token withheld", auth)
	}
}

func TestVerifySendsNPMTokenOnlyToTheRegistryItNames(t *testing.T) {
	var got []string
	client := roundTrip(func(r *http.Request) (*http.Response, error) {
		got = append(got, r.URL.Host+" "+r.Header.Get("Authorization"))
		return response(http.StatusUnauthorized, ""), nil
	})
	env := map[string]string{"NPM_TOKEN": "s3cret"}
	_, err := verifyOne(t, newClock(), client, env, targetOf(manifestFor("https://elsewhere.example")), 0)
	wantError(t, err, language.CodeVerify, "sent only to "+DefaultRegistry, "NPM_REGISTRY")
	env["NPM_REGISTRY"] = "https://private.example"
	_, err = verifyOne(t, newClock(), client, env, targetOf(manifestFor("https://private.example")), 0)
	wantError(t, err, language.CodeVerify, "to NPM_TOKEN")
	_, err = verifyOne(t, newClock(), client, env, targetOf(manifestFor("")), 0)
	wantError(t, err, language.CodeVerify, "sent only to https://private.example")
	want := []string{"elsewhere.example ", "private.example Bearer s3cret", "registry.npmjs.org "}
	if !slices.Equal(got, want) {
		t.Errorf("requests = %q, want %q", got, want)
	}
}

func TestVerifySendsNPMTokenToTheDefaultRegistryWhenNoneIsNamed(t *testing.T) {
	var auth string
	client := roundTrip(func(r *http.Request) (*http.Response, error) {
		auth = r.Header.Get("Authorization")
		return response(http.StatusOK, `{}`), nil
	})
	got, err := verifyOne(t, newClock(), client, map[string]string{"NPM_TOKEN": "s3cret"}, targetOf(manifestFor("")), 0)
	if err != nil || len(got) != 1 || auth != "Bearer s3cret" {
		t.Errorf("Verify = %+v, %v with Authorization %q; want the token sent to %s", got, err, auth, DefaultRegistry)
	}
}
