package github

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

const testToken = "tok-s3cret"

type seen struct {
	method, path, rawQuery string
	header                 http.Header
	body                   string
}

// serve starts a server that records each request and answers with handler.
func serve(t *testing.T, handler func(w http.ResponseWriter, r *http.Request, n int)) (*REST, *[]seen) {
	t.Helper()
	var reqs []seen
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		reqs = append(reqs, seen{r.Method, r.URL.EscapedPath(), r.URL.RawQuery, r.Header.Clone(), string(b)})
		handler(w, r, len(reqs))
	}))
	t.Cleanup(srv.Close)
	return NewREST(Repo{Owner: "own", Name: "rep"}, testToken, srv.Client(), srv.URL+"/"), &reqs
}

func reply(status int, body string) func(http.ResponseWriter, *http.Request, int) {
	return func(w http.ResponseWriter, _ *http.Request, _ int) {
		w.WriteHeader(status)
		_, _ = io.WriteString(w, body)
	}
}

func checkHeaders(t *testing.T, s seen, hasBody bool) {
	t.Helper()
	want := map[string]string{
		"Authorization":        "Bearer " + testToken,
		"Accept":               "application/vnd.github+json",
		"X-GitHub-Api-Version": "2022-11-28",
		"User-Agent":           "modyard",
	}
	for k, v := range want {
		if got := s.header.Get(k); got != v {
			t.Errorf("%s = %q, want %q", k, got, v)
		}
	}
	ct := s.header.Get("Content-Type")
	if hasBody && ct != "application/json" {
		t.Errorf("Content-Type = %q", ct)
	}
	if !hasBody && ct != "" {
		t.Errorf("unexpected Content-Type %q", ct)
	}
}

func checkJSON(t *testing.T, got string, want map[string]string) {
	t.Helper()
	var m map[string]string
	if err := json.Unmarshal([]byte(got), &m); err != nil {
		t.Fatalf("body %q: %v", got, err)
	}
	if len(m) != len(want) {
		t.Errorf("body = %v, want %v", m, want)
	}
	for k, v := range want {
		if m[k] != v {
			t.Errorf("body[%s] = %q, want %q", k, m[k], v)
		}
	}
}

const prJSON = `{"number":7,"html_url":"https://x/pull/7","title":"T","body":null,"head":{"ref":"h"},"base":{"ref":"b"}}`

func wantPR(t *testing.T, pr *PR) {
	t.Helper()
	want := PR{Number: 7, URL: "https://x/pull/7", Title: "T", Head: "h", Base: "b"}
	if pr == nil || *pr != want {
		t.Errorf("pr = %+v, want %+v", pr, want)
	}
}

func TestNewRESTDefaults(t *testing.T) {
	r := NewREST(Repo{}, "t", nil, "")
	if r.base != "https://api.github.com" || r.client == nil || r.client.Timeout <= 0 {
		t.Errorf("defaults = %q %+v", r.base, r.client)
	}
}

func TestFindOpenPR(t *testing.T) {
	c, reqs := serve(t, reply(200, "["+prJSON+"]"))
	pr, err := c.FindOpenPR("h", "b")
	if err != nil {
		t.Fatal(err)
	}
	wantPR(t, pr)
	s := (*reqs)[0]
	if s.method != "GET" || s.path != "/repos/own/rep/pulls" {
		t.Errorf("request = %s %s", s.method, s.path)
	}
	if s.rawQuery != "base=b&head=own%3Ah&per_page=100&state=open" {
		t.Errorf("query = %q", s.rawQuery)
	}
	checkHeaders(t, s, false)
}

func TestFindOpenPRNone(t *testing.T) {
	c, _ := serve(t, reply(200, "[]"))
	pr, err := c.FindOpenPR("h", "b")
	if pr != nil || err != nil {
		t.Errorf("got %+v, %v", pr, err)
	}
}

func TestFindOpenPRPaginates(t *testing.T) {
	var base string
	c, reqs := serve(t, func(w http.ResponseWriter, r *http.Request, n int) {
		if n == 1 {
			w.Header().Add("Link", `<`+base+`/repos/own/rep/pulls?page=0>; rel="prev", <`+base+`/repos/own/rep/pulls?page=2>; rel="next"`)
			_, _ = io.WriteString(w, "[]")
			return
		}
		_, _ = io.WriteString(w, "["+prJSON+"]")
	})
	base = c.base
	pr, err := c.FindOpenPR("h", "b")
	if err != nil {
		t.Fatal(err)
	}
	wantPR(t, pr)
	if len(*reqs) != 2 || (*reqs)[1].rawQuery != "page=2" {
		t.Errorf("requests = %+v", *reqs)
	}
}

