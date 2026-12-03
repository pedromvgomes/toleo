package github

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

const (
	defaultBaseURL   = "https://api.github.com"
	defaultTimeout   = 30 * time.Second
	apiVersion       = "2022-11-28"
	userAgent        = "modyard"
	maxResponseBytes = 16 << 20
)

// RateLimitError is returned when GitHub refuses a request because the rate limit is
// exhausted.
type RateLimitError struct {
	Method string
	Path   string
	// Reset is when requests succeed again. It is the zero time when GitHub did not say.
	Reset   time.Time
	Message string
}

func (e *RateLimitError) Error() string {
	msg := fmt.Sprintf("github: %s %s: rate limit exceeded", e.Method, e.Path)
	if !e.Reset.IsZero() {
		msg += ", resets at " + e.Reset.UTC().Format(time.RFC3339)
	}
	if e.Message != "" {
		msg += ": " + e.Message
	}
	return msg
}

// REST is a Client that talks to the GitHub REST API about one repository.
type REST struct {
	repo   Repo
	token  string
	client *http.Client
	base   string
}

var _ Client = (*REST)(nil)

// NewREST returns a Client for repo that authenticates with token. A nil httpClient
// selects a client with a 30 second timeout; an empty baseURL selects https://api.github.com.
func NewREST(repo Repo, token string, httpClient *http.Client, baseURL string) *REST {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: defaultTimeout}
	}
	if baseURL == "" {
		baseURL = defaultBaseURL
	}
	return &REST{repo: repo, token: token, client: httpClient, base: strings.TrimRight(baseURL, "/")}
}

type wirePR struct {
	Number  int    `json:"number"`
	HTMLURL string `json:"html_url"`
	Title   string `json:"title"`
	Body    string `json:"body"`
	Head    struct {
		Ref string `json:"ref"`
	} `json:"head"`
	Base struct {
		Ref string `json:"ref"`
	} `json:"base"`
}

func (w wirePR) pr() *PR {
	return &PR{Number: w.Number, URL: w.HTMLURL, Title: w.Title, Body: w.Body, Head: w.Head.Ref, Base: w.Base.Ref}
}

type wireRelease struct {
	ID        int64       `json:"id"`
	TagName   string      `json:"tag_name"`
	Name      string      `json:"name"`
	Body      string      `json:"body"`
	HTMLURL   string      `json:"html_url"`
	Draft     bool        `json:"draft"`
	UploadURL string      `json:"upload_url"`
	Assets    []wireAsset `json:"assets"`
}

type wireAsset struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

func (w wireRelease) release() *Release {
	rel := &Release{ID: w.ID, TagName: w.TagName, Name: w.Name, Body: w.Body, URL: w.HTMLURL, Draft: w.Draft, UploadURL: w.UploadURL}
	for _, a := range w.Assets {
		rel.Assets = append(rel.Assets, Asset(a))
	}
	return rel
}

// repoPath returns the escaped API path of the repository followed by suffix.
func (r *REST) repoPath(suffix string) string {
	return "/repos/" + url.PathEscape(r.repo.Owner) + "/" + url.PathEscape(r.repo.Name) + suffix
}

// FindOpenPR returns the first open pull request from head into base, or nil, nil.
func (r *REST) FindOpenPR(head, base string) (*PR, error) {
	q := url.Values{}
	q.Set("state", "open")
	q.Set("head", r.repo.Owner+":"+head)
	q.Set("base", base)
	q.Set("per_page", "100")
	var found *PR
	err := getAll(r, r.repoPath("/pulls")+"?"+q.Encode(), func(page []wirePR) {
		if found == nil && len(page) > 0 {
			found = page[0].pr()
		}
	})
	if err != nil {
		return nil, err
	}
	return found, nil
}

// CreatePR opens a pull request from head into base.
func (r *REST) CreatePR(head, base, title, body string) (*PR, error) {
	var w wirePR
	in := map[string]string{"title": title, "head": head, "base": base, "body": body}
	if _, err := r.send(http.MethodPost, r.repoPath("/pulls"), in, &w); err != nil {
		return nil, err
	}
	return w.pr(), nil
}

