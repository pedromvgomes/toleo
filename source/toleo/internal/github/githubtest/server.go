// Package githubtest provides Server, an httptest emulator of the GitHub REST endpoints
// github.REST uses, so the REST client is exercised over real HTTP. Only tests import it.
//
// The emulator echoes what it is told: it models the asset renaming of forge.AssetName
// and not GitHub's own, so it proves toleo's wire handling and nothing about GitHub.
package githubtest

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/pedromvgomes/toleo/internal/forge"
)

// Owner and Repo are the repository the Server serves.
const (
	Owner = "own"
	Repo  = "rep"
	// Emulator is the bearer credential the Server accepts.
	Emulator = "emulator-token"
)

// The endpoints the Server serves, as the names Fail takes.
const (
	ListPulls     = "GET /repos/{owner}/{repo}/pulls"
	CreatePull    = "POST /repos/{owner}/{repo}/pulls"
	GetPull       = "GET /repos/{owner}/{repo}/pulls/{number}"
	UpdatePull    = "PATCH /repos/{owner}/{repo}/pulls/{number}"
	MergePull     = "PUT /repos/{owner}/{repo}/pulls/{number}/merge"
	ListReleases  = "GET /repos/{owner}/{repo}/releases"
	CreateRelease = "POST /repos/{owner}/{repo}/releases"
	UpdateRelease = "PATCH /repos/{owner}/{repo}/releases/{id}"
	DeleteAsset   = "DELETE /repos/{owner}/{repo}/releases/assets/{id}"
	UploadAsset   = "POST /uploads/repos/{owner}/{repo}/releases/{id}/assets"
)

// Request is one request the Server received.
type Request struct {
	Method string
	Path   string
	Query  string
	Header http.Header
	Body   string
}

type pull struct {
	Number  int    `json:"number"`
	HTMLURL string `json:"html_url"`
	Title   string `json:"title"`
	Body    string `json:"body"`
	Head    ref    `json:"head"`
	Base    ref    `json:"base"`
	Merged  bool   `json:"merged"`
}

type ref struct {
	Ref string `json:"ref"`
}

type release struct {
	ID         int64   `json:"id"`
	TagName    string  `json:"tag_name"`
	Name       string  `json:"name"`
	Body       string  `json:"body"`
	HTMLURL    string  `json:"html_url"`
	Draft      bool    `json:"draft"`
	Prerelease bool    `json:"prerelease"`
	UploadURL  string  `json:"upload_url"`
	Assets     []asset `json:"assets"`
}

type asset struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

type fault struct {
	status  int
	message string
}

// Server is an in-memory GitHub repository behind an httptest server. It is safe for
// concurrent use.
type Server struct {
	srv *httptest.Server

	mu         sync.Mutex
	pulls      []pull
	heads      map[string]string
	releases   []release
	data       map[int64][]byte
	nextAsset  int64
	latest     string
	faults     map[string]fault
	hideDrafts bool
	requests   []Request
}

// New starts a Server and closes it when the test ends.
func New(t testing.TB) *Server {
	t.Helper()
	s := &Server{data: map[int64][]byte{}, heads: map[string]string{}, faults: map[string]fault{}}
	mux := http.NewServeMux()
	for pattern, h := range map[string]http.HandlerFunc{
		ListPulls:     s.listPulls,
		CreatePull:    s.createPull,
		GetPull:       s.getPull,
		UpdatePull:    s.updatePull,
		MergePull:     s.mergePull,
		ListReleases:  s.listReleases,
		CreateRelease: s.createRelease,
		UpdateRelease: s.updateRelease,
		DeleteAsset:   s.deleteAsset,
		UploadAsset:   s.uploadAsset,
	} {
		mux.HandleFunc(pattern, s.wrap(pattern, h))
	}
	s.srv = httptest.NewServer(mux)
	t.Cleanup(s.srv.Close)
	return s
}

// URL is the base URL of the API.
func (s *Server) URL() string { return s.srv.URL }

// Client is the HTTP client that reaches the Server.
func (s *Server) Client() *http.Client { return s.srv.Client() }

// Fail makes every later request to endpoint, one of the constants of this package,
// answer with status and message without changing state; a status of 0 clears it.
func (s *Server) Fail(endpoint string, status int, message string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if status == 0 {
		delete(s.faults, endpoint)
		return
	}
	s.faults[endpoint] = fault{status, message}
}

// SetHead sets the commit the branch points to, the head MergePull compares a merge
// request's sha with for a pull request from branch.
func (s *Server) SetHead(branch, sha string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.heads[branch] = sha
}

// HideDrafts makes the release list leave draft releases out, as it does for a token
// without write access.
func (s *Server) HideDrafts(hide bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.hideDrafts = hide
}