func TestPaginationRefusesForeignHost(t *testing.T) {
	c, _ := serve(t, func(w http.ResponseWriter, _ *http.Request, _ int) {
		w.Header().Set("Link", `<https://evil.example/x?page=2>; rel="next"`)
		_, _ = io.WriteString(w, "[]")
	})
	_, err := c.FindOpenPR("h", "b")
	if err == nil || !strings.Contains(err.Error(), "outside") {
		t.Errorf("err = %v", err)
	}
}

func TestNextPageRefusalReturnsNoTarget(t *testing.T) {
	c := NewREST(Repo{Owner: "own", Name: "rep"}, testToken, nil, "https://api.example")
	next, err := c.nextPage([]string{`<https://evil.example/x?page=2>; rel="next"`})
	if err == nil || next != "" {
		t.Errorf("got %q, %v", next, err)
	}
}

func TestSuccessStatusUpperBound(t *testing.T) {
	c, _ := serve(t, reply(299, `{"key_id":"k1","key":"abc"}`))
	id, key, err := c.RepoPublicKey()
	if err != nil || id != "k1" || key != "abc" {
		t.Errorf("got %q %q %v", id, key, err)
	}
}

func TestCreatePR(t *testing.T) {
	c, reqs := serve(t, reply(201, prJSON))
	pr, err := c.CreatePR("h", "b", "T", "B")
	if err != nil {
		t.Fatal(err)
	}
	wantPR(t, pr)
	s := (*reqs)[0]
	if s.method != "POST" || s.path != "/repos/own/rep/pulls" {
		t.Errorf("request = %s %s", s.method, s.path)
	}
	checkJSON(t, s.body, map[string]string{"title": "T", "head": "h", "base": "b", "body": "B"})
	checkHeaders(t, s, true)
}

func TestUpdatePR(t *testing.T) {
	c, reqs := serve(t, reply(200, prJSON))
	pr, err := c.UpdatePR(7, "T", "B")
	if err != nil {
		t.Fatal(err)
	}
	wantPR(t, pr)
	s := (*reqs)[0]
	if s.method != "PATCH" || s.path != "/repos/own/rep/pulls/7" {
		t.Errorf("request = %s %s", s.method, s.path)
	}
	checkJSON(t, s.body, map[string]string{"title": "T", "body": "B"})
	checkHeaders(t, s, true)
}

func TestUpdatePRNotFound(t *testing.T) {
	c, _ := serve(t, reply(404, `{"message":"Not Found"}`))
	if _, err := c.UpdatePR(7, "T", "B"); !errors.Is(err, ErrNotFound) {
		t.Errorf("err = %v", err)
	}
}

func TestCreatePRError(t *testing.T) {
	c, _ := serve(t, reply(422, `{"message":"Validation Failed"}`))
	if _, err := c.CreatePR("h", "b", "T", "B"); err == nil {
		t.Error("want error")
	}
}

const relJSON = `{"id":9,"tag_name":"v1","name":"N","body":"B","html_url":"https://x/rel/9"}`

func wantRelease(t *testing.T, rel *Release) {
	t.Helper()
	want := Release{ID: 9, TagName: "v1", Name: "N", Body: "B", URL: "https://x/rel/9"}
	if rel == nil || *rel != want {
		t.Errorf("release = %+v, want %+v", rel, want)
	}
}

func TestGetReleaseByTag(t *testing.T) {
	c, reqs := serve(t, reply(200, relJSON))
	rel, err := c.GetReleaseByTag("mod/v1.0.0+x")
	if err != nil {
		t.Fatal(err)
	}
	wantRelease(t, rel)
	s := (*reqs)[0]
	if s.method != "GET" || s.path != "/repos/own/rep/releases/tags/mod%2Fv1.0.0+x" {
		t.Errorf("request = %s %s", s.method, s.path)
	}
	checkHeaders(t, s, false)
}

func TestGetReleaseByTagNotFound(t *testing.T) {
	c, _ := serve(t, reply(404, `{"message":"Not Found"}`))
	rel, err := c.GetReleaseByTag("v1")
	if rel != nil || !errors.Is(err, ErrNotFound) {
		t.Errorf("got %+v, %v", rel, err)
	}
}

func TestCreateRelease(t *testing.T) {
	c, reqs := serve(t, reply(201, relJSON))
	rel, err := c.CreateRelease("v1", "abc123", "N", "B")
	if err != nil {
		t.Fatal(err)
	}
	wantRelease(t, rel)
	s := (*reqs)[0]
	if s.method != "POST" || s.path != "/repos/own/rep/releases" {
		t.Errorf("request = %s %s", s.method, s.path)
	}
	checkJSON(t, s.body, map[string]string{"tag_name": "v1", "target_commitish": "abc123", "name": "N", "body": "B"})
	checkHeaders(t, s, true)
}

func TestCreateReleaseError(t *testing.T) {
	c, _ := serve(t, reply(500, ""))
	if _, err := c.CreateRelease("v1", "abc123", "N", "B"); err == nil {
		t.Error("want error")
	}
}