// UpdatePR replaces the title and body of pull request number.
func (r *REST) UpdatePR(number int, title, body string) (*PR, error) {
	var w wirePR
	in := map[string]string{"title": title, "body": body}
	if _, err := r.send(http.MethodPatch, r.repoPath("/pulls/"+strconv.Itoa(number)), in, &w); err != nil {
		return nil, err
	}
	return w.pr(), nil
}

// GetReleaseByTag returns the release for tag, or ErrNotFound.
func (r *REST) GetReleaseByTag(tag string) (*Release, error) {
	var w wireRelease
	if _, err := r.send(http.MethodGet, r.repoPath("/releases/tags/"+url.PathEscape(tag)), nil, &w); err != nil {
		return nil, err
	}
	return w.release(), nil
}

// CreateRelease creates a release for tag, sending target as target_commitish so a tag
// GitHub has to create lands on target. GitHub ignores target for a tag that exists.
func (r *REST) CreateRelease(tag, target, name, body string, draft bool) (*Release, error) {
	var w wireRelease
	in := map[string]any{"tag_name": tag, "target_commitish": target, "name": name, "body": body, "draft": draft}
	if _, err := r.send(http.MethodPost, r.repoPath("/releases"), in, &w); err != nil {
		return nil, err
	}
	return w.release(), nil
}

// FindRelease lists the repository's releases and returns the first whose tag_name is
// tag. GET /releases/tags/{tag} never returns a draft, so the list is the only way to
// find one.
func (r *REST) FindRelease(tag string) (*Release, error) {
	var found *Release
	err := getAll(r, r.repoPath("/releases?per_page=100"), func(page []wireRelease) {
		for _, w := range page {
			if found == nil && w.TagName == tag {
				found = w.release()
			}
		}
	})
	if err != nil {
		return nil, err
	}
	if found == nil {
		return nil, fmt.Errorf("github: release for tag %q: %w", tag, ErrNotFound)
	}
	return found, nil
}

// UploadAsset posts body to rel's upload URL as asset name. The upload URL is used as
// GitHub returned it, because its host is not the API's (uploads.github.com, or
// /api/uploads on GitHub Enterprise Server); a URL that is not http or https is refused.
// The body is sent with an explicit Content-Length, never chunked, which the upload
// endpoint requires.
func (r *REST) UploadAsset(rel Release, name string, body io.ReadSeeker, contentType string) error {
	template, _, _ := strings.Cut(rel.UploadURL, "{")
	u, err := url.Parse(template)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("github: release %d has upload URL %q, want an http or https URL", rel.ID, rel.UploadURL)
	}
	u.RawQuery = url.Values{"name": {name}}.Encode()
	size, err := body.Seek(0, io.SeekEnd)
	if err == nil {
		_, err = body.Seek(0, io.SeekStart)
	}
	if err != nil {
		return fmt.Errorf("github: upload %s to release %d: %w", name, rel.ID, err)
	}
	// The request takes no ownership of body: closing it is the caller's business.
	var content io.Reader = io.NopCloser(body)
	if size == 0 {
		content = http.NoBody
	}
	// u is an absolute http(s) URL parsed above, so building the request cannot fail.
	req, _ := http.NewRequest(http.MethodPost, u.String(), content)
	req.ContentLength = size
	req.Header.Set("Content-Type", contentType)
	_, err = r.do(req, nil)
	return err
}

// DeleteAsset deletes the release asset with id.
func (r *REST) DeleteAsset(id int64) error {
	_, err := r.send(http.MethodDelete, r.repoPath("/releases/assets/"+strconv.FormatInt(id, 10)), nil, nil)
	return err
}

// PublishRelease sets draft to false on the release with id.
func (r *REST) PublishRelease(id int64) (*Release, error) {
	var w wireRelease
	in := map[string]any{"draft": false}
	if _, err := r.send(http.MethodPatch, r.repoPath("/releases/"+strconv.FormatInt(id, 10)), in, &w); err != nil {
		return nil, err
	}
	return w.release(), nil
}

