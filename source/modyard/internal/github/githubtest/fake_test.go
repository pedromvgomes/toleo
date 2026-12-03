package githubtest

import (
	"errors"
	"io"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/vipengele/modyard/internal/github"
)

func TestPullRequests(t *testing.T) {
	f := NewFake()
	if pr, err := f.FindOpenPR("h", "b"); pr != nil || err != nil {
		t.Fatalf("FindOpenPR on empty = %v, %v", pr, err)
	}
	a, err := f.CreatePR("h", "b", "t", "body")
	if err != nil || a.Number != 1 {
		t.Fatalf("CreatePR = %+v, %v", a, err)
	}
	b, _ := f.CreatePR("h2", "b", "t2", "")
	if b.Number != 2 || b.URL == a.URL {
		t.Fatalf("second PR = %+v", b)
	}
	got, err := f.FindOpenPR("h2", "b")
	if err != nil || got.Number != 2 {
		t.Fatalf("FindOpenPR = %v, %v", got, err)
	}
	if pr, _ := f.FindOpenPR("h", "other"); pr != nil {
		t.Fatalf("FindOpenPR matched wrong base: %v", pr)
	}
	up, err := f.UpdatePR(1, "new", "newbody")
	if err != nil || up.Title != "new" || up.Body != "newbody" || up.Head != "h" {
		t.Fatalf("UpdatePR = %+v, %v", up, err)
	}
	if prs := f.PRs(); len(prs) != 2 || prs[0].Title != "new" {
		t.Fatalf("PRs = %+v", prs)
	}
	if _, err := f.UpdatePR(9, "x", "y"); !errors.Is(err, github.ErrNotFound) {
		t.Fatalf("UpdatePR unknown = %v", err)
	}
}

func TestReleases(t *testing.T) {
	f := NewFake()
	if _, err := f.GetReleaseByTag("v1"); !errors.Is(err, github.ErrNotFound) {
		t.Fatalf("GetReleaseByTag unknown = %v", err)
	}
	r, err := f.CreateRelease("v1", "c1", "one", "notes", false)
	if err != nil || r.TagName != "v1" || r.ID == 0 {
		t.Fatalf("CreateRelease = %+v, %v", r, err)
	}
	if got := f.CallsTo("CreateRelease"); len(got) != 1 || !reflect.DeepEqual(got[0].Args, []any{"v1", "c1", "one", "notes", false}) {
		t.Fatalf("CreateRelease calls = %+v, want the target recorded", got)
	}
	r2, _ := f.CreateRelease("v2", "c2", "two", "", false)
	if r2.ID == r.ID {
		t.Fatal("release IDs collide")
	}
	got, err := f.GetReleaseByTag("v1")
	if err != nil || !reflect.DeepEqual(got, r) {
		t.Fatalf("GetReleaseByTag = %+v, %v", got, err)
	}
	if _, err := f.CreateRelease("v1", "c1", "dup", "", false); err == nil {
		t.Fatal("CreateRelease for an existing tag succeeded")
	}
}

func TestDraftIsFoundButHiddenFromTheTagLookup(t *testing.T) {
	f := NewFake()
	d, err := f.CreateRelease("v1", "c1", "one", "notes", true)
	if err != nil || !d.Draft || !strings.HasSuffix(d.UploadURL, "/releases/1/assets{?name,label}") {
		t.Fatalf("CreateRelease draft = %+v, %v", d, err)
	}
	if _, err := f.GetReleaseByTag("v1"); !errors.Is(err, github.ErrNotFound) {
		t.Fatalf("GetReleaseByTag of a draft = %v, want ErrNotFound", err)
	}
	got, err := f.FindRelease("v1")
	if err != nil || !reflect.DeepEqual(got, d) {
		t.Fatalf("FindRelease = %+v, %v, want the draft", got, err)
	}
	if _, err := f.FindRelease("v2"); !errors.Is(err, github.ErrNotFound) {
		t.Fatalf("FindRelease unknown = %v", err)
	}
	if _, err := f.CreateRelease("v1", "c1", "dup", "", false); err == nil {
		t.Fatal("CreateRelease for a tag with a draft succeeded")
	}
	pub, err := f.PublishRelease(d.ID)
	if err != nil || pub.Draft || pub.TagName != "v1" {
		t.Fatalf("PublishRelease = %+v, %v", pub, err)
	}
	if got, err := f.GetReleaseByTag("v1"); err != nil || got.Draft {
		t.Fatalf("GetReleaseByTag after publishing = %+v, %v", got, err)
	}
	if _, err := f.PublishRelease(99); !errors.Is(err, github.ErrNotFound) {
		t.Fatalf("PublishRelease unknown = %v", err)
	}
}