func TestRepoPublicKey(t *testing.T) {
	c, reqs := serve(t, reply(200, `{"key_id":"k1","key":"abc"}`))
	id, key, err := c.RepoPublicKey()
	if err != nil || id != "k1" || key != "abc" {
		t.Errorf("got %q %q %v", id, key, err)
	}
	s := (*reqs)[0]
	if s.method != "GET" || s.path != "/repos/own/rep/actions/secrets/public-key" {
		t.Errorf("request = %s %s", s.method, s.path)
	}
	checkHeaders(t, s, false)
}

func TestRepoPublicKeyError(t *testing.T) {
	c, _ := serve(t, reply(401, `{"message":"Bad credentials"}`))
	id, key, err := c.RepoPublicKey()
	if !errors.Is(err, ErrUnauthorized) || id != "" || key != "" {
		t.Errorf("got %q %q %v", id, key, err)
	}
}

func TestSetRepoSecret(t *testing.T) {
	c, reqs := serve(t, reply(201, ""))
	if err := c.SetRepoSecret("MY SECRET", "k1", []byte{0, 1, 2, 255}); err != nil {
		t.Fatal(err)
	}
	s := (*reqs)[0]
	if s.method != "PUT" || s.path != "/repos/own/rep/actions/secrets/MY%20SECRET" {
		t.Errorf("request = %s %s", s.method, s.path)
	}
	checkJSON(t, s.body, map[string]string{
		"encrypted_value": base64.StdEncoding.EncodeToString([]byte{0, 1, 2, 255}),
		"key_id":          "k1",
	})
	checkHeaders(t, s, true)
}

func TestRepoInstallations(t *testing.T) {
	var base string
	c, reqs := serve(t, func(w http.ResponseWriter, _ *http.Request, n int) {
		if n == 1 {
			w.Header().Set("Link", `<`+base+`/orgs/own/installations?per_page=100&page=2>; rel="next"`)
			_, _ = io.WriteString(w, `{"installations":[{"id":1,"app_id":10,"app_slug":"a"}]}`)
			return
		}
		_, _ = io.WriteString(w, `{"installations":[{"id":2,"app_id":20,"app_slug":"b"}]}`)
	})
	base = c.base
	got, err := c.RepoInstallations()
	if err != nil {
		t.Fatal(err)
	}
	want := []Installation{{ID: 1, AppID: 10, AppSlug: "a"}, {ID: 2, AppID: 20, AppSlug: "b"}}
	if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("got %+v", got)
	}
	s := (*reqs)[0]
	if s.method != "GET" || s.path != "/orgs/own/installations" || s.rawQuery != "per_page=100" {
		t.Errorf("request = %s %s ?%s", s.method, s.path, s.rawQuery)
	}
	checkHeaders(t, s, false)
}

func TestRepoInstallationsError(t *testing.T) {
	c, _ := serve(t, reply(404, `{"message":"Not Found"}`))
	if got, err := c.RepoInstallations(); got != nil || !errors.Is(err, ErrNotFound) {
		t.Errorf("got %+v, %v", got, err)
	}
}

func TestRepoInstallation(t *testing.T) {
	c, reqs := serve(t, reply(200, `{"id":7,"app_id":70,"app_slug":"modyard-rep"}`))
	got, err := c.RepoInstallation()
	if err != nil {
		t.Fatal(err)
	}
	if want := (Installation{ID: 7, AppID: 70, AppSlug: "modyard-rep"}); got == nil || *got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
	s := (*reqs)[0]
	if s.method != "GET" || s.path != "/repos/own/rep/installation" || s.rawQuery != "" {
		t.Errorf("request = %s %s ?%s", s.method, s.path, s.rawQuery)
	}
	checkHeaders(t, s, false)
}

func TestRepoInstallationNotFound(t *testing.T) {
	c, _ := serve(t, reply(404, `{"message":"Not Found"}`))
	if got, err := c.RepoInstallation(); got != nil || !errors.Is(err, ErrNotFound) {
		t.Errorf("got %+v, %v", got, err)
	}
}

func TestStatusMapping(t *testing.T) {
	tests := []struct {
		name   string
		status int
		hdr    map[string]string
		is     error
		text   string
	}{
		{"401", 401, nil, ErrUnauthorized, "Bad credentials"},
		{"403 permission", 403, nil, ErrUnauthorized, "Bad credentials"},
		{"404", 404, nil, ErrNotFound, "Bad credentials"},
		{"500", 500, nil, nil, "status 500: Bad credentials"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, _ := serve(t, func(w http.ResponseWriter, _ *http.Request, _ int) {
				w.WriteHeader(tt.status)
				_, _ = io.WriteString(w, `{"message":"Bad credentials"}`)
			})
			_, _, err := c.RepoPublicKey()
			if err == nil {
				t.Fatal("want error")
			}
			if tt.is != nil && !errors.Is(err, tt.is) {
				t.Errorf("err = %v, want %v", err, tt.is)
			}
			for _, want := range []string{"GET", "/repos/own/rep/actions/secrets/public-key", tt.text} {
				if !strings.Contains(err.Error(), want) {
					t.Errorf("err %q lacks %q", err, want)
				}
			}
			if strings.Contains(err.Error(), testToken) {
				t.Errorf("err leaks token: %v", err)
			}
		})
	}
}

