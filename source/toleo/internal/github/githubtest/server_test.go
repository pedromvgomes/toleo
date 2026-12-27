package githubtest

import (
	"encoding/json"
	"io"
	"net/http"
	"runtime"
	"slices"
	"strings"
	"testing"
)

// tracker is a testing.TB that records who calls Helper, and runs the cleanups it is
// given when the test asks.
type tracker struct {
	testing.TB
	helpers  []string
	cleanups []func()
}

func (r *tracker) Helper() {
	pc, _, _, _ := runtime.Caller(1)
	r.helpers = append(r.helpers, runtime.FuncForPC(pc).Name())
}

func (r *tracker) Cleanup(f func()) { r.cleanups = append(r.cleanups, f) }

func TestNewMarksItselfAsAHelperAndClosesWithTheTest(t *testing.T) {
	r := &tracker{TB: t}
	s := New(r)
	if len(r.helpers) != 1 || !strings.HasSuffix(r.helpers[0], "githubtest.New") {
		t.Errorf("Helper callers = %q, want New", r.helpers)
	}
	if len(r.cleanups) != 1 {
		t.Fatalf("cleanups = %d, want the one that closes the Server", len(r.cleanups))
	}
	url := s.URL()
	r.cleanups[0]()
	if resp, err := http.Get(url); err == nil {
		_ = resp.Body.Close()
		t.Error("the Server still answers after the test's cleanup ran")
	}
}

func TestRepliesAreJSON(t *testing.T) {
	s := New(t)
	req, err := http.NewRequest("GET", s.URL()+repoPath+"/pulls", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+Emulator)
	resp, err := s.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if got := resp.Header.Get("Content-Type"); got != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", got)
	}
}

// call sends a request with the token to the Server and returns the status and body.
func call(t *testing.T, s *Server, method, path, body string, hdr map[string]string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(method, s.URL()+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+Emulator)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := s.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	data, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(data)
}

const repoPath = "/repos/" + Owner + "/" + Repo

func TestPullRequestsRoundTrip(t *testing.T) {
	s := New(t)
	if status, body := call(t, s, "GET", repoPath+"/pulls?head=own:h&base=b", "", nil); status != 200 || strings.TrimSpace(body) != "[]" {
		t.Fatalf("empty list = %d %s", status, body)
	}
	status, body := call(t, s, "POST", repoPath+"/pulls", `{"title":"T","head":"h","base":"b","body":"B"}`, nil)
	if status != 201 || !strings.Contains(body, `"number":1`) {
		t.Fatalf("create = %d %s", status, body)
	}
	status, body = call(t, s, "GET", repoPath+"/pulls?head=own:h&base=b", "", nil)
	if status != 200 || !strings.Contains(body, `"title":"T"`) {
		t.Fatalf("list = %d %s", status, body)
	}
	if _, body := call(t, s, "GET", repoPath+"/pulls?head=own:h&base=other", "", nil); strings.Contains(body, `"number"`) {
		t.Fatalf("list into another base = %s", body)
	}
	if status, body := call(t, s, "PATCH", repoPath+"/pulls/1", `{"title":"N","body":"M"}`, nil); status != 200 || !strings.Contains(body, `"title":"N"`) {
		t.Fatalf("update = %d %s", status, body)
	}
	if status, _ := call(t, s, "PATCH", repoPath+"/pulls/9", `{}`, nil); status != 404 {
		t.Fatalf("update of an unknown pull request = %d", status)
	}
	if status, _ := call(t, s, "PATCH", repoPath+"/pulls/x", `{}`, nil); status != 404 {
		t.Fatalf("update of pull request x = %d", status)
	}
}

func TestPullRequestsMerge(t *testing.T) {
	s := New(t)
	call(t, s, "POST", repoPath+"/pulls", `{"title":"T","head":"h","base":"b"}`, nil)
	s.SetHead("h", "c1")
	merge := repoPath + "/pulls/1/merge"
	if status, _ := call(t, s, "PUT", repoPath+"/pulls/9/merge", `{"sha":"c1"}`, nil); status != 404 {
		t.Errorf("merge of an unknown pull request = %d, want 404", status)
	}
	if status, _ := call(t, s, "PUT", merge, `{"merge_method":"squash"}`, nil); status != 422 {
		t.Errorf("merge without a sha = %d, want 422", status)
	}
	if status, _ := call(t, s, "PUT", merge, `{"sha":"old"}`, nil); status != 409 {
		t.Errorf("merge with a stale sha = %d, want 409", status)
	}
	if status, body := call(t, s, "PUT", merge, `{"sha":"c1","merge_method":"squash"}`, nil); status != 200 || !strings.Contains(body, `"merged":true`) {
		t.Fatalf("merge = %d %s", status, body)
	}
	if _, body := call(t, s, "GET", repoPath+"/pulls?head=own:h&base=b", "", nil); strings.Contains(body, `"number"`) {
		t.Errorf("list after the merge = %s", body)
	}
	if status, body := call(t, s, "GET", repoPath+"/pulls/1", "", nil); status != 200 || !strings.Contains(body, `"merged":true`) {
		t.Errorf("get = %d %s", status, body)
	}
	if status, _ := call(t, s, "PUT", merge, `{"sha":"c1"}`, nil); status != 405 {
		t.Errorf("second merge = %d, want 405", status)
	}
	if status, _ := call(t, s, "GET", repoPath+"/pulls/9", "", nil); status != 404 {
		t.Errorf("get of an unknown pull request = %d, want 404", status)
	}
}

