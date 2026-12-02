package appsetup

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vipengele/modyard/internal/github"
)

// testPEM stands in for the private key GitHub returns. It is not a key; tests only
// check that this marker never escapes into errors or printed output.
const testPEM = "TEST-ONLY-PLACEHOLDER-PEM-MARKER"

var stateSeed = bytes.Repeat([]byte{0xab}, stateBytes)
var wantState = hex.EncodeToString(stateSeed)

// lockedBuffer is an io.Writer the flow and the test can share across goroutines.
type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// fakeAPI stands in for the REST API's manifest conversion endpoint.
type fakeAPI struct {
	srv     *httptest.Server
	calls   atomic.Int32
	mu      sync.Mutex
	method  string
	path    string
	headers http.Header
}

func newFakeAPI(t *testing.T, respond func(w http.ResponseWriter, r *http.Request)) *fakeAPI {
	t.Helper()
	api := &fakeAPI{}
	api.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		api.calls.Add(1)
		api.mu.Lock()
		api.method, api.path, api.headers = r.Method, r.URL.Path, r.Header.Clone()
		api.mu.Unlock()
		respond(w, r)
	}))
	t.Cleanup(api.srv.Close)
	return api
}

func created(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusCreated)
	_, _ = fmt.Fprintf(w, `{"id":42,"slug":"modyard-repo","pem":%q}`, testPEM)
}

// running is a CreateApp call in progress.
type running struct {
	start string
	out   *lockedBuffer
	done  chan struct{}
	app   App
	err   error
}

func (r *running) wait(t *testing.T) (App, error) {
	t.Helper()
	select {
	case <-r.done:
		return r.app, r.err
	case <-time.After(10 * time.Second):
		t.Fatal("CreateApp did not return")
		return App{}, nil
	}
}

func (r *running) base() string { return strings.TrimSuffix(r.start, "/start") }

// launch runs f.CreateApp in the background and returns once the start URL is opened.
// f.Open, when set, still runs after launch has seen the URL.
func launch(t *testing.T, ctx context.Context, f Flow) *running {
	t.Helper()
	r := &running{out: &lockedBuffer{}, done: make(chan struct{})}
	opened := make(chan string, 1)
	inner := f.Open
	f.Open = func(u string) error {
		opened <- u
		if inner != nil {
			return inner(u)
		}
		return nil
	}
	if f.Rand == nil {
		f.Rand = bytes.NewReader(stateSeed)
	}
	if f.WebBase == "" {
		f.WebBase = "https://github.example.test"
	}
	f.Out = r.out
	go func() {
		defer close(r.done)
		r.app, r.err = f.CreateApp(ctx)
	}()
	select {
	case r.start = <-opened:
	case <-r.done:
		t.Fatalf("CreateApp returned before opening: %v", r.err)
	case <-time.After(10 * time.Second):
		t.Fatal("start URL never opened")
	}
	return r
}

func get(t *testing.T, u string) (int, string) {
	t.Helper()
	status, _, body := getWithHeader(t, u)
	return status, body
}