func TestAssetsUploadReplaceAndDelete(t *testing.T) {
	f := NewFake()
	rel, _ := f.CreateRelease("v1", "c1", "one", "", true)
	if err := f.UploadAsset(*rel, "my file.tar.gz", strings.NewReader("one"), "application/gzip"); err != nil {
		t.Fatal(err)
	}
	if got := f.CallsTo("UploadAsset"); len(got) != 1 || !reflect.DeepEqual(got[0].Args, []any{rel.ID, "my file.tar.gz", "application/gzip"}) {
		t.Fatalf("UploadAsset calls = %+v", got)
	}
	if b, ok := f.Asset("v1", "my.file.tar.gz"); !ok || string(b) != "one" {
		t.Fatalf("Asset = %q, %v, want it stored under the normalised name", b, ok)
	}
	err := f.UploadAsset(*rel, "my.file.tar.gz", strings.NewReader("two"), "application/gzip")
	if err == nil || !strings.Contains(err.Error(), "422") {
		t.Fatalf("second upload of the same name = %v, want a 422", err)
	}
	found, _ := f.FindRelease("v1")
	if len(found.Assets) != 1 || found.Assets[0].Name != "my.file.tar.gz" {
		t.Fatalf("assets = %+v", found.Assets)
	}
	if err := f.DeleteAsset(found.Assets[0].ID); err != nil {
		t.Fatal(err)
	}
	if _, ok := f.Asset("v1", "my.file.tar.gz"); ok {
		t.Fatal("deleted asset still readable")
	}
	if err := f.DeleteAsset(found.Assets[0].ID); !errors.Is(err, github.ErrNotFound) {
		t.Fatalf("DeleteAsset of a deleted asset = %v", err)
	}
	// A reader left at its end is read again from the start.
	body := strings.NewReader("two")
	_, _ = io.ReadAll(body)
	if err := f.UploadAsset(*rel, "my file.tar.gz", body, "application/gzip"); err != nil {
		t.Fatal(err)
	}
	if b, _ := f.Asset("v1", "my.file.tar.gz"); string(b) != "two" {
		t.Fatalf("replaced asset = %q", b)
	}
	if rels := f.Releases(); len(rels) != 1 || len(rels[0].Assets) != 1 || rels[0].Assets[0].ID == found.Assets[0].ID {
		t.Fatalf("Releases = %+v", rels)
	}
}

func TestUploadAssetFailures(t *testing.T) {
	f := NewFake()
	if err := f.UploadAsset(github.Release{ID: 7}, "a", strings.NewReader("x"), "text/plain"); !errors.Is(err, github.ErrNotFound) {
		t.Fatalf("upload to an unknown release = %v", err)
	}
	rel, _ := f.CreateRelease("v1", "c1", "one", "", true)
	if err := f.UploadAsset(*rel, "a", badSeeker{}, "text/plain"); err == nil || !strings.Contains(err.Error(), "seek") {
		t.Fatalf("upload of an unseekable body = %v", err)
	}
	if err := f.UploadAsset(*rel, "a", badReader{}, "text/plain"); err == nil || !strings.Contains(err.Error(), "read") {
		t.Fatalf("upload of an unreadable body = %v", err)
	}
	if _, ok := f.Asset("v1", "a"); ok {
		t.Fatal("a failed upload stored an asset")
	}
	if _, ok := f.Asset("v9", "a"); ok {
		t.Fatal("Asset of an unknown tag found one")
	}
}