// getAll fetches target and every page its Link headers announce, decoding each page into
// a P and handing it to add.
func getAll[P any](r *REST, target string, add func(P)) error {
	for target != "" {
		var page P
		hdr, err := r.send(http.MethodGet, target, nil, &page)
		if err != nil {
			return err
		}
		add(page)
		if target, err = r.nextPage(hdr.Values("Link")); err != nil {
			return err
		}
	}
	return nil
}

// nextPage returns the rel="next" target from Link headers as a path relative to the API
// base. A link to another host is refused, because following it would send the token there.
func (r *REST) nextPage(links []string) (string, error) {
	for _, header := range links {
		for _, part := range strings.Split(header, ",") {
			ref, params, _ := strings.Cut(part, ";")
			if !strings.Contains(params, `rel="next"`) {
				continue
			}
			next := strings.Trim(strings.TrimSpace(ref), "<>")
			if !strings.HasPrefix(next, r.base+"/") {
				return "", fmt.Errorf("github: pagination link %q is outside %s", next, r.base)
			}
			return strings.TrimPrefix(next, r.base), nil
		}
	}
	return "", nil
}

// send performs one JSON request. target is the escaped path and query below the API
// base. A non-nil in is sent as JSON; a non-nil out receives the decoded response.
func (r *REST) send(method, target string, in, out any) (http.Header, error) {
	var body io.Reader
	if in != nil {
		// Every body is a map of strings and booleans, which always marshals.
		raw, _ := json.Marshal(in)
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequest(method, r.base+target, body)
	if err != nil {
		return nil, fmt.Errorf("github: build %s %s: %w", method, target, err)
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return r.do(req, out)
}

// do authenticates req, performs it and maps a non-2xx response to an error. A non-nil
// out receives the decoded response.
func (r *REST) do(req *http.Request, out any) (http.Header, error) {
	method := req.Method
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("Authorization", "Bearer "+r.token)
	req.Header.Set("X-GitHub-Api-Version", apiVersion)
	req.Header.Set("User-Agent", userAgent)
	resp, err := r.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("github: %s %s: %w", method, req.URL.Path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return nil, fmt.Errorf("github: read %s %s: %w", method, req.URL.Path, err)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return nil, statusError(method, req.URL.Path, resp, data)
	}
	if out != nil {
		if err := json.Unmarshal(data, out); err != nil {
			return nil, fmt.Errorf("github: decode %s %s: %w", method, req.URL.Path, err)
		}
	}
	return resp.Header, nil
}

// statusError maps a non-2xx response to an error. The message is GitHub's own and never
// holds the token.
func statusError(method, path string, resp *http.Response, data []byte) error {
	var msg struct {
		Message string `json:"message"`
	}
	_ = json.Unmarshal(data, &msg)
	switch {
	case resp.StatusCode == http.StatusTooManyRequests,
		resp.StatusCode == http.StatusForbidden && rateLimited(resp.Header):
		return &RateLimitError{Method: method, Path: path, Reset: rateLimitReset(resp.Header), Message: msg.Message}
	case resp.StatusCode == http.StatusUnauthorized, resp.StatusCode == http.StatusForbidden:
		return fmt.Errorf("github: %s %s: %w: %s", method, path, ErrUnauthorized, msg.Message)
	case resp.StatusCode == http.StatusNotFound:
		return fmt.Errorf("github: %s %s: %w: %s", method, path, ErrNotFound, msg.Message)
	}
	return fmt.Errorf("github: %s %s: status %d: %s", method, path, resp.StatusCode, msg.Message)
}

func rateLimited(h http.Header) bool {
	return h.Get("X-RateLimit-Remaining") == "0" || h.Get("Retry-After") != ""
}

// rateLimitReset returns when the limit lifts, from X-RateLimit-Reset (epoch seconds) or
// Retry-After (seconds from now), or the zero time when neither parses.
func rateLimitReset(h http.Header) time.Time {
	if n, err := strconv.ParseInt(h.Get("X-RateLimit-Reset"), 10, 64); err == nil {
		return time.Unix(n, 0)
	}
	if n, err := strconv.Atoi(h.Get("Retry-After")); err == nil {
		return time.Now().Add(time.Duration(n) * time.Second)
	}
	return time.Time{}
}
