package github

import (
	"errors"
	"github.com/pedromvgomes/toleo/internal/forge"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const draftJSON = `{"id":9,"tag_name":"v1","name":"N","body":"B","html_url":"https://x/rel/9","draft":true,` +
	`"upload_url":"https://uploads.example/repos/own/rep/releases/9/assets{?name,label}",` +
	`"assets":[{"id":3,"name":"a.zip"},{"id":4,"name":"b.tar.gz"}]}`

var draft = forge.Release{
	ID: 9, Tag: "v1", Name: "N", Body: "B", URL: "https://x/rel/9", Final: false,
	UploadURL: "https://uploads.example/repos/own/rep/releases/9/assets{?name,label}",
	Assets:    []forge.Asset{{ID: 3, Name: "a.zip"}, {ID: 4, Name: "b.tar.gz"}},
}

func TestStageRelease(t *testing.T) {
	c, reqs := serve(t, reply(201, draftJSON))
	rel, err := c.StageRelease("v1", "abc123", "N", "B", forge.Marks{Latest: true})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(rel, &draft) {
		t.Errorf("release = %+v, want %+v", rel, draft)
	}
	checkJSON(t, (*reqs)[0].body, map[string]any{"tag_name": "v1", "target_commitish": "abc123", "name": "N", "body": "B", "draft": true, "prerelease": false})
}

func TestAPreReleaseIsSentAsOneAndNotAsTheLatest(t *testing.T) {
	pre := forge.Marks{Prerelease: true, Latest: true}
	c, reqs := serve(t, reply(200, draftJSON))
	if _, err := c.StageRelease("v1", "abc123", "N", "B", pre); err != nil {
		t.Fatal(err)
	}
	if _, err := c.FinalizeRelease(forge.Release{ID: 9}, pre); err != nil {
		t.Fatal(err)
	}
	checkJSON(t, (*reqs)[0].body, map[string]any{"tag_name": "v1", "target_commitish": "abc123", "name": "N", "body": "B", "draft": true, "prerelease": true})
	checkJSON(t, (*reqs)[1].body, map[string]any{"draft": false, "prerelease": true, "make_latest": "false"})
}

func TestFindReleaseFindsADraftOnALaterPage(t *testing.T) {
	var base string
	c, reqs := serve(t, func(w http.ResponseWriter, _ *http.Request, n int) {
		if n == 1 {
			w.Header().Add("Link", `<`+base+`/repos/own/rep/releases?per_page=100&page=2>; rel="next"`)
			_, _ = io.WriteString(w, `[{"id":1,"tag_name":"v0"}]`)
			return
		}
		_, _ = io.WriteString(w, `[{"id":2,"tag_name":"v2"},`+draftJSON+`]`)
	})
	base = c.base
	rel, err := c.FindRelease("v1")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(rel, &draft) {
		t.Errorf("release = %+v, want %+v", rel, draft)
	}
	if len(*reqs) != 2 {
		t.Fatalf("requests = %+v, want two pages", *reqs)
	}
	first, second := (*reqs)[0], (*reqs)[1]
	if first.method != "GET" || first.path != "/repos/own/rep/releases" || first.rawQuery != "per_page=100" {
		t.Errorf("first request = %s %s?%s", first.method, first.path, first.rawQuery)
	}
	if second.rawQuery != "per_page=100&page=2" {
		t.Errorf("second query = %q", second.rawQuery)
	}
	checkHeaders(t, first, false)
}

func TestFindReleaseReturnsTheFirstMatch(t *testing.T) {
	c, _ := serve(t, reply(200, `[{"id":5,"tag_name":"v1","draft":true},{"id":6,"tag_name":"v1"}]`))
	rel, err := c.FindRelease("v1")
	if err != nil || rel.ID != 5 || rel.Final || rel.Assets != nil {
		t.Errorf("got %+v, %v", rel, err)
	}
}

func TestFindReleaseWithoutAMatchIsNotFound(t *testing.T) {
	c, _ := serve(t, reply(200, `[{"id":1,"tag_name":"v0"}]`))
	rel, err := c.FindRelease("mod/v1.0.0")
	if rel != nil || !errors.Is(err, forge.ErrNotFound) || !strings.Contains(err.Error(), `"mod/v1.0.0"`) {
		t.Errorf("got %+v, %v", rel, err)
	}
}

func TestFindReleaseMalformedJSON(t *testing.T) {
	c, _ := serve(t, reply(200, `{"id":1}`))
	if _, err := c.FindRelease("v1"); err == nil || !strings.Contains(err.Error(), "decode") {
		t.Errorf("err = %v", err)
	}
}

func TestUploadAssetPostsTheRawBodyWithItsLength(t *testing.T) {
	c, reqs := serve(t, reply(201, `{"id":3,"name":"my.file.tar.gz"}`))
	path := filepath.Join(t.TempDir(), "asset")
	if err := os.WriteFile(path, []byte("archive bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	_, _ = io.ReadAll(f)

	rel := forge.Release{ID: 9, UploadURL: c.base + "/api/uploads/repos/own/rep/releases/9/assets{?name,label}"}
	if err := c.uploadAsset(rel, "my file.tar.gz", f, "application/gzip"); err != nil {
		t.Fatal(err)
	}
	s := (*reqs)[0]
	if s.method != "POST" || s.path != "/api/uploads/repos/own/rep/releases/9/assets" || s.rawQuery != "name=my+file.tar.gz" {
		t.Errorf("request = %s %s?%s", s.method, s.path, s.rawQuery)
	}
	if s.body != "archive bytes" || s.contentLength != int64(len("archive bytes")) || len(s.transferEncoding) != 0 {
		t.Errorf("body %q, length %d, transfer encoding %v; want the whole file with its length", s.body, s.contentLength, s.transferEncoding)
	}
	if ct := s.header.Get("Content-Type"); ct != "application/gzip" {
		t.Errorf("Content-Type = %q", ct)
	}
	for k, v := range map[string]string{
		"Authorization":        "Bearer " + testToken,
		"Accept":               "application/vnd.github+json",
		"X-GitHub-Api-Version": "2022-11-28",
		"User-Agent":           "toleo",
	} {
		if got := s.header.Get(k); got != v {
			t.Errorf("%s = %q, want %q", k, got, v)
		}
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		t.Errorf("the body was closed by the upload: %v", err)
	}
}

func TestUploadAssetOfAnEmptyBodySendsAZeroLength(t *testing.T) {
	c, reqs := serve(t, reply(201, `{}`))
	rel := forge.Release{ID: 9, UploadURL: c.base + "/repos/own/rep/releases/9/assets"}
	if err := c.uploadAsset(rel, "empty", strings.NewReader(""), "text/plain"); err != nil {
		t.Fatal(err)
	}
	s := (*reqs)[0]
	if s.contentLength != 0 || len(s.transferEncoding) != 0 || s.rawQuery != "name=empty" {
		t.Errorf("length %d, transfer encoding %v, query %q", s.contentLength, s.transferEncoding, s.rawQuery)
	}
}

func TestUploadAssetRefusesAnUploadURLThatIsNotHTTP(t *testing.T) {
	for _, u := range []string{"", "/repos/own/rep/releases/9/assets{?name,label}", "ftp://uploads.example/assets{?name}", "http://[::1{?name}"} {
		t.Run(u, func(t *testing.T) {
			c, reqs := serve(t, reply(201, `{}`))
			err := c.uploadAsset(forge.Release{ID: 9, UploadURL: u}, "a", strings.NewReader("x"), "text/plain")
			if err == nil || !strings.Contains(err.Error(), "want an http or https URL") || strings.Contains(err.Error(), testToken) {
				t.Errorf("err = %v", err)
			}
			if len(*reqs) != 0 {
				t.Errorf("requests = %+v, want none", *reqs)
			}
		})
	}
}

type unseekable struct{ io.Reader }

func (unseekable) Seek(int64, int) (int64, error) { return 0, errors.New("not seekable") }

func TestUploadAssetOfAnUnseekableBodyFails(t *testing.T) {
	c, reqs := serve(t, reply(201, `{}`))
	rel := forge.Release{ID: 9, UploadURL: c.base + "/assets"}
	err := c.uploadAsset(rel, "a", unseekable{strings.NewReader("x")}, "text/plain")
	if err == nil || !strings.Contains(err.Error(), "not seekable") || len(*reqs) != 0 {
		t.Errorf("err = %v, requests = %d", err, len(*reqs))
	}
}

func TestDeleteAsset(t *testing.T) {
	c, reqs := serve(t, reply(204, ""))
	if err := c.deleteAsset(5); err != nil {
		t.Fatal(err)
	}
	s := (*reqs)[0]
	if s.method != "DELETE" || s.path != "/repos/own/rep/releases/assets/5" || s.body != "" {
		t.Errorf("request = %s %s %q", s.method, s.path, s.body)
	}
	checkHeaders(t, s, false)
}

func TestFinalizeRelease(t *testing.T) {
	c, reqs := serve(t, reply(200, relJSON))
	rel, err := c.FinalizeRelease(forge.Release{ID: 9}, forge.Marks{Latest: true})
	if err != nil {
		t.Fatal(err)
	}
	wantRelease(t, rel)
	s := (*reqs)[0]
	if s.method != "PATCH" || s.path != "/repos/own/rep/releases/9" {
		t.Errorf("request = %s %s", s.method, s.path)
	}
	checkJSON(t, s.body, map[string]any{"draft": false, "prerelease": false, "make_latest": "true"})
	checkHeaders(t, s, true)
}

func TestFinalizeReleaseMalformedJSON(t *testing.T) {
	c, _ := serve(t, reply(200, "{not json"))
	if _, err := c.FinalizeRelease(forge.Release{ID: 9}, forge.Marks{Latest: true}); err == nil || !strings.Contains(err.Error(), "decode") {
		t.Errorf("err = %v", err)
	}
}

func TestReleaseEndpointsMapErrors(t *testing.T) {
	calls := map[string]struct {
		path string
		call func(c *REST) error
	}{
		"StageRelease": {"/repos/own/rep/releases", func(c *REST) error {
			_, err := c.StageRelease("v1", "c", "n", "", forge.Marks{Latest: true})
			return err
		}},
		"PublishRelease": {"/repos/own/rep/releases", func(c *REST) error {
			_, err := c.PublishRelease("v1", "c", "n", "", forge.Marks{Latest: true})
			return err
		}},
		"FindRelease": {"/repos/own/rep/releases", func(c *REST) error { _, err := c.FindRelease("v1"); return err }},
		"uploadAsset": {"/uploads/9/assets", func(c *REST) error {
			return c.uploadAsset(forge.Release{ID: 9, UploadURL: c.base + "/uploads/9/assets{?name,label}"}, "a", strings.NewReader("x"), "text/plain")
		}},
		"DeleteAsset": {"/repos/own/rep/releases/assets/5", func(c *REST) error { return c.deleteAsset(5) }},
		"FinalizeRelease": {"/repos/own/rep/releases/9", func(c *REST) error {
			_, err := c.FinalizeRelease(forge.Release{ID: 9}, forge.Marks{Latest: true})
			return err
		}},
		"AttachAsset": {"/uploads/9/assets", func(c *REST) error {
			return c.AttachAsset(forge.Release{ID: 9, UploadURL: c.base + "/uploads/9/assets{?name,label}"}, "a", strings.NewReader("x"), "text/plain")
		}},
	}
	statuses := []struct {
		status int
		is     error
		text   string
	}{
		{401, forge.ErrUnauthorized, "Bad things"},
		{403, forge.ErrUnauthorized, "Bad things"},
		{404, forge.ErrNotFound, "Bad things"},
		{422, nil, "status 422: Bad things"},
		{500, nil, "status 500: Bad things"},
	}
	for name, tc := range calls {
		for _, st := range statuses {
			t.Run(name+"/"+http.StatusText(st.status), func(t *testing.T) {
				c, _ := serve(t, func(w http.ResponseWriter, _ *http.Request, _ int) {
					w.WriteHeader(st.status)
					_, _ = io.WriteString(w, `{"message":"Bad things"}`)
				})
				err := tc.call(c)
				if err == nil {
					t.Fatal("want error")
				}
				if st.is != nil && !errors.Is(err, st.is) {
					t.Errorf("err = %v, want %v", err, st.is)
				}
				for _, want := range []string{tc.path, st.text} {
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
}

func TestAttachAssetDeletesTheAssetOfTheSameStoredNameFirst(t *testing.T) {
	c, reqs := serve(t, reply(201, `{}`))
	rel := forge.Release{ID: 9, UploadURL: c.base + "/uploads/9/assets{?name,label}", Assets: []forge.Asset{{ID: 3, Name: "my.file.zip"}, {ID: 4, Name: "other"}}}
	if err := c.AttachAsset(rel, "my file.zip", strings.NewReader("x"), "application/zip"); err != nil {
		t.Fatal(err)
	}
	if len(*reqs) != 2 {
		t.Fatalf("requests = %+v, want a delete and an upload", *reqs)
	}
	del, up := (*reqs)[0], (*reqs)[1]
	if del.method != "DELETE" || del.path != "/repos/own/rep/releases/assets/3" {
		t.Errorf("first request = %s %s", del.method, del.path)
	}
	if up.method != "POST" || up.path != "/uploads/9/assets" || up.rawQuery != "name=my+file.zip" {
		t.Errorf("second request = %s %s?%s", up.method, up.path, up.rawQuery)
	}
}

func TestAttachAssetOfANewNameOnlyUploads(t *testing.T) {
	c, reqs := serve(t, reply(201, `{}`))
	rel := forge.Release{ID: 9, UploadURL: c.base + "/uploads/9/assets", Assets: []forge.Asset{{ID: 4, Name: "other"}}}
	if err := c.AttachAsset(rel, "new", strings.NewReader("x"), "text/plain"); err != nil {
		t.Fatal(err)
	}
	if len(*reqs) != 1 || (*reqs)[0].method != "POST" {
		t.Errorf("requests = %+v, want one upload", *reqs)
	}
}

func TestAttachAssetToleratesAnAssetThatIsAlreadyGone(t *testing.T) {
	c, reqs := serve(t, func(w http.ResponseWriter, r *http.Request, _ int) {
		if r.Method == "DELETE" {
			w.WriteHeader(404)
			return
		}
		w.WriteHeader(201)
		_, _ = io.WriteString(w, `{}`)
	})
	rel := forge.Release{ID: 9, UploadURL: c.base + "/uploads/9/assets", Assets: []forge.Asset{{ID: 3, Name: "a"}}}
	if err := c.AttachAsset(rel, "a", strings.NewReader("x"), "text/plain"); err != nil {
		t.Fatal(err)
	}
	if len(*reqs) != 2 {
		t.Errorf("requests = %+v, want the delete and the upload", *reqs)
	}
}

func TestAttachAssetStopsWhenTheDeleteFails(t *testing.T) {
	c, reqs := serve(t, reply(500, `{"message":"boom"}`))
	rel := forge.Release{ID: 9, UploadURL: c.base + "/uploads/9/assets", Assets: []forge.Asset{{ID: 3, Name: "a"}}}
	if err := c.AttachAsset(rel, "a", strings.NewReader("x"), "text/plain"); err == nil {
		t.Fatal("want error")
	}
	if len(*reqs) != 1 {
		t.Errorf("requests = %+v, want the delete only", *reqs)
	}
}

func TestCapabilities(t *testing.T) {
	if !(&REST{}).Capabilities().DraftReleases {
		t.Error("DraftReleases = false")
	}
}