func TestBodiesThatAreNotJSONAreRefused(t *testing.T) {
	s := New(t)
	for _, c := range [][2]string{
		{"POST", "/pulls"}, {"PATCH", "/pulls/1"}, {"PUT", "/pulls/1/merge"}, {"POST", "/releases"}, {"PATCH", "/releases/1"},
	} {
		status, body := call(t, s, c[0], repoPath+c[1], "{", nil)
		if status != 400 || body != "{\"message\":\"Problems parsing JSON\"}\n" {
			t.Errorf("%s %s with bad JSON = %d %q, want 400 and the one message", c[0], c[1], status, body)
		}
	}
}

func TestReleasesAndAssets(t *testing.T) {
	s := New(t)
	status, body := call(t, s, "POST", repoPath+"/releases", `{"tag_name":"v1","name":"N","body":"B","draft":true}`, nil)
	if status != 201 {
		t.Fatalf("create = %d %s", status, body)
	}
	var rel release
	if err := json.Unmarshal([]byte(body), &rel); err != nil || !rel.Draft || !strings.HasPrefix(rel.UploadURL, s.URL()+"/uploads/") {
		t.Fatalf("release = %+v, %v", rel, err)
	}
	if status, _ := call(t, s, "POST", repoPath+"/releases", `{"tag_name":"v1"}`, nil); status != 422 {
		t.Errorf("duplicate tag = %d, want 422", status)
	}
	upload := "/uploads" + repoPath + "/releases/1/assets"
	if status, body := call(t, s, "POST", upload+"?name=my+file", "bytes", map[string]string{"Content-Type": "text/plain"}); status != 201 || !strings.Contains(body, `"my.file"`) {
		t.Fatalf("upload = %d %s", status, body)
	}
	if b, ok := s.Asset("v1", "my.file"); !ok || string(b) != "bytes" {
		t.Fatalf("Asset = %q, %v", b, ok)
	}
	if _, ok := s.Asset("v1", "nope"); ok {
		t.Error("Asset found a file that was not uploaded")
	}
	if _, ok := s.Asset("v2", "my.file"); ok {
		t.Error("Asset found a file on another tag")
	}
	if status, _ := call(t, s, "POST", upload+"?name=my.file", "bytes", nil); status != 422 {
		t.Errorf("duplicate asset = %d, want 422", status)
	}
	if status, _ := call(t, s, "POST", upload, "bytes", nil); status != 422 {
		t.Errorf("upload without a name = %d, want 422", status)
	}
	if status, _ := call(t, s, "POST", "/uploads"+repoPath+"/releases/9/assets?name=a", "x", nil); status != 404 {
		t.Errorf("upload to an unknown release = %d, want 404", status)
	}
	if status, body := call(t, s, "GET", repoPath+"/releases", "", nil); status != 200 || !strings.Contains(body, `"tag_name":"v1"`) {
		t.Fatalf("list = %d %s", status, body)
	}
	s.HideDrafts(true)
	if _, body := call(t, s, "GET", repoPath+"/releases", "", nil); strings.Contains(body, "v1") {
		t.Errorf("list with drafts hidden = %s", body)
	}
	if status, body := call(t, s, "PATCH", repoPath+"/releases/1", `{"draft":false}`, nil); status != 200 || !strings.Contains(body, `"draft":false`) {
		t.Fatalf("publish = %d %s", status, body)
	}
	if _, body := call(t, s, "GET", repoPath+"/releases", "", nil); !strings.Contains(body, "v1") {
		t.Errorf("list of a published release with drafts hidden = %s", body)
	}
	if status, _ := call(t, s, "PATCH", repoPath+"/releases/9", `{"draft":false}`, nil); status != 404 {
		t.Errorf("publish of an unknown release = %d, want 404", status)
	}
	if status, _ := call(t, s, "DELETE", repoPath+"/releases/assets/1", "", nil); status != 204 {
		t.Errorf("delete = %d, want 204", status)
	}
	if _, ok := s.Asset("v1", "my.file"); ok {
		t.Error("deleted asset still stored")
	}
	if len(s.data) != 0 {
		t.Errorf("stored files after the delete = %d, want none", len(s.data))
	}
	if status, _ := call(t, s, "DELETE", repoPath+"/releases/assets/1", "", nil); status != 404 {
		t.Errorf("delete of a deleted asset = %d, want 404", status)
	}
}

