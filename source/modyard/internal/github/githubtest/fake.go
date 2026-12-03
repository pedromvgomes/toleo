// Package githubtest provides Fake, an in-memory github.Client. Only tests import it.
package githubtest

import (
	"cmp"
	"fmt"
	"io"
	"slices"
	"sync"

	"github.com/vipengele/modyard/internal/github"
)

// Call records one method call with its arguments in call order.
type Call struct {
	Method string
	Args   []any
}

// Fake is an in-memory github.Client for one repository. Its methods follow the
// github.Client contract. Every call is recorded, and Fail makes a method return a chosen
// error. It is safe for concurrent use.
type Fake struct {
	mu          sync.Mutex
	prs         []github.PR
	releases    map[string]github.Release
	calls       []Call
	failures    map[string]error
	nextRelease int64
	// assets holds each uploaded asset's bytes by asset id.
	assets    map[int64][]byte
	nextAsset int64
}

var _ github.Client = (*Fake)(nil)

// NewFake returns an empty Fake with no pull requests or releases.
func NewFake() *Fake {
	return &Fake{
		releases: map[string]github.Release{},
		failures: map[string]error{},
		assets:   map[int64][]byte{},
	}
}

// Fail makes every later call to method return err without changing state; a nil err
// clears it. method is the Go method name, such as "CreatePR". The call is still recorded.
func (f *Fake) Fail(method string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err == nil {
		delete(f.failures, method)
		return
	}
	f.failures[method] = err
}

// Calls returns a copy of the recorded calls in the order they were made.
func (f *Fake) Calls() []Call {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

// CallsTo returns the recorded calls to method in the order they were made.
func (f *Fake) CallsTo(method string) []Call {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []Call
	for _, c := range f.calls {
		if c.Method == method {
			out = append(out, c)
		}
	}
	return out
}

// PRs returns a copy of every pull request in creation order.
func (f *Fake) PRs() []github.PR {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.prs)
}

// begin records the call and returns the error injected for method. The caller holds mu.
func (f *Fake) begin(method string, args ...any) error {
	f.calls = append(f.calls, Call{Method: method, Args: args})
	return f.failures[method]
}

// FindOpenPR returns the first pull request from head into base, or nil, nil.
func (f *Fake) FindOpenPR(head, base string) (*github.PR, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("FindOpenPR", head, base); err != nil {
		return nil, err
	}
	for _, pr := range f.prs {
		if pr.Head == head && pr.Base == base {
			return &pr, nil
		}
	}
	return nil, nil
}

// CreatePR opens a pull request numbered after the ones already created.
func (f *Fake) CreatePR(head, base, title, body string) (*github.PR, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("CreatePR", head, base, title, body); err != nil {
		return nil, err
	}
	n := len(f.prs) + 1
	pr := github.PR{
		Number: n,
		URL:    fmt.Sprintf("https://github.com/fake/repo/pull/%d", n),
		Title:  title,
		Body:   body,
		Head:   head,
		Base:   base,
	}
	f.prs = append(f.prs, pr)
	return &pr, nil
}

// UpdatePR replaces the title and body, or returns github.ErrNotFound.
func (f *Fake) UpdatePR(number int, title, body string) (*github.PR, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("UpdatePR", number, title, body); err != nil {
		return nil, err
	}
	for i := range f.prs {
		if f.prs[i].Number == number {
			f.prs[i].Title, f.prs[i].Body = title, body
			pr := f.prs[i]
			return &pr, nil
		}
	}
	return nil, github.ErrNotFound
}

// Releases returns a copy of every release, drafts included, in creation order.
func (f *Fake) Releases() []github.Release {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]github.Release, 0, len(f.releases))
	for _, r := range f.releases {
		out = append(out, cloneRelease(r))
	}
	slices.SortFunc(out, func(a, b github.Release) int { return cmp.Compare(a.ID, b.ID) })
	return out
}

// Asset returns the bytes of the asset stored as name on the release for tag, and
// whether there is one. name is matched as stored, after github.AssetName.
func (f *Fake) Asset(tag, name string) ([]byte, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, a := range f.releases[tag].Assets {
		if a.Name == name {
			return slices.Clone(f.assets[a.ID]), true
		}
	}
	return nil, false
}

func cloneRelease(r github.Release) github.Release {
	r.Assets = slices.Clone(r.Assets)
	return r
}