func getWithHeader(t *testing.T, u string) (int, http.Header, string) {
	t.Helper()
	resp, err := http.Get(u)
	if err != nil {
		t.Fatalf("GET %s: %v", u, err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header, string(body)
}

// checkPageHeaders fails the test unless h carries the headers of a loopback page.
func checkPageHeaders(t *testing.T, h http.Header) {
	t.Helper()
	for k, v := range map[string]string{
		"Content-Type":           "text/html; charset=utf-8",
		"Cache-Control":          "no-store",
		"X-Content-Type-Options": "nosniff",
	} {
		if got := h.Get(k); got != v {
			t.Errorf("%s = %q, want %q", k, got, v)
		}
	}
}

var (
	actionRe   = regexp.MustCompile(`action="([^"]*)"`)
	manifestRe = regexp.MustCompile(`name="manifest" value="([^"]*)"`)
	stateRe    = regexp.MustCompile(`name="state" value="([^"]*)"`)
)

func field(t *testing.T, re *regexp.Regexp, page string) string {
	t.Helper()
	m := re.FindStringSubmatch(page)
	if m == nil {
		t.Fatalf("page lacks %s:\n%s", re, page)
	}
	return html.UnescapeString(m[1])
}

func TestStartPagePostsTheManifestAndState(t *testing.T) {
	api := newFakeAPI(t, created)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := launch(t, ctx, Flow{Repo: github.Repo{Owner: "acme", Name: "repo"}, APIBase: api.srv.URL})

	if !strings.HasPrefix(r.start, "http://127.0.0.1:") || !strings.HasSuffix(r.start, "/start") {
		t.Fatalf("start URL = %q", r.start)
	}
	if !strings.Contains(r.out.String(), r.start) {
		t.Fatalf("Out lacks the start URL:\n%s", r.out)
	}
	status, header, page := getWithHeader(t, r.start)
	if status != http.StatusOK {
		t.Fatalf("status = %d", status)
	}
	checkPageHeaders(t, header)
	if got, want := field(t, actionRe, page), "https://github.example.test/settings/apps/new?state="+wantState; got != want {
		t.Errorf("action = %q, want %q", got, want)
	}
	if got := field(t, stateRe, page); got != wantState {
		t.Errorf("state = %q, want %q", got, wantState)
	}
	if !strings.Contains(page, "document.forms[0].submit()") {
		t.Error("page does not submit itself")
	}

	var m map[string]any
	if err := json.Unmarshal([]byte(field(t, manifestRe, page)), &m); err != nil {
		t.Fatalf("manifest is not JSON: %v", err)
	}
	want := map[string]any{
		"name":            "modyard-repo",
		"url":             "https://github.example.test/acme/repo",
		"hook_attributes": map[string]any{"active": false},
		"redirect_url":    r.base() + "/callback",
		"public":          false,
		"default_permissions": map[string]any{
			"contents":      "write",
			"pull_requests": "write",
			"metadata":      "read",
		},
	}
	if !reflect.DeepEqual(m, want) {
		t.Errorf("manifest = %v\nwant %v", m, want)
	}

	cancel()
	if _, err := r.wait(t); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

func TestStartPageEscapesTheManifest(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := launch(t, ctx, Flow{Repo: github.Repo{Owner: "o", Name: `"><script>x</script>`}})
	_, page := get(t, r.start)
	if strings.Contains(page, "<script>x") {
		t.Fatalf("page carries unescaped markup:\n%s", page)
	}
	cancel()
	_, _ = r.wait(t)
}

func TestOrgActionURL(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := launch(t, ctx, Flow{Repo: github.Repo{Owner: "acme", Name: "repo"}, Org: "acme"})
	_, page := get(t, r.start)
	want := "https://github.example.test/organizations/acme/settings/apps/new?state=" + wantState
	if got := field(t, actionRe, page); got != want {
		t.Errorf("action = %q, want %q", got, want)
	}
	cancel()
	_, _ = r.wait(t)
}

func TestCallbackRejectsWrongStateAndExchangesOnRightState(t *testing.T) {
	release := make(chan struct{})
	api := newFakeAPI(t, func(w http.ResponseWriter, r *http.Request) {
		<-release
		created(w, r)
	})
	r := launch(t, context.Background(), Flow{Repo: github.Repo{Owner: "acme", Name: "repo"}, APIBase: api.srv.URL})

	for _, q := range []string{
		"?code=c1&state=" + strings.Repeat("0", len(wantState)),
		"?code=c1&state=wrong",
		"?code=c1",
		"?state=" + wantState,
	} {
		if status, _ := get(t, r.base()+"/callback"+q); status != http.StatusBadRequest {
			t.Errorf("%s: status = %d, want 400", q, status)
		}
	}
	if n := api.calls.Load(); n != 0 {
		t.Fatalf("code exchanged %d times on a rejected callback", n)
	}

	first := make(chan int, 1)
	go func() {
		resp, err := http.Get(r.base() + "/callback?code=the-code&state=" + wantState)
		if err != nil {
			first <- 0
			return
		}
		_ = resp.Body.Close()
		first <- resp.StatusCode
	}()
	deadline := time.Now().Add(10 * time.Second)
	for api.calls.Load() == 0 {
		if time.Now().After(deadline) {
			t.Fatal("code never exchanged")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if status, _ := get(t, r.base()+"/callback?code=again&state="+wantState); status != http.StatusBadRequest {
		t.Errorf("second callback status = %d, want 400", status)
	}
	close(release)
	if status := <-first; status != http.StatusOK {
		t.Errorf("callback status = %d, want 200", status)
	}

	app, err := r.wait(t)
	if err != nil {
		t.Fatalf("CreateApp: %v", err)
	}
	if app.ID != 42 || app.Slug != "modyard-repo" || string(app.PEM) != testPEM {
		t.Errorf("app = %v", app)
	}
	if n := api.calls.Load(); n != 1 {
		t.Errorf("code exchanged %d times, want 1", n)
	}
	api.mu.Lock()
	defer api.mu.Unlock()
	if api.method != http.MethodPost || api.path != "/app-manifests/the-code/conversions" {
		t.Errorf("request = %s %s", api.method, api.path)
	}
	for k, v := range map[string]string{
		"Accept":               "application/vnd.github+json",
		"X-GitHub-Api-Version": "2022-11-28",
		"User-Agent":           "modyard",
	} {
		if got := api.headers.Get(k); got != v {
			t.Errorf("%s = %q, want %q", k, got, v)
		}
	}
	if got := api.headers.Get("Authorization"); got != "" {
		t.Errorf("Authorization = %q, want none", got)
	}
	if strings.Contains(r.out.String(), testPEM) {
		t.Errorf("Out carries the private key:\n%s", r.out)
	}
	if !strings.Contains(r.out.String(), "modyard-repo") {
		t.Errorf("Out does not report the App:\n%s", r.out)
	}
	if _, err := http.Get(r.start); err == nil {
		t.Error("server still serving after CreateApp returned")
	}
}

func TestCallbackSuccessPageNamesTheApp(t *testing.T) {
	api := newFakeAPI(t, created)
	r := launch(t, context.Background(), Flow{Repo: github.Repo{Owner: "acme", Name: "repo"}, APIBase: api.srv.URL})
	status, header, page := getWithHeader(t, r.base()+"/callback?code=c&state="+wantState)
	if status != http.StatusOK || !strings.Contains(page, "modyard-repo") || strings.Contains(page, testPEM) {
		t.Errorf("status %d, page:\n%s", status, page)
	}
	checkPageHeaders(t, header)
	if _, err := r.wait(t); err != nil {
		t.Fatal(err)
	}
}

func TestCallbackRejectsAMalformedCodeAndExchangesAWellFormedOne(t *testing.T) {
	api := newFakeAPI(t, created)
	r := launch(t, context.Background(), Flow{Repo: github.Repo{Owner: "o", Name: "r"}, APIBase: api.srv.URL})
	for _, code := range []string{
		"a/b",
		"..",
		"a%3Fb",
		"a b",
		"A.",
		"%C3%A9",
		strings.Repeat("a", maxCodeLen+1),
	} {
		if status, _ := get(t, r.base()+"/callback?state="+wantState+"&code="+code); status != http.StatusBadRequest {
			t.Errorf("code %q: status = %d, want 400", code, status)
		}
	}
	if n := api.calls.Load(); n != 0 {
		t.Fatalf("code exchanged %d times on a malformed code", n)
	}

	longest := (codeAlphabet + strings.Repeat("z", maxCodeLen))[:maxCodeLen]
	if status, _ := get(t, r.base()+"/callback?state="+wantState+"&code="+longest); status != http.StatusOK {
		t.Errorf("status = %d, want 200", status)
	}
	if _, err := r.wait(t); err != nil {
		t.Fatal(err)
	}
	api.mu.Lock()
	defer api.mu.Unlock()
	if want := "/app-manifests/" + longest + "/conversions"; api.path != want {
		t.Errorf("path = %q, want %q", api.path, want)
	}
}

func TestConversionAcceptsEverySuccessStatus(t *testing.T) {
	for _, status := range []int{http.StatusOK, http.StatusCreated, 299} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			api := newFakeAPI(t, func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(status)
				_, _ = fmt.Fprintf(w, `{"id":42,"slug":"modyard-repo","pem":%q}`, testPEM)
			})
			r := launch(t, context.Background(), Flow{Repo: github.Repo{Owner: "o", Name: "r"}, APIBase: api.srv.URL})
			get(t, r.base()+"/callback?code=c&state="+wantState)
			if app, err := r.wait(t); err != nil || app.ID != 42 {
				t.Fatalf("app = %v, err = %v", app, err)
			}
		})
	}
}

func TestConversionFailures(t *testing.T) {
	for _, tc := range []struct {
		name    string
		respond func(w http.ResponseWriter, r *http.Request)
		want    string
	}{
		{"status", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusUnprocessableEntity)
			_, _ = io.WriteString(w, `{"pem":"`+testPEM+`"}`)
		}, "status 422"},
		{"above success", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusMultipleChoices)
			_, _ = fmt.Fprintf(w, `{"id":42,"slug":"modyard-repo","pem":%q}`, testPEM)
		}, "status 300"},
		{"server error", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
		}, "status 500"},
		{"bad json", func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, `{"id":1,"pem":"`+testPEM+`",`)
		}, "not valid JSON"},
		{"wrong type", func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, `{"id":"`+testPEM+`"}`)
		}, "not valid JSON"},
		{"missing pem", func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, `{"id":1,"slug":"s"}`)
		}, "lacks"},
		{"missing id", func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, `{"slug":"s","pem":"`+testPEM+`"}`)
		}, "lacks"},
		{"missing slug", func(w http.ResponseWriter, _ *http.Request) {
			_, _ = io.WriteString(w, `{"id":1,"pem":"`+testPEM+`"}`)
		}, "lacks"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api := newFakeAPI(t, tc.respond)
			r := launch(t, context.Background(), Flow{Repo: github.Repo{Owner: "o", Name: "r"}, APIBase: api.srv.URL})
			status, page := get(t, r.base()+"/callback?code=c&state="+wantState)
			if status != http.StatusBadGateway || strings.Contains(page, testPEM) {
				t.Errorf("status %d, page:\n%s", status, page)
			}
			_, err := r.wait(t)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want %q", err, tc.want)
			}
			if strings.Contains(err.Error(), testPEM) || strings.Contains(r.out.String(), testPEM) {
				t.Fatalf("private key leaked: err %v, out %s", err, r.out)
			}
		})
	}
}