// Requests returns every request received, in order.
func (s *Server) Requests() []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.requests)
}

// LatestTag returns the tag of the latest release, or "" when there is none.
func (s *Server) LatestTag() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.latest
}

// save applies makeLatest to rel as GitHub does, where absent means "true" and a draft
// or pre-release is not the latest release. It answers 422 to a request that asks for
// either to be, and reports whether rel is accepted.
func (s *Server) save(w http.ResponseWriter, rel release, makeLatest string) bool {
	eligible := !rel.Draft && !rel.Prerelease
	if makeLatest == "true" && !eligible {
		invalid(w, http.StatusUnprocessableEntity, "Validation Failed: drafts and prereleases cannot be latest")
		return false
	}
	if makeLatest != "false" && eligible {
		s.latest = rel.TagName
	}
	return true
}

// Asset returns the bytes of the asset stored as name on the release for tag, and
// whether there is one.
func (s *Server) Asset(tag, name string) ([]byte, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.releases {
		if r.TagName != tag {
			continue
		}
		for _, a := range r.Assets {
			if a.Name == name {
				return slices.Clone(s.data[a.ID]), true
			}
		}
	}
	return nil, false
}

// wrap records the request, checks the token, applies an injected fault, and runs h with
// the state locked.
func (s *Server) wrap(pattern string, h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(strings.NewReader(string(body)))
		s.mu.Lock()
		defer s.mu.Unlock()
		s.requests = append(s.requests, Request{r.Method, r.URL.Path, r.URL.RawQuery, r.Header.Clone(), string(body)})
		switch f, failing := s.faults[pattern]; {
		case r.Header.Get("Authorization") != "Bearer "+Emulator:
			reply(w, http.StatusUnauthorized, map[string]string{"message": "Bad credentials"})
		case failing:
			reply(w, f.status, map[string]string{"message": f.message})
		default:
			h(w, r)
		}
	}
}

func reply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func notFound(w http.ResponseWriter) {
	reply(w, http.StatusNotFound, map[string]string{"message": "Not Found"})
}

func invalid(w http.ResponseWriter, status int, message string) {
	reply(w, status, map[string]string{"message": message})
}

// decode reads the JSON request body into v, answering 400 when it is not JSON.
func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		invalid(w, http.StatusBadRequest, "Problems parsing JSON")
		return false
	}
	return true
}

func (s *Server) listPulls(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	out := []pull{}
	for _, p := range s.pulls {
		if !p.Merged && q.Get("head") == Owner+":"+p.Head.Ref && q.Get("base") == p.Base.Ref {
			out = append(out, p)
		}
	}
	reply(w, http.StatusOK, out)
}

func (s *Server) createPull(w http.ResponseWriter, r *http.Request) {
	var in struct{ Title, Head, Base, Body string }
	if !decode(w, r, &in) {
		return
	}
	n := len(s.pulls) + 1
	p := pull{Number: n, HTMLURL: fmt.Sprintf("https://github.com/%s/%s/pull/%d", Owner, Repo, n),
		Title: in.Title, Body: in.Body, Head: ref{in.Head}, Base: ref{in.Base}}
	s.pulls = append(s.pulls, p)
	reply(w, http.StatusCreated, p)
}

// pullByNumber returns the pull request the path's number names, or nil.
func (s *Server) pullByNumber(r *http.Request) *pull {
	n, _ := strconv.Atoi(r.PathValue("number"))
	for i := range s.pulls {
		if s.pulls[i].Number == n {
			return &s.pulls[i]
		}
	}
	return nil
}

func (s *Server) getPull(w http.ResponseWriter, r *http.Request) {
	p := s.pullByNumber(r)
	if p == nil {
		notFound(w)
		return
	}
	reply(w, http.StatusOK, p)
}

// mergePull merges a pull request whose head is the sha the request names: 405 for one
// already merged, as GitHub answers for a pull request it will not merge, and 409 when
// the head is another commit, and 422 when the request names no sha.
func (s *Server) mergePull(w http.ResponseWriter, r *http.Request) {
	var in struct {
		SHA         string `json:"sha"`
		MergeMethod string `json:"merge_method"`
	}
	if !decode(w, r, &in) {
		return
	}
	p := s.pullByNumber(r)
	switch {
	case p == nil:
		notFound(w)
	case in.SHA == "":
		invalid(w, http.StatusUnprocessableEntity, "sha is required")
	case p.Merged:
		invalid(w, http.StatusMethodNotAllowed, "Pull Request is not mergeable")
	case s.heads[p.Head.Ref] != in.SHA:
		invalid(w, http.StatusConflict, "Head branch was modified. Review and try the merge again.")
	default:
		p.Merged = true
		reply(w, http.StatusOK, map[string]any{"sha": in.SHA, "merged": true, "message": "Pull Request successfully merged"})
	}
}