func TestAnUploadNeedsAContentLength(t *testing.T) {
	s := New(t)
	call(t, s, "POST", repoPath+"/releases", `{"tag_name":"v1"}`, nil)
	req, _ := http.NewRequest("POST", s.URL()+"/uploads"+repoPath+"/releases/1/assets?name=a", io.NopCloser(strings.NewReader("x")))
	req.Header.Set("Authorization", "Bearer "+Emulator)
	resp, err := s.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusLengthRequired {
		t.Errorf("chunked upload = %d, want 411", resp.StatusCode)
	}
}

func TestARequestWithoutTheTokenIsRefused(t *testing.T) {
	s := New(t)
	resp, err := s.Client().Get(s.URL() + repoPath + "/pulls")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != 401 {
		t.Errorf("status = %d, want 401", resp.StatusCode)
	}
}

func TestFaultInjection(t *testing.T) {
	s := New(t)
	s.Fail(CreatePull, 500, "down")
	status, body := call(t, s, "POST", repoPath+"/pulls", `{}`, nil)
	if status != 500 || !strings.Contains(body, "down") {
		t.Fatalf("failing create = %d %s", status, body)
	}
	if status, _ := call(t, s, "GET", repoPath+"/pulls", "", nil); status != 200 {
		t.Errorf("another endpoint = %d, want it unaffected", status)
	}
	s.Fail(CreatePull, 0, "")
	if status, _ := call(t, s, "POST", repoPath+"/pulls", `{}`, nil); status != 201 {
		t.Errorf("create after clearing = %d, want 201", status)
	}
}

func TestRequestsAreRecorded(t *testing.T) {
	s := New(t)
	call(t, s, "GET", repoPath+"/pulls?state=open", "", nil)
	reqs := s.Requests()
	if len(reqs) != 1 || reqs[0].Method != "GET" || reqs[0].Path != repoPath+"/pulls" || reqs[0].Query != "state=open" ||
		reqs[0].Header.Get("Authorization") == "" || reqs[0].Body != "" {
		t.Fatalf("Requests = %+v", reqs)
	}
}

func TestOnlyAPublishedStableReleaseBecomesTheLatest(t *testing.T) {
	s := New(t)
	for _, c := range []struct {
		method, path, body string
		status             int
		latest             string
	}{
		{"POST", "/releases", `{"tag_name":"v1","draft":true}`, http.StatusCreated, ""},
		{"POST", "/releases", `{"tag_name":"v2","draft":true,"make_latest":"true"}`, http.StatusUnprocessableEntity, ""},
		{"POST", "/releases", `{"tag_name":"v2","prerelease":true,"make_latest":"true"}`, http.StatusUnprocessableEntity, ""},
		{"PATCH", "/releases/1", `{"prerelease":true,"make_latest":"true"}`, http.StatusUnprocessableEntity, ""},
		{"POST", "/releases", `{"tag_name":"v3"}`, http.StatusCreated, "v3"},
		{"PATCH", "/releases/1", `{"make_latest":"false"}`, http.StatusOK, "v3"},
		{"PATCH", "/releases/1", `{"make_latest":"true"}`, http.StatusOK, "v1"},
	} {
		if status, body := call(t, s, c.method, repoPath+c.path, c.body, nil); status != c.status {
			t.Errorf("%s %s %s = %d %s, want %d", c.method, c.path, c.body, status, body, c.status)
		}
		if got := s.LatestTag(); got != c.latest {
			t.Errorf("latest after %s %s %s = %q, want %q", c.method, c.path, c.body, got, c.latest)
		}
	}
	var stored []struct {
		TagName    string `json:"tag_name"`
		Prerelease bool   `json:"prerelease"`
	}
	_, list := call(t, s, "GET", repoPath+"/releases", "", nil)
	if err := json.Unmarshal([]byte(list), &stored); err != nil {
		t.Fatal(err)
	}
	var tags []string
	for _, r := range stored {
		if r.Prerelease {
			t.Errorf("%s is a pre-release, so a refused request changed it", r.TagName)
		}
		tags = append(tags, r.TagName)
	}
	slices.Sort(tags)
	if want := []string{"v1", "v3"}; !slices.Equal(tags, want) {
		t.Errorf("stored releases = %v, want %v: a refused request stores none", tags, want)
	}
}