func TestConversionTransportErrors(t *testing.T) {
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()
	for name, base := range map[string]string{
		"unreachable": closed.URL,
		"bad base":    "http://[::1",
	} {
		t.Run(name, func(t *testing.T) {
			r := launch(t, context.Background(), Flow{Repo: github.Repo{Owner: "o", Name: "r"}, APIBase: base})
			if status, _ := get(t, r.base()+"/callback?code=c&state="+wantState); status != http.StatusBadGateway {
				t.Errorf("status = %d", status)
			}
			if _, err := r.wait(t); err == nil {
				t.Fatal("want error")
			}
		})
	}
}

func TestBrowserOpenFailureIsNotFatal(t *testing.T) {
	api := newFakeAPI(t, created)
	f := Flow{
		Repo:    github.Repo{Owner: "o", Name: "r"},
		APIBase: api.srv.URL,
		Open:    func(string) error { return errors.New("no display") },
	}
	r := launch(t, context.Background(), f)
	waitForOut(t, r.out, "no display")
	if !strings.Contains(r.out.String(), r.start) {
		t.Fatalf("Out lacks the start URL:\n%s", r.out)
	}
	get(t, r.base()+"/callback?code=c&state="+wantState)
	if _, err := r.wait(t); err != nil {
		t.Fatal(err)
	}
}

