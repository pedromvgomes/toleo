// Package appsetup creates the GitHub App modyard releases with, through GitHub's App
// manifest flow. A loopback server hands the browser a form that posts the manifest to
// GitHub; the user confirms the App there, GitHub redirects back to the server with a
// one-time code, and the code is exchanged for the App's ID, slug and private key. The
// private key is held only in memory.
package appsetup

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"html/template"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/vipengele/modyard/internal/github"
)

const (
	defaultAPIBase   = "https://api.github.com"
	defaultWebBase   = "https://github.com"
	defaultTimeout   = 30 * time.Second
	apiVersion       = "2022-11-28"
	userAgent        = "modyard"
	maxResponseBytes = 1 << 20
	stateBytes       = 32
	shutdownTimeout  = 5 * time.Second
	// readHeaderTimeout bounds how long the loopback server waits for a request's headers.
	readHeaderTimeout = 10 * time.Second

	// maxNameLen is the longest App name GitHub accepts.
	maxNameLen = 34

	// maxCodeLen is the longest manifest code the callback accepts.
	maxCodeLen = 128
	// codeAlphabet holds every byte a manifest code may contain.
	codeAlphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"
)

// listen opens the loopback listener the flow serves on. Binding 127.0.0.1 keeps the
// server unreachable from other hosts; port 0 lets the kernel pick a free port.
var listen = func(ctx context.Context) (net.Listener, error) {
	var lc net.ListenConfig
	return lc.Listen(ctx, "tcp", "127.0.0.1:0")
}

// App is the GitHub App the manifest flow created. Its private key never leaves memory.
type App struct {
	ID   int64
	Slug string
	// PEM is the App's private key. Every textual form of App redacts it.
	PEM []byte
}

const redacted = "[redacted]"

// String describes the App with its private key redacted.
func (a App) String() string {
	return fmt.Sprintf("{ID:%d Slug:%s PEM:%s}", a.ID, a.Slug, redacted)
}

// GoString describes the App as Go syntax with its private key redacted.
func (a App) GoString() string {
	return fmt.Sprintf("appsetup.App{ID:%d, Slug:%q, PEM:%s}", a.ID, a.Slug, redacted)
}

// Format writes the App for every fmt verb with its private key redacted: GoString for
// %#v and String for everything else, so no verb reaches the PEM bytes.
func (a App) Format(f fmt.State, verb rune) {
	if verb == 'v' && f.Flag('#') {
		_, _ = io.WriteString(f, a.GoString())
		return
	}
	_, _ = io.WriteString(f, a.String())
}

// MarshalJSON encodes the App with its private key redacted.
func (a App) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		ID   int64  `json:"id"`
		Slug string `json:"slug"`
		PEM  string `json:"pem"`
	}{a.ID, a.Slug, redacted})
}

// HookAttributes configures the App's webhook. modyard never receives webhooks.
type HookAttributes struct {
	Active bool `json:"active"`
}

// Manifest is the GitHub App manifest the flow posts to GitHub.
type Manifest struct {
	Name               string            `json:"name"`
	URL                string            `json:"url"`
	HookAttributes     HookAttributes    `json:"hook_attributes"`
	RedirectURL        string            `json:"redirect_url"`
	Public             bool              `json:"public"`
	DefaultPermissions map[string]string `json:"default_permissions"`
}

// JSON returns the manifest as indented JSON.
func (m Manifest) JSON() []byte {
	// A Manifest holds only strings, bools and a string map, which always marshal.
	b, _ := json.MarshalIndent(m, "", "  ")
	return b
}

// Flow runs GitHub's App manifest flow for one repository.
type Flow struct {
	Repo github.Repo
	// Org, when non-empty, is the organization the App is created under; otherwise the
	// App belongs to the signed-in user.
	Org string
	// Open shows the start URL to the user. Nil means the URL is only printed.
	Open Opener
	// Out receives the start URL and progress messages. Nil discards them.
	Out io.Writer
	// HTTP exchanges the code. Nil selects a client with a 30 second timeout.
	HTTP *http.Client
	// APIBase is the REST API root. Empty selects https://api.github.com.
	APIBase string
	// WebBase is the host the manifest form posts to. Empty selects https://github.com.
	WebBase string
	// Rand is the source of the state token. Nil selects crypto/rand.
	Rand io.Reader
}

