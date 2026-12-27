package forgetest

import (
	"errors"
	"io"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/pedromvgomes/toleo/internal/forge"
)

func TestPullRequests(t *testing.T) {
	f := NewFake()
	a, _ := f.CreatePR("h", "b", "t", "body")
	b, _ := f.CreatePR("h2", "b", "t2", "")
	if a.Number != 1 || b.Number != 2 || b.URL == a.URL {
		t.Fatalf("PRs = %+v, %+v", a, b)
	}
	if _, err := f.UpdatePR(1, "new", "newbody"); err != nil {
		t.Fatal(err)
	}
	if prs := f.PRs(); len(prs) != 2 || prs[0].Title != "new" {
		t.Fatalf("PRs = %+v", prs)
	}
}

func TestStageRecordsTheTarget(t *testing.T) {
	f := NewFake()
	if _, err := f.StageRelease("v1", "c1", "one", "notes", forge.Marks{Latest: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.PublishRelease("v2", "c2", "two", "", forge.Marks{Latest: true}); err != nil {
		t.Fatal(err)
	}
	if got := f.CallsTo("StageRelease"); len(got) != 1 || !reflect.DeepEqual(got[0].Args, []any{"v1", "c1", "one", "notes", forge.Marks{Latest: true}}) {
		t.Fatalf("StageRelease calls = %+v, want the target recorded", got)
	}
	if got := f.CallsTo("PublishRelease"); len(got) != 1 || !reflect.DeepEqual(got[0].Args, []any{"v2", "c2", "two", "", forge.Marks{Latest: true}}) {
		t.Fatalf("PublishRelease calls = %+v", got)
	}
}

func TestReleasesAreNumberedAndListedInCreationOrder(t *testing.T) {
	f := NewFake()
	for _, tag := range []string{"z", "a", "m"} {
		if _, err := f.StageRelease(tag, "c", tag, "", forge.Marks{Latest: true}); err != nil {
			t.Fatal(err)
		}
	}
	var tags []string
	for _, r := range f.Releases() {
		tags = append(tags, r.Tag)
	}
	if !reflect.DeepEqual(tags, []string{"z", "a", "m"}) {
		t.Fatalf("Releases tags = %v", tags)
	}
}

func TestADuplicateReleaseIsRefusedWithDrafts(t *testing.T) {
	f := NewFake()
	if _, err := f.StageRelease("v1", "c", "n", "", forge.Marks{Latest: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.StageRelease("v1", "c", "n", "", forge.Marks{Latest: true}); err == nil {
		t.Error("StageRelease of a staged tag succeeded")
	}
	if _, err := f.PublishRelease("v1", "c", "n", "", forge.Marks{Latest: true}); err == nil {
		t.Error("PublishRelease of a staged tag succeeded")
	}
}

func TestWithoutDraftsAStagedReleaseIsHiddenUntilFinalized(t *testing.T) {
	f := NewFake(WithoutDrafts())
	if f.Capabilities().DraftReleases {
		t.Fatal("DraftReleases = true")
	}
	rel, _ := f.StageRelease("v1", "c", "n", "", forge.Marks{Latest: true})
	if _, err := f.FindRelease("v1"); !errors.Is(err, forge.ErrNotFound) {
		t.Fatalf("FindRelease of a staged release = %v, want ErrNotFound", err)
	}
	again, err := f.StageRelease("v1", "c", "other", "", forge.Marks{Latest: true})
	if err != nil || again.ID != rel.ID || again.Name != "n" {
		t.Fatalf("StageRelease again = %+v, %v, want the staged release", again, err)
	}
	if err := f.AttachAsset(*rel, "a", strings.NewReader("x"), "text/plain"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.FinalizeRelease(*rel, forge.Marks{Latest: true}); err != nil {
		t.Fatal(err)
	}
	if got, err := f.FindRelease("v1"); err != nil || !got.Final || len(got.Assets) != 1 {
		t.Fatalf("FindRelease after finalizing = %+v, %v", got, err)
	}
	if _, err := f.StageRelease("v1", "c", "n", "", forge.Marks{Latest: true}); err == nil {
		t.Error("StageRelease of a final tag succeeded")
	}
}

func TestWithoutDraftsPublishFinalizesTheStagedRelease(t *testing.T) {
	f := NewFake(WithoutDrafts())
	rel, _ := f.StageRelease("v1", "c", "n", "", forge.Marks{Latest: true})
	if err := f.AttachAsset(*rel, "a", strings.NewReader("x"), "text/plain"); err != nil {
		t.Fatal(err)
	}
	pub, err := f.PublishRelease("v1", "c", "name", "notes", forge.Marks{Latest: true})
	if err != nil || !pub.Final || pub.ID != rel.ID || pub.Name != "name" || pub.Body != "notes" || len(pub.Assets) != 1 {
		t.Fatalf("PublishRelease = %+v, %v, want the staged release made final", pub, err)
	}
	if got, err := f.FindRelease("v1"); err != nil || !got.Final {
		t.Fatalf("FindRelease = %+v, %v", got, err)
	}
	if _, err := f.PublishRelease("v1", "c", "again", "", forge.Marks{Latest: true}); err == nil {
		t.Error("PublishRelease of a final tag succeeded")
	}
}

func TestAttachedAssetsAreStoredReplacedAndRead(t *testing.T) {
	f := NewFake()
	rel, _ := f.StageRelease("v1", "c1", "one", "", forge.Marks{Latest: true})
	if err := f.AttachAsset(*rel, "my file.tar.gz", strings.NewReader("one"), "application/gzip"); err != nil {
		t.Fatal(err)
	}
	if got := f.CallsTo("AttachAsset"); len(got) != 1 || !reflect.DeepEqual(got[0].Args, []any{rel.ID, "my file.tar.gz", "application/gzip"}) {
		t.Fatalf("AttachAsset calls = %+v", got)
	}
	if b, ok := f.Asset("v1", "my.file.tar.gz"); !ok || string(b) != "one" {
		t.Fatalf("Asset = %q, %v, want it stored under the normalised name", b, ok)
	}
	// A reader left at its end is read again from the start.
	body := strings.NewReader("two")
	_, _ = io.ReadAll(body)
	if err := f.AttachAsset(*rel, "my.file.tar.gz", body, "application/gzip"); err != nil {
		t.Fatal(err)
	}
	if b, _ := f.Asset("v1", "my.file.tar.gz"); string(b) != "two" {
		t.Fatalf("replaced asset = %q", b)
	}
	if len(f.assets) != 1 {
		t.Fatalf("stored files after a replacement = %d, want only the replacement", len(f.assets))
	}
	if err := f.AttachAsset(*rel, "other", strings.NewReader("x"), "text/plain"); err != nil {
		t.Fatal(err)
	}
	if rels := f.Releases(); len(rels) != 1 || len(rels[0].Assets) != 2 || rels[0].Assets[0].ID == rels[0].Assets[1].ID || len(f.assets) != 2 {
		t.Fatalf("Releases = %+v, stored files = %d, want two assets with their own IDs", f.Releases(), len(f.assets))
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

func TestAttachAssetFailures(t *testing.T) {
	f := NewFake()
	if err := f.AttachAsset(forge.Release{ID: 7}, "a", strings.NewReader("x"), "text/plain"); !errors.Is(err, forge.ErrNotFound) {
		t.Fatalf("attach to an unknown release = %v", err)
	}
	rel, _ := f.StageRelease("v1", "c1", "one", "", forge.Marks{Latest: true})
	if err := f.AttachAsset(*rel, "a", badSeeker{}, "text/plain"); err == nil || !strings.Contains(err.Error(), "seek") {
		t.Fatalf("attach of an unseekable body = %v", err)
	}
	if err := f.AttachAsset(*rel, "a", badReader{}, "text/plain"); err == nil || !strings.Contains(err.Error(), "read") {
		t.Fatalf("attach of an unreadable body = %v", err)
	}
	if _, ok := f.Asset("v1", "a"); ok {
		t.Fatal("a failed attach stored an asset")
	}
}

func TestFinalizeUnknownRelease(t *testing.T) {
	if _, err := NewFake().FinalizeRelease(forge.Release{ID: 99}, forge.Marks{Latest: true}); !errors.Is(err, forge.ErrNotFound) {
		t.Fatalf("FinalizeRelease unknown = %v", err)
	}
}

func TestMergePR(t *testing.T) {
	f := NewFake()
	pr, _ := f.CreatePR("h", "b", "t", "")
	if _, err := f.MergePR(99, "c1", "squash"); !errors.Is(err, forge.ErrNotFound) {
		t.Fatalf("unknown pull request: err = %v, want ErrNotFound", err)
	}
	if _, err := f.MergePR(pr.Number, "c1", "squash"); !errors.Is(err, forge.ErrHeadMoved) {
		t.Fatalf("head never set: err = %v, want ErrHeadMoved", err)
	}
	if _, err := f.MergePR(pr.Number, "", "squash"); err == nil || errors.Is(err, forge.ErrHeadMoved) {
		t.Fatalf("empty head: err = %v, want a refusal that is not ErrHeadMoved", err)
	}
	if open, _ := f.FindOpenPR("h", "b"); open == nil {
		t.Fatal("an empty head merged the pull request")
	}
	f.SetHead("h", "c2")
	if _, err := f.MergePR(pr.Number, "c1", "squash"); !errors.Is(err, forge.ErrHeadMoved) {
		t.Fatalf("stale head: err = %v, want ErrHeadMoved", err)
	}
	if open, _ := f.FindOpenPR("h", "b"); open == nil {
		t.Fatal("a refused merge closed the pull request")
	}
	got, err := f.MergePR(pr.Number, "c2", "squash")
	if err != nil || got.Number != pr.Number {
		t.Fatalf("MergePR = %+v, %v", got, err)
	}
	if open, _ := f.FindOpenPR("h", "b"); open != nil {
		t.Fatalf("FindOpenPR after merge = %+v, want nil", open)
	}
	if _, err := f.MergePR(pr.Number, "c2", "squash"); !errors.Is(err, forge.ErrNotMergeable) {
		t.Fatalf("second merge: err = %v, want ErrNotMergeable", err)
	}
	calls := f.CallsTo("MergePR")
	if len(calls) != 6 || calls[4].Args[0] != pr.Number || calls[4].Args[1] != "c2" || calls[4].Args[2] != "squash" {
		t.Fatalf("MergePR calls = %+v", calls)
	}
}

func TestFailInjection(t *testing.T) {
	calls := map[string]func(f *Fake) error{
		"FindOpenPR": func(f *Fake) error { _, err := f.FindOpenPR("h", "b"); return err },
		"CreatePR":   func(f *Fake) error { _, err := f.CreatePR("h", "b", "t", ""); return err },
		"UpdatePR":   func(f *Fake) error { _, err := f.UpdatePR(1, "t", ""); return err },
		"MergePR":    func(f *Fake) error { _, err := f.MergePR(1, "c1", "squash"); return err },
		"StageRelease": func(f *Fake) error {
			_, err := f.StageRelease("v1", "c1", "n", "", forge.Marks{Latest: true})
			return err
		},
		"PublishRelease": func(f *Fake) error {
			_, err := f.PublishRelease("v1", "c1", "n", "", forge.Marks{Latest: true})
			return err
		},
		"FindRelease": func(f *Fake) error { _, err := f.FindRelease("v1"); return err },
		"AttachAsset": func(f *Fake) error {
			return f.AttachAsset(forge.Release{ID: 1}, "a.zip", strings.NewReader("x"), "application/zip")
		},
		"FinalizeRelease": func(f *Fake) error {
			_, err := f.FinalizeRelease(forge.Release{ID: 1}, forge.Marks{Latest: true})
			return err
		},
	}
	for method, call := range calls {
		t.Run(method, func(t *testing.T) {
			f := NewFake()
			f.Fail(method, forge.ErrUnauthorized)
			if err := call(f); !errors.Is(err, forge.ErrUnauthorized) {
				t.Fatalf("err = %v", err)
			}
			if len(f.CallsTo(method)) != 1 {
				t.Fatal("failed call not recorded")
			}
			if len(f.PRs()) != 0 || len(f.Releases()) != 0 {
				t.Fatal("failed call changed state")
			}
			f.Fail(method, nil)
			if err := call(f); errors.Is(err, forge.ErrUnauthorized) {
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
	if _, err := f.FindRelease("v1"); err == nil {
		t.Fatal("FindRelease of a missing tag succeeded")
	}
	want := []Call{
		{"CreatePR", []any{"h", "b", "t", "x"}},
		{"FindRelease", []any{"v1"}},
	}
	if got := f.Calls(); !reflect.DeepEqual(got, want) {
		t.Fatalf("Calls = %+v", got)
	}
	if got := f.CallsTo("FindRelease"); len(got) != 1 {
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

func TestPublishingAReleaseStagedWithoutDraftsAppliesItsMarks(t *testing.T) {
	f := NewFake(WithoutDrafts())
	if _, err := f.StageRelease("v1", "c", "n", "", forge.Marks{}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.PublishRelease("v1", "c", "n", "", forge.Marks{Latest: true}); err != nil {
		t.Fatal(err)
	}
	if got := f.LatestTag(); got != "v1" {
		t.Errorf("latest = %q, want v1", got)
	}
}