func waitForOut(t *testing.T, out *lockedBuffer, want string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !strings.Contains(out.String(), want) {
		if time.Now().After(deadline) {
			t.Fatalf("Out never showed %q:\n%s", want, out)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// launch needs an opener to learn the URL; this test drives a nil Open through Out.
func TestNilOpenerOnlyPrintsTheURL(t *testing.T) {
	api := newFakeAPI(t, created)
	out := &lockedBuffer{}
	f := Flow{
		Repo:    github.Repo{Owner: "o", Name: "r"},
		APIBase: api.srv.URL,
		Out:     out,
		Rand:    bytes.NewReader(stateSeed),
	}
	done := make(chan error, 1)
	go func() {
		_, err := f.CreateApp(context.Background())
		done <- err
	}()
	waitForOut(t, out, "/start\n")
	start := regexp.MustCompile(`http://127\.0\.0\.1:\d+/start`).FindString(out.String())
	if start == "" {
		t.Fatalf("no start URL in Out:\n%s", out)
	}
	get(t, strings.TrimSuffix(start, "/start")+"/callback?code=c&state="+wantState)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, errors.New("entropy exhausted") }

func TestCreateAppFailsWithoutState(t *testing.T) {
	f := Flow{Rand: errReader{}, Open: func(string) error {
		t.Fatal("must not open")
		return nil
	}}
	if _, err := f.CreateApp(context.Background()); err == nil || !strings.Contains(err.Error(), "state") {
		t.Fatalf("err = %v", err)
	}
}

func TestCreateAppFailsWithoutListener(t *testing.T) {
	orig := listen
	t.Cleanup(func() { listen = orig })
	listen = func(context.Context) (net.Listener, error) { return nil, errors.New("no sockets") }
	f := Flow{Rand: bytes.NewReader(stateSeed)}
	if _, err := f.CreateApp(context.Background()); err == nil || !strings.Contains(err.Error(), "no sockets") {
		t.Fatalf("err = %v", err)
	}
}

func TestFlowDefaults(t *testing.T) {
	var f Flow
	if f.out() != io.Discard {
		t.Error("nil Out does not discard")
	}
	if c := f.client(); c.Timeout != defaultTimeout {
		t.Errorf("timeout = %v", c.Timeout)
	}
	if f.apiBase() != "https://api.github.com" || f.webBase() != "https://github.com" {
		t.Errorf("bases = %q %q", f.apiBase(), f.webBase())
	}
	if f.rand() != rand.Reader {
		t.Error("nil Rand is not crypto/rand")
	}
	c := &http.Client{}
	f = Flow{HTTP: c, APIBase: "http://api.test/", WebBase: "http://web.test/"}
	if f.client() != c || f.apiBase() != "http://api.test" || f.webBase() != "http://web.test" {
		t.Error("explicit settings not honoured")
	}
	if got := f.actionURL("s t"); got != "http://web.test/settings/apps/new?state=s+t" {
		t.Errorf("action = %q", got)
	}
}

func TestManifestNameFitsGitHubsLimit(t *testing.T) {
	long := strings.Repeat("x", 60)
	m := Flow{Repo: github.Repo{Owner: "o", Name: long}}.Manifest("http://127.0.0.1:1/callback")
	if len(m.Name) != maxNameLen || m.Name != ("modyard-" + long)[:maxNameLen] {
		t.Errorf("name = %q (%d)", m.Name, len(m.Name))
	}
	exact := strings.Repeat("y", maxNameLen-len("modyard-"))
	if m := (Flow{Repo: github.Repo{Name: exact}}).Manifest(""); m.Name != "modyard-"+exact {
		t.Errorf("name = %q", m.Name)
	}
}

func TestManifestJSON(t *testing.T) {
	m := Flow{Repo: github.Repo{Owner: "acme", Name: "repo"}}.Manifest("<redirect>")
	var back Manifest
	if err := json.Unmarshal(m.JSON(), &back); err != nil || !reflect.DeepEqual(back, m) {
		t.Fatalf("round trip = %v, %v", back, err)
	}
	if !bytes.Contains(m.JSON(), []byte("\n  \"name\"")) {
		t.Errorf("JSON not indented:\n%s", m.JSON())
	}
	if m.URL != "https://github.com/acme/repo" {
		t.Errorf("url = %q", m.URL)
	}
}

func TestAppRedactsThePrivateKey(t *testing.T) {
	app := App{ID: 7, Slug: "modyard-x", PEM: []byte(testPEM)}
	outputs := []string{app.String(), app.GoString()}
	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%d"} {
		outputs = append(outputs, fmt.Sprintf(verb, app), fmt.Sprintf(verb, &app))
	}
	outputs = append(outputs,
		fmt.Sprint(app), fmt.Sprintln(app),
		fmt.Sprintf("%+v", struct{ A App }{app}),
		fmt.Sprintf("%v", []App{app}),
	)
	b, err := json.Marshal(app)
	if err != nil {
		t.Fatal(err)
	}
	outputs = append(outputs, string(b))
	for _, s := range outputs {
		if strings.Contains(s, testPEM) || strings.Contains(s, hex.EncodeToString([]byte(testPEM))) {
			t.Errorf("output carries the private key: %s", s)
		}
	}
	if s := fmt.Sprintf("%v", app); !strings.Contains(s, "modyard-x") || !strings.Contains(s, "7") || !strings.Contains(s, redacted) {
		t.Errorf("%%v = %s", s)
	}
	if s := fmt.Sprintf("%#v", app); !strings.HasPrefix(s, "appsetup.App{") {
		t.Errorf("%%#v = %s", s)
	}
	var decoded map[string]any
	if err := json.Unmarshal(b, &decoded); err != nil || decoded["slug"] != "modyard-x" || decoded["id"] != float64(7) {
		t.Errorf("json = %s", b)
	}
}

func TestCallbackRejectsOtherMethods(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := launch(t, ctx, Flow{Repo: github.Repo{Owner: "o", Name: "r"}})
	resp, err := http.PostForm(r.base()+"/callback", url.Values{"code": {"c"}, "state": {wantState}})
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("status = %d", resp.StatusCode)
	}
	cancel()
	_, _ = r.wait(t)
}