func (s *Server) updatePull(w http.ResponseWriter, r *http.Request) {
	var in struct{ Title, Body string }
	if !decode(w, r, &in) {
		return
	}
	n, _ := strconv.Atoi(r.PathValue("number"))
	for i := range s.pulls {
		if s.pulls[i].Number == n {
			s.pulls[i].Title, s.pulls[i].Body = in.Title, in.Body
			reply(w, http.StatusOK, s.pulls[i])
			return
		}
	}
	notFound(w)
}

func (s *Server) listReleases(w http.ResponseWriter, _ *http.Request) {
	out := []release{}
	for _, rel := range s.releases {
		if !rel.Draft || !s.hideDrafts {
			out = append(out, rel)
		}
	}
	reply(w, http.StatusOK, out)
}

func (s *Server) createRelease(w http.ResponseWriter, r *http.Request) {
	var in struct {
		TagName    string `json:"tag_name"`
		Name       string
		Body       string
		Draft      bool
		Prerelease bool
		MakeLatest string `json:"make_latest"`
	}
	if !decode(w, r, &in) {
		return
	}
	if slices.ContainsFunc(s.releases, func(rel release) bool { return rel.TagName == in.TagName }) {
		invalid(w, http.StatusUnprocessableEntity, "Validation Failed: tag_name already_exists")
		return
	}
	id := int64(len(s.releases) + 1)
	rel := release{
		ID: id, TagName: in.TagName, Name: in.Name, Body: in.Body, Draft: in.Draft, Prerelease: in.Prerelease, Assets: []asset{},
		HTMLURL: fmt.Sprintf("https://github.com/%s/%s/releases/tag/%s", Owner, Repo, in.TagName),
		UploadURL: fmt.Sprintf("%s/uploads/repos/%s/%s/releases/%d/assets{?name,label}",
			s.srv.URL, Owner, Repo, id),
	}
	if !s.save(w, rel, in.MakeLatest) {
		return
	}
	s.releases = append(s.releases, rel)
	reply(w, http.StatusCreated, rel)
}

// releaseByID returns the release the path's id names, or nil.
func (s *Server) releaseByID(r *http.Request) *release {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	for i := range s.releases {
		if s.releases[i].ID == id {
			return &s.releases[i]
		}
	}
	return nil
}

func (s *Server) updateRelease(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Draft      bool
		Prerelease bool
		MakeLatest string `json:"make_latest"`
	}
	if !decode(w, r, &in) {
		return
	}
	rel := s.releaseByID(r)
	if rel == nil {
		notFound(w)
		return
	}
	next := *rel
	next.Draft, next.Prerelease = in.Draft, in.Prerelease
	if !s.save(w, next, in.MakeLatest) {
		return
	}
	*rel = next
	reply(w, http.StatusOK, rel)
}

func (s *Server) deleteAsset(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	for i := range s.releases {
		rel := &s.releases[i]
		if j := slices.IndexFunc(rel.Assets, func(a asset) bool { return a.ID == id }); j >= 0 {
			rel.Assets = slices.Delete(rel.Assets, j, j+1)
			delete(s.data, id)
			w.WriteHeader(http.StatusNoContent)
			return
		}
	}
	notFound(w)
}

// uploadAsset takes the raw body as the asset named by the name query. Like GitHub's
// upload endpoint it needs a Content-Length and refuses a chunked body.
func (s *Server) uploadAsset(w http.ResponseWriter, r *http.Request) {
	rel := s.releaseByID(r)
	switch {
	case rel == nil:
		notFound(w)
		return
	case r.ContentLength < 0 || len(r.TransferEncoding) > 0:
		invalid(w, http.StatusLengthRequired, "Content-Length required")
		return
	case r.URL.Query().Get("name") == "":
		invalid(w, http.StatusUnprocessableEntity, "Validation Failed: name missing")
		return
	}
	stored := forge.AssetName(r.URL.Query().Get("name"))
	if slices.ContainsFunc(rel.Assets, func(a asset) bool { return a.Name == stored }) {
		invalid(w, http.StatusUnprocessableEntity, "Validation Failed: asset already_exists")
		return
	}
	data, _ := io.ReadAll(r.Body)
	s.nextAsset++
	s.data[s.nextAsset] = data
	rel.Assets = append(rel.Assets, asset{ID: s.nextAsset, Name: stored})
	reply(w, http.StatusCreated, rel.Assets[len(rel.Assets)-1])
}
