package githubtest

import (
	"errors"
	"reflect"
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
	r, err := f.CreateRelease("v1", "c1", "one", "notes")
	if err != nil || r.TagName != "v1" || r.ID == 0 {
		t.Fatalf("CreateRelease = %+v, %v", r, err)
	}
	if got := f.CallsTo("CreateRelease"); len(got) != 1 || !reflect.DeepEqual(got[0].Args, []any{"v1", "c1", "one", "notes"}) {
		t.Fatalf("CreateRelease calls = %+v, want the target recorded", got)
	}
	r2, _ := f.CreateRelease("v2", "c2", "two", "")
	if r2.ID == r.ID {
		t.Fatal("release IDs collide")
	}
	got, err := f.GetReleaseByTag("v1")
	if err != nil || *got != *r {
		t.Fatalf("GetReleaseByTag = %+v, %v", got, err)
	}
	if _, err := f.CreateRelease("v1", "c1", "dup", ""); err == nil {
		t.Fatal("CreateRelease for an existing tag succeeded")
	}
}

func TestKeyAndSecrets(t *testing.T) {
	f := NewFake()
	f.SetPublicKey("kid", "key")
	id, key, err := f.RepoPublicKey()
	if err != nil || id != "kid" || key != "key" {
		t.Fatalf("RepoPublicKey = %q, %q, %v", id, key, err)
	}
	if _, ok := f.Secret("S"); ok {
		t.Fatal("unset secret found")
	}
	sealed := []byte{1, 2}
	if err := f.SetRepoSecret("S", "kid", sealed); err != nil {
		t.Fatal(err)
	}
	sealed[0] = 9
	s, ok := f.Secret("S")
	if !ok || s.KeyID != "kid" || !reflect.DeepEqual(s.Sealed, []byte{1, 2}) {
		t.Fatalf("Secret = %+v, %v", s, ok)
	}
}

func TestInstallations(t *testing.T) {
	f := NewFake()
	if got, err := f.RepoInstallations(); err != nil || len(got) != 0 {
		t.Fatalf("RepoInstallations empty = %v, %v", got, err)
	}
	want := github.Installation{ID: 1, AppSlug: "app", AppID: 2}
	f.SetInstallations(want)
	got, err := f.RepoInstallations()
	if err != nil || !reflect.DeepEqual(got, []github.Installation{want}) {
		t.Fatalf("RepoInstallations = %v, %v", got, err)
	}
}

func TestFailInjection(t *testing.T) {
	calls := map[string]func(f *Fake) error{
		"FindOpenPR":        func(f *Fake) error { _, err := f.FindOpenPR("h", "b"); return err },
		"CreatePR":          func(f *Fake) error { _, err := f.CreatePR("h", "b", "t", ""); return err },
		"UpdatePR":          func(f *Fake) error { _, err := f.UpdatePR(1, "t", ""); return err },
		"GetReleaseByTag":   func(f *Fake) error { _, err := f.GetReleaseByTag("v1"); return err },
		"CreateRelease":     func(f *Fake) error { _, err := f.CreateRelease("v1", "c1", "n", ""); return err },
		"RepoPublicKey":     func(f *Fake) error { _, _, err := f.RepoPublicKey(); return err },
		"SetRepoSecret":     func(f *Fake) error { return f.SetRepoSecret("S", "k", nil) },
		"RepoInstallations": func(f *Fake) error { _, err := f.RepoInstallations(); return err },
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
			if len(f.PRs()) != 0 {
				t.Fatal("failed call changed state")
			}
			f.Fail(method, nil)
			if err := call(f); errors.Is(err, github.ErrUnauthorized) {
				t.Fatal("failure not cleared")
			}
		})
	}
}

func TestRepoPublicKeyFailureReturnsZeroValues(t *testing.T) {
	f := NewFake()
	f.SetPublicKey("kid", "key")
	f.Fail("RepoPublicKey", github.ErrUnauthorized)
	id, key, err := f.RepoPublicKey()
	if !errors.Is(err, github.ErrUnauthorized) || id != "" || key != "" {
		t.Fatalf("got %q %q %v", id, key, err)
	}
}

func TestCallRecording(t *testing.T) {
	f := NewFake()
	if _, err := f.CreatePR("h", "b", "t", "x"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.RepoPublicKey(); err != nil {
		t.Fatal(err)
	}
	if err := f.SetRepoSecret("S", "k", []byte{1}); err != nil {
		t.Fatal(err)
	}
	want := []Call{
		{"CreatePR", []any{"h", "b", "t", "x"}},
		{"RepoPublicKey", nil},
		{"SetRepoSecret", []any{"S", "k", []byte{1}}},
	}
	if got := f.Calls(); !reflect.DeepEqual(got, want) {
		t.Fatalf("Calls = %+v", got)
	}
	if got := f.CallsTo("RepoPublicKey"); len(got) != 1 {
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