func (f Flow) out() io.Writer {
	if f.Out == nil {
		return io.Discard
	}
	return f.Out
}

func (f Flow) client() *http.Client {
	if f.HTTP == nil {
		return &http.Client{Timeout: defaultTimeout}
	}
	return f.HTTP
}

func (f Flow) apiBase() string {
	if f.APIBase == "" {
		return defaultAPIBase
	}
	return strings.TrimRight(f.APIBase, "/")
}

func (f Flow) webBase() string {
	if f.WebBase == "" {
		return defaultWebBase
	}
	return strings.TrimRight(f.WebBase, "/")
}

func (f Flow) rand() io.Reader {
	if f.Rand == nil {
		return rand.Reader
	}
	return f.Rand
}

// Manifest returns the manifest for the repository's App, with redirectURL as the
// address GitHub sends the browser back to. The name is modyard-<repo>, cut to the
// length GitHub accepts.
func (f Flow) Manifest(redirectURL string) Manifest {
	name := "modyard-" + f.Repo.Name
	return Manifest{
		Name:           name[:min(len(name), maxNameLen)],
		URL:            f.webBase() + "/" + url.PathEscape(f.Repo.Owner) + "/" + url.PathEscape(f.Repo.Name),
		HookAttributes: HookAttributes{Active: false},
		RedirectURL:    redirectURL,
		Public:         false,
		DefaultPermissions: map[string]string{
			"contents":      "write",
			"pull_requests": "write",
			"metadata":      "read",
		},
	}
}

// actionURL is where the manifest form posts: the user's or the organization's new-App
// page, carrying state as GitHub's manifest flow requires.
func (f Flow) actionURL(state string) string {
	path := "/settings/apps/new"
	if f.Org != "" {
		path = "/organizations/" + url.PathEscape(f.Org) + path
	}
	return f.webBase() + path + "?state=" + url.QueryEscape(state)
}

var startPage = template.Must(template.New("start").Parse(`<!DOCTYPE html>
<html><head><meta charset="utf-8"><title>modyard: create the GitHub App</title></head>
<body>
<form method="post" action="{{.Action}}">
<input type="hidden" name="manifest" value="{{.Manifest}}">
<input type="hidden" name="state" value="{{.State}}">
<p>Continue to GitHub to create the App <strong>{{.Name}}</strong>.</p>
<button type="submit">Continue to GitHub</button>
</form>
<script>document.forms[0].submit();</script>
</body></html>
`))

var donePage = template.Must(template.New("done").Parse(`<!DOCTYPE html>
<html><head><meta charset="utf-8"><title>modyard: GitHub App created</title></head>
<body><p>The GitHub App <strong>{{.}}</strong> is created. You can close this tab and return to the terminal.</p></body></html>
`))

// pageHeaders are the headers of every page the loopback server serves. The start page
// carries the state token, so no cache may keep a page.
var pageHeaders = map[string]string{
	"Content-Type":           "text/html; charset=utf-8",
	"Cache-Control":          "no-store",
	"X-Content-Type-Options": "nosniff",
}

// writePage renders page with data as an HTML response carrying pageHeaders.
func writePage(w http.ResponseWriter, page *template.Template, data any) {
	for k, v := range pageHeaders {
		w.Header().Set(k, v)
	}
	_ = page.Execute(w, data)
}

// manifestCode returns the callback's code when it has the shape of a manifest code: 1 to
// maxCodeLen bytes, each a letter, a digit, '-' or '_'. It returns "" for any other code.
// Every byte of the result is taken from codeAlphabet rather than from code, so the
// conversion URL holds nothing from the request beyond a sequence of those bytes.
func manifestCode(code string) string {
	if len(code) > maxCodeLen {
		return ""
	}
	b := make([]byte, len(code))
	for i := range len(code) {
		j := strings.IndexByte(codeAlphabet, code[i])
		if j < 0 {
			return ""
		}
		b[i] = codeAlphabet[j]
	}
	return string(b)
}

// result is what the callback hands back to CreateApp.
type result struct {
	app App
	err error
}