// releaseByID returns the tag of the release with id. The caller holds mu.
func (f *Fake) releaseByID(id int64) (string, bool) {
	for tag, r := range f.releases {
		if r.ID == id {
			return tag, true
		}
	}
	return "", false
}

// GetReleaseByTag returns the published release for tag, or github.ErrNotFound. A draft
// reads as github.ErrNotFound, as it does from GitHub's tag endpoint.
func (f *Fake) GetReleaseByTag(tag string) (*github.Release, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("GetReleaseByTag", tag); err != nil {
		return nil, err
	}
	r, ok := f.releases[tag]
	if !ok || r.Draft {
		return nil, github.ErrNotFound
	}
	r = cloneRelease(r)
	return &r, nil
}

// FindRelease returns the release for tag, draft or published, or github.ErrNotFound.
func (f *Fake) FindRelease(tag string) (*github.Release, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("FindRelease", tag); err != nil {
		return nil, err
	}
	r, ok := f.releases[tag]
	if !ok {
		return nil, github.ErrNotFound
	}
	r = cloneRelease(r)
	return &r, nil
}

// CreateRelease creates the release for tag, and errors when tag already has one, draft
// or published. The Fake holds no tags, so target is only recorded.
func (f *Fake) CreateRelease(tag, target, name, body string, draft bool) (*github.Release, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("CreateRelease", tag, target, name, body, draft); err != nil {
		return nil, err
	}
	if _, ok := f.releases[tag]; ok {
		return nil, fmt.Errorf("githubtest: release for tag %q already exists", tag)
	}
	f.nextRelease++
	r := github.Release{
		ID:        f.nextRelease,
		TagName:   tag,
		Name:      name,
		Body:      body,
		URL:       "https://github.com/fake/repo/releases/tag/" + tag,
		Draft:     draft,
		UploadURL: fmt.Sprintf("https://uploads.github.com/repos/fake/repo/releases/%d/assets{?name,label}", f.nextRelease),
	}
	f.releases[tag] = r
	r = cloneRelease(r)
	return &r, nil
}

// UploadAsset stores body as an asset of rel under github.AssetName(name). It returns
// github.ErrNotFound when rel does not exist, and a 422 error, as GitHub does, when the
// release already has an asset of that name. Only the call's name and content type are
// recorded, not the bytes.
func (f *Fake) UploadAsset(rel github.Release, name string, body io.ReadSeeker, contentType string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("UploadAsset", rel.ID, name, contentType); err != nil {
		return err
	}
	tag, ok := f.releaseByID(rel.ID)
	if !ok {
		return github.ErrNotFound
	}
	stored := github.AssetName(name)
	r := f.releases[tag]
	for _, a := range r.Assets {
		if a.Name == stored {
			return fmt.Errorf("githubtest: upload %s to release %d: status 422: asset already_exists", stored, rel.ID)
		}
	}
	if _, err := body.Seek(0, io.SeekStart); err != nil {
		return err
	}
	data, err := io.ReadAll(body)
	if err != nil {
		return err
	}
	f.nextAsset++
	f.assets[f.nextAsset] = data
	r.Assets = append(slices.Clone(r.Assets), github.Asset{ID: f.nextAsset, Name: stored})
	f.releases[tag] = r
	return nil
}

// DeleteAsset deletes the asset with id from its release, or returns github.ErrNotFound.
func (f *Fake) DeleteAsset(id int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("DeleteAsset", id); err != nil {
		return err
	}
	for tag, r := range f.releases {
		i := slices.IndexFunc(r.Assets, func(a github.Asset) bool { return a.ID == id })
		if i >= 0 {
			r.Assets = slices.Delete(slices.Clone(r.Assets), i, i+1)
			f.releases[tag] = r
			delete(f.assets, id)
			return nil
		}
	}
	return github.ErrNotFound
}

// PublishRelease clears Draft on the release with id, or returns github.ErrNotFound.
func (f *Fake) PublishRelease(id int64) (*github.Release, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("PublishRelease", id); err != nil {
		return nil, err
	}
	tag, ok := f.releaseByID(id)
	if !ok {
		return nil, github.ErrNotFound
	}
	r := f.releases[tag]
	r.Draft = false
	f.releases[tag] = r
	r = cloneRelease(r)
	return &r, nil
}