func TestRateLimit(t *testing.T) {
	reset := time.Now().Add(time.Hour).Truncate(time.Second)
	tests := []struct {
		name   string
		status int
		hdr    map[string]string
		check  func(t *testing.T, e *RateLimitError)
	}{
		{"remaining zero", 403, map[string]string{"X-RateLimit-Remaining": "0", "X-RateLimit-Reset": strconv.FormatInt(reset.Unix(), 10)},
			func(t *testing.T, e *RateLimitError) {
				if !e.Reset.Equal(reset) {
					t.Errorf("reset = %v", e.Reset)
				}
			}},
		{"retry after", 403, map[string]string{"Retry-After": "60"},
			func(t *testing.T, e *RateLimitError) {
				if d := time.Until(e.Reset); d < 50*time.Second || d > 61*time.Second {
					t.Errorf("reset in %v", d)
				}
			}},
		{"429 without hints", 429, nil,
			func(t *testing.T, e *RateLimitError) {
				if !e.Reset.IsZero() || strings.Contains(e.Error(), "resets") {
					t.Errorf("reset = %v", e.Reset)
				}
			}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, _ := serve(t, func(w http.ResponseWriter, _ *http.Request, _ int) {
				for k, v := range tt.hdr {
					w.Header().Set(k, v)
				}
				w.WriteHeader(tt.status)
				_, _ = io.WriteString(w, `{"message":"slow down"}`)
			})
			_, _, err := c.RepoPublicKey()
			var rl *RateLimitError
			if !errors.As(err, &rl) {
				t.Fatalf("err = %v", err)
			}
			if !strings.Contains(err.Error(), "slow down") || strings.Contains(err.Error(), testToken) {
				t.Errorf("err = %v", err)
			}
			tt.check(t, rl)
		})
	}
}

func TestRateLimitErrorWithReset(t *testing.T) {
	e := &RateLimitError{Method: "GET", Path: "/p", Reset: time.Unix(0, 0)}
	if !strings.Contains(e.Error(), "resets at 1970-01-01T00:00:00Z") {
		t.Errorf("err = %v", e)
	}
}

func TestMalformedJSON(t *testing.T) {
	c, _ := serve(t, reply(200, "{not json"))
	if _, _, err := c.RepoPublicKey(); err == nil || !strings.Contains(err.Error(), "decode") {
		t.Errorf("err = %v", err)
	}
}

func TestMalformedErrorBody(t *testing.T) {
	c, _ := serve(t, reply(502, "<html>"))
	if _, _, err := c.RepoPublicKey(); err == nil || !strings.Contains(err.Error(), "status 502") {
		t.Errorf("err = %v", err)
	}
}

type failingTransport struct{}

func (failingTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("connection refused")
}

func TestTransportFailure(t *testing.T) {
	c := NewREST(Repo{Owner: "o", Name: "r"}, testToken, &http.Client{Transport: failingTransport{}}, "http://example.invalid")
	_, _, err := c.RepoPublicKey()
	if err == nil || !strings.Contains(err.Error(), "connection refused") || strings.Contains(err.Error(), testToken) {
		t.Errorf("err = %v", err)
	}
}

type brokenBody struct{}

func (brokenBody) Read([]byte) (int, error) { return 0, errors.New("reset by peer") }
func (brokenBody) Close() error             { return nil }

type brokenBodyTransport struct{}

func (brokenBodyTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: 200, Header: http.Header{}, Body: brokenBody{}}, nil
}

func TestBodyReadFailure(t *testing.T) {
	c := NewREST(Repo{Owner: "o", Name: "r"}, testToken, &http.Client{Transport: brokenBodyTransport{}}, "http://example.invalid")
	_, _, err := c.RepoPublicKey()
	if err == nil || !strings.Contains(err.Error(), "read") {
		t.Errorf("err = %v", err)
	}
}

func TestInvalidBaseURL(t *testing.T) {
	c := NewREST(Repo{Owner: "o", Name: "r"}, testToken, nil, "http://[::1")
	_, _, err := c.RepoPublicKey()
	if err == nil || !strings.Contains(err.Error(), "build") || strings.Contains(err.Error(), testToken) {
		t.Errorf("err = %v", err)
	}
}
