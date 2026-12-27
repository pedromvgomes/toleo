package github

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/pedromvgomes/toleo/internal/forge"
)

const (
	defaultBaseURL   = "https://api.github.com"
	defaultTimeout   = 30 * time.Second
	apiVersion       = "2022-11-28"
	userAgent        = "toleo"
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

// REST is a forge.Forge that talks to the GitHub REST API about one repository.
type REST struct {
	repo   Repo
	token  string
	client *http.Client
	base   string
}

var _ forge.Forge = (*REST)(nil)

// NewREST returns a forge.Forge for repo that authenticates with token. A nil httpClient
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

func (w wirePR) pr() *forge.PR {
	return &forge.PR{Number: w.Number, URL: w.HTMLURL, Title: w.Title, Body: w.Body, Head: w.Head.Ref, Base: w.Base.Ref}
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

func (w wireRelease) release() *forge.Release {
	rel := &forge.Release{ID: w.ID, Tag: w.TagName, Name: w.Name, Body: w.Body, URL: w.HTMLURL, Final: !w.Draft, UploadURL: w.UploadURL}
	for _, a := range w.Assets {
		rel.Assets = append(rel.Assets, forge.Asset(a))
	}
	return rel
}

// repoPath returns the escaped API path of the repository followed by suffix.
func (r *REST) repoPath(suffix string) string {
	return "/repos/" + url.PathEscape(r.repo.Owner) + "/" + url.PathEscape(r.repo.Name) + suffix
}

// FindOpenPR returns the first open pull request from head into base, or nil, nil.
func (r *REST) FindOpenPR(head, base string) (*forge.PR, error) {
	q := url.Values{}
	q.Set("state", "open")
	q.Set("head", r.repo.Owner+":"+head)
	q.Set("base", base)
	q.Set("per_page", "100")
	var found *forge.PR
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
func (r *REST) CreatePR(head, base, title, body string) (*forge.PR, error) {
	var w wirePR
	in := map[string]string{"title": title, "head": head, "base": base, "body": body}
	if _, err := r.send(http.MethodPost, r.repoPath("/pulls"), in, &w); err != nil {
		return nil, err
	}
	return w.pr(), nil
}

// UpdatePR replaces the title and body of pull request number.
func (r *REST) UpdatePR(number int, title, body string) (*forge.PR, error) {
	var w wirePR
	in := map[string]string{"title": title, "body": body}
	if _, err := r.send(http.MethodPatch, r.repoPath("/pulls/"+strconv.Itoa(number)), in, &w); err != nil {
		return nil, err
	}
	return w.pr(), nil
}

// MergePR merges pull request number with method (merge, squash or rebase) only if its
// head is headSHA, then returns the pull request, which the merge endpoint does not.
// Once the merge endpoint succeeds the error is nil: a failed read of the merged pull
// request yields a PR holding only its number.
func (r *REST) MergePR(number int, headSHA, method string) (*forge.PR, error) {
	if headSHA == "" {
		return nil, errors.New("github: merge needs the head commit")
	}
	path := r.repoPath("/pulls/" + strconv.Itoa(number))
	in := map[string]string{"sha": headSHA, "merge_method": method}
	if _, err := r.send(http.MethodPut, path+"/merge", in, nil); err != nil {
		var se *httpStatusError
		if errors.As(err, &se) {
			switch se.code {
			case http.StatusConflict:
				return nil, fmt.Errorf("%w: %w", forge.ErrHeadMoved, err)
			case http.StatusMethodNotAllowed:
				return nil, fmt.Errorf("%w: %w", forge.ErrNotMergeable, err)
			}
		}
		return nil, err
	}
	var w wirePR
	if _, err := r.send(http.MethodGet, path, nil, &w); err != nil {
		return &forge.PR{Number: number}, nil
	}
	return w.pr(), nil
}

// Capabilities reports draft releases: GitHub holds a staged release as a draft.
func (r *REST) Capabilities() forge.Capabilities {
	return forge.Capabilities{DraftReleases: true}
}

// StageRelease creates a draft release for tag, sending target as target_commitish so a
// tag GitHub has to create lands on target. GitHub ignores target for a tag that exists.
func (r *REST) StageRelease(tag, target, name, body string, marks forge.Marks) (*forge.Release, error) {
	return r.createRelease(tag, target, name, body, true, marks)
}

// PublishRelease creates a published release for tag, with the same target as
// StageRelease.
func (r *REST) PublishRelease(tag, target, name, body string, marks forge.Marks) (*forge.Release, error) {
	return r.createRelease(tag, target, name, body, false, marks)
}

func (r *REST) createRelease(tag, target, name, body string, draft bool, marks forge.Marks) (*forge.Release, error) {
	var w wireRelease
	in := map[string]any{"tag_name": tag, "target_commitish": target, "name": name, "body": body, "draft": draft, "prerelease": marks.Prerelease}
	// GitHub refuses to make a draft the latest release.
	if !draft {
		in["make_latest"] = makeLatest(marks)
	}
	if _, err := r.send(http.MethodPost, r.repoPath("/releases"), in, &w); err != nil {
		return nil, err
	}
	return w.release(), nil
}

// FindRelease lists the repository's releases and returns the first whose tag_name is
// tag. GET /releases/tags/{tag} never returns a draft, so the list is the only way to
// find one, and a token without write access sees no drafts: a draft reads as
// forge.ErrNotFound for it.
func (r *REST) FindRelease(tag string) (*forge.Release, error) {
	var found *forge.Release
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
		return nil, fmt.Errorf("github: release for tag %q: %w", tag, forge.ErrNotFound)
	}
	return found, nil
}

// uploadAsset posts body to rel's upload URL as asset name. The upload URL is used as
// GitHub returned it, because its host is not the API's (uploads.github.com, or
// /api/uploads on GitHub Enterprise Server); a URL that is not http or https is refused.
// The body is sent with an explicit Content-Length, never chunked, which the upload
// endpoint requires.
func (r *REST) uploadAsset(rel forge.Release, name string, body io.ReadSeeker, contentType string) error {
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

// deleteAsset deletes the release asset with id.
func (r *REST) deleteAsset(id int64) error {
	_, err := r.send(http.MethodDelete, r.repoPath("/releases/assets/"+strconv.FormatInt(id, 10)), nil, nil)
	return err
}

// AttachAsset uploads body to rel as name. GitHub refuses a name the release already
// holds, so the asset rel lists under the same stored name (see forge.AssetName) is
// deleted first; one that is already gone is not an error.
func (r *REST) AttachAsset(rel forge.Release, name string, body io.ReadSeeker, contentType string) error {
	if i := slices.IndexFunc(rel.Assets, func(a forge.Asset) bool { return a.Name == forge.AssetName(name) }); i >= 0 {
		if err := r.deleteAsset(rel.Assets[i].ID); err != nil && !errors.Is(err, forge.ErrNotFound) {
			return err
		}
	}
	return r.uploadAsset(rel, name, body, contentType)
}

// FinalizeRelease sets draft to false on the release rel.
func (r *REST) FinalizeRelease(rel forge.Release, marks forge.Marks) (*forge.Release, error) {
	var w wireRelease
	in := map[string]any{"draft": false, "prerelease": marks.Prerelease, "make_latest": makeLatest(marks)}
	if _, err := r.send(http.MethodPatch, r.repoPath("/releases/"+strconv.FormatInt(rel.ID, 10)), in, &w); err != nil {
		return nil, err
	}
	return w.release(), nil
}

// makeLatest is the make_latest field of marks, which GitHub takes as a string and
// defaults to "true" when it is absent.
func makeLatest(marks forge.Marks) string {
	return strconv.FormatBool(marks.IsLatest())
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
		return fmt.Errorf("github: %s %s: %w: %s", method, path, forge.ErrUnauthorized, msg.Message)
	case resp.StatusCode == http.StatusNotFound:
		return fmt.Errorf("github: %s %s: %w: %s", method, path, forge.ErrNotFound, msg.Message)
	}
	return &httpStatusError{code: resp.StatusCode, text: fmt.Sprintf("github: %s %s: status %d: %s", method, path, resp.StatusCode, msg.Message)}
}

// httpStatusError is a response with no forge meaning of its own. A caller that gives a
// status one for its endpoint reads it through the code.
type httpStatusError struct {
	code int
	text string
}

func (e *httpStatusError) Error() string { return e.text }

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