type badSeeker struct{ io.Reader }

func (badSeeker) Seek(int64, int) (int64, error) { return 0, errors.New("seek refused") }

type badReader struct{}

func (badReader) Read([]byte) (int, error)       { return 0, errors.New("read refused") }
func (badReader) Seek(int64, int) (int64, error) { return 0, nil }

func TestReleasesListsInCreationOrder(t *testing.T) {
	f := NewFake()
	for _, tag := range []string{"z", "a", "m"} {
		if _, err := f.CreateRelease(tag, "c", tag, "", tag == "a"); err != nil {
			t.Fatal(err)
		}
	}
	var tags []string
	for _, r := range f.Releases() {
		tags = append(tags, r.TagName)
	}
	if !reflect.DeepEqual(tags, []string{"z", "a", "m"}) {
		t.Fatalf("Releases tags = %v", tags)
	}
}

func TestFailInjection(t *testing.T) {
	calls := map[string]func(f *Fake) error{
		"FindOpenPR":      func(f *Fake) error { _, err := f.FindOpenPR("h", "b"); return err },
		"CreatePR":        func(f *Fake) error { _, err := f.CreatePR("h", "b", "t", ""); return err },
		"UpdatePR":        func(f *Fake) error { _, err := f.UpdatePR(1, "t", ""); return err },
		"GetReleaseByTag": func(f *Fake) error { _, err := f.GetReleaseByTag("v1"); return err },
		"CreateRelease":   func(f *Fake) error { _, err := f.CreateRelease("v1", "c1", "n", "", false); return err },
		"FindRelease":     func(f *Fake) error { _, err := f.FindRelease("v1"); return err },
		"UploadAsset": func(f *Fake) error {
			return f.UploadAsset(github.Release{ID: 1}, "a.zip", strings.NewReader("x"), "application/zip")
		},
		"DeleteAsset":    func(f *Fake) error { return f.DeleteAsset(1) },
		"PublishRelease": func(f *Fake) error { _, err := f.PublishRelease(1); return err },
	}
	for method, call := range calls {
		t.Run(method, func(t *testing.T) {
			f := NewFake()
			f.Fail(method, github.ErrUnauthorized)
			if err := call(f); !errors.Is(err, github.ErrUnauthorized) {
				t.Fatalf("err = %v", err)
			}
			if len(f.CallsTo(method)) != 1 {
				t.Fatal("failed call not recorded")
			}
			if len(f.PRs()) != 0 || len(f.Releases()) != 0 {
				t.Fatal("failed call changed state")
			}
			f.Fail(method, nil)
			if err := call(f); errors.Is(err, github.ErrUnauthorized) {
				t.Fatal("failure not cleared")
			}
		})
	}
}

func TestCallRecording(t *testing.T) {
	f := NewFake()
	if _, err := f.CreatePR("h", "b", "t", "x"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.GetReleaseByTag("v1"); err == nil {
		t.Fatal("GetReleaseByTag of a missing tag succeeded")
	}
	want := []Call{
		{"CreatePR", []any{"h", "b", "t", "x"}},
		{"GetReleaseByTag", []any{"v1"}},
	}
	if got := f.Calls(); !reflect.DeepEqual(got, want) {
		t.Fatalf("Calls = %+v", got)
	}
	if got := f.CallsTo("GetReleaseByTag"); len(got) != 1 {
		t.Fatalf("CallsTo = %+v", got)
	}
}

func TestConcurrentUse(t *testing.T) {
	f := NewFake()
	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, _ = f.CreatePR("h", "b", "t", "")
			_, _ = f.FindOpenPR("h", "b")
		}()
	}
	wg.Wait()
	if len(f.PRs()) != 20 || len(f.Calls()) != 40 {
		t.Fatal("concurrent calls lost")
	}
}