// CreateApp runs the manifest flow and returns the App GitHub created. It blocks until
// GitHub's redirect reaches the callback with the right state, or until ctx is done, in
// which case it returns ctx's error. The loopback server is shut down before it returns.
func (f Flow) CreateApp(ctx context.Context) (App, error) {
	raw := make([]byte, stateBytes)
	if _, err := io.ReadFull(f.rand(), raw); err != nil {
		return App{}, fmt.Errorf("generate state: %w", err)
	}
	state := hex.EncodeToString(raw)

	ln, err := listen(ctx)
	if err != nil {
		return App{}, fmt.Errorf("listen on loopback: %w", err)
	}
	base := "http://" + ln.Addr().String()
	manifest := f.Manifest(base + "/callback")

	results := make(chan result, 1)
	var consumed atomic.Bool
	mux := http.NewServeMux()
	mux.HandleFunc("GET /start", func(w http.ResponseWriter, _ *http.Request) {
		writePage(w, startPage, map[string]string{
			"Action":   f.actionURL(state),
			"Manifest": string(manifest.JSON()),
			"State":    state,
			"Name":     manifest.Name,
		})
	})
	mux.HandleFunc("GET /callback", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		got := q.Get("state")
		if subtle.ConstantTimeCompare([]byte(got), []byte(state)) != 1 {
			http.Error(w, "state does not match", http.StatusBadRequest)
			return
		}
		code := manifestCode(q.Get("code"))
		if code == "" {
			http.Error(w, "missing or malformed code", http.StatusBadRequest)
			return
		}
		// GitHub's code is single-use, so only the first valid callback exchanges it.
		if !consumed.CompareAndSwap(false, true) {
			http.Error(w, "state already used", http.StatusBadRequest)
			return
		}
		app, err := f.exchange(ctx, code)
		if err != nil {
			http.Error(w, "modyard could not finish creating the GitHub App; see the terminal", http.StatusBadGateway)
		} else {
			writePage(w, donePage, app.Slug)
		}
		results <- result{app: app, err: err}
	})
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: readHeaderTimeout}
	go func() { _ = srv.Serve(ln) }()
	defer func() {
		sctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
		defer cancel()
		_ = srv.Shutdown(sctx)
	}()

	startURL := base + "/start"
	out := f.out()
	_, _ = fmt.Fprintf(out, "Open this URL to create the GitHub App: %s\n", startURL)
	if f.Open != nil {
		if err := f.Open(startURL); err != nil {
			_, _ = fmt.Fprintf(out, "Could not open a browser (%v); open the URL above yourself.\n", err)
		}
	}
	_, _ = fmt.Fprintln(out, "Waiting for GitHub to redirect back...")

	select {
	case res := <-results:
		if res.err != nil {
			return App{}, res.err
		}
		_, _ = fmt.Fprintf(out, "Created GitHub App %s (ID %d).\n", res.app.Slug, res.app.ID)
		return res.app, nil
	case <-ctx.Done():
		return App{}, ctx.Err()
	}
}

// exchange converts the manifest code into the App. code is a result of manifestCode,
// so it is a single path segment needing no escaping. Errors never carry the response
// body, which holds the private key.
func (f Flow) exchange(ctx context.Context, code string) (App, error) {
	endpoint := f.apiBase() + "/app-manifests/" + code + "/conversions"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, nil)
	if err != nil {
		return App{}, fmt.Errorf("build app manifest conversion request: %w", err)
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", apiVersion)
	req.Header.Set("User-Agent", userAgent)
	resp, err := f.client().Do(req)
	if err != nil {
		return App{}, fmt.Errorf("exchange app manifest code: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return App{}, errors.New("exchange app manifest code: GitHub returned status " + strconv.Itoa(resp.StatusCode))
	}
	var wire struct {
		ID   int64  `json:"id"`
		Slug string `json:"slug"`
		PEM  string `json:"pem"`
	}
	// A decode error can quote the body, so it is replaced rather than wrapped.
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxResponseBytes)).Decode(&wire); err != nil {
		return App{}, errors.New("exchange app manifest code: response is not valid JSON")
	}
	if wire.ID <= 0 || wire.Slug == "" || wire.PEM == "" {
		return App{}, errors.New("exchange app manifest code: response lacks the App id, slug or private key")
	}
	return App{ID: wire.ID, Slug: wire.Slug, PEM: []byte(wire.PEM)}, nil
}
