// Package forgetest provides Fake, an in-memory forge.Forge, and Run, the contract suite
// every forge.Forge implementation passes. Only tests import it.
package forgetest

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"slices"
	"sync"

	"github.com/pedromvgomes/toleo/internal/forge"
)

// Call records one method call with its arguments in call order.
type Call struct {
	Method string
	Args   []any
}

// Option configures a Fake.
type Option func(*Fake)

// WithoutDrafts makes the Fake a forge without draft releases: a staged release is held
// back from FindRelease, which reports it as not found until FinalizeRelease makes it
// final, and Capabilities reports no DraftReleases. Since the forge cannot show that a
// staged release exists, StageRelease of a tag that already has one returns it, and
// PublishRelease of such a tag finalizes it.
func WithoutDrafts() Option { return func(f *Fake) { f.drafts = false } }

// Fake is an in-memory forge.Forge for one repository. Every call is recorded, and Fail
// makes a method return a chosen error. It is safe for concurrent use.
type Fake struct {
	mu          sync.Mutex
	drafts      bool
	prs         []forge.PR
	merged      map[int]bool
	heads       map[string]string
	releases    map[string]forge.Release
	calls       []Call
	failures    map[string]error
	nextRelease int64
	// latest is the tag of the release presented as the latest.
	latest string
	// assets holds each attached asset's bytes by asset id.
	assets    map[int64][]byte
	nextAsset int64
}

var _ forge.Forge = (*Fake)(nil)

// NewFake returns an empty Fake with no pull requests or releases. Without options it
// has draft releases.
func NewFake(opts ...Option) *Fake {
	f := &Fake{
		drafts:   true,
		merged:   map[int]bool{},
		heads:    map[string]string{},
		releases: map[string]forge.Release{},
		failures: map[string]error{},
		assets:   map[int64][]byte{},
	}
	for _, o := range opts {
		o(f)
	}
	return f
}

// Capabilities reports DraftReleases unless the Fake was built WithoutDrafts.
func (f *Fake) Capabilities() forge.Capabilities {
	return forge.Capabilities{DraftReleases: f.drafts}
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
func (f *Fake) PRs() []forge.PR {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.prs)
}

// SetHead sets the commit the branch points to, the head a pull request from it has.
func (f *Fake) SetHead(branch, sha string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.heads[branch] = sha
}

// Releases returns a copy of every release, staged ones included, in creation order.
func (f *Fake) Releases() []forge.Release {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]forge.Release, 0, len(f.releases))
	for _, r := range f.releases {
		out = append(out, cloneRelease(r))
	}
	slices.SortFunc(out, func(a, b forge.Release) int { return cmp.Compare(a.ID, b.ID) })
	return out
}

// LatestTag returns the tag of the release presented as the latest, or "" when there is
// none.
func (f *Fake) LatestTag() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.latest
}

// mark makes the final release of tag the latest one when marks say so. The caller holds mu.
func (f *Fake) mark(tag string, marks forge.Marks) {
	if marks.IsLatest() {
		f.latest = tag
	}
}

// Asset returns the bytes of the asset stored as name on the release for tag, staged or
// final, and whether there is one. name is matched as stored, after forge.AssetName.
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

// begin records the call and returns the error injected for method. The caller holds mu.
func (f *Fake) begin(method string, args ...any) error {
	f.calls = append(f.calls, Call{Method: method, Args: args})
	return f.failures[method]
}

// FindOpenPR returns the first unmerged pull request from head into base, or nil, nil.
func (f *Fake) FindOpenPR(head, base string) (*forge.PR, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("FindOpenPR", head, base); err != nil {
		return nil, err
	}
	for _, pr := range f.prs {
		if pr.Head == head && pr.Base == base && !f.merged[pr.Number] {
			return &pr, nil
		}
	}
	return nil, nil
}

// CreatePR opens a pull request numbered after the ones already created.
func (f *Fake) CreatePR(head, base, title, body string) (*forge.PR, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("CreatePR", head, base, title, body); err != nil {
		return nil, err
	}
	n := len(f.prs) + 1
	pr := forge.PR{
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

// UpdatePR replaces the title and body, or returns forge.ErrNotFound.
func (f *Fake) UpdatePR(number int, title, body string) (*forge.PR, error) {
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
	return nil, forge.ErrNotFound
}

// MergePR merges the pull request when SetHead gave its head branch the commit headSHA.
// It returns forge.ErrNotFound for an unknown pull request, forge.ErrHeadMoved when the
// head is another commit, an error for an empty headSHA, and forge.ErrNotMergeable for one already merged. A merged pull
// request is no longer found by FindOpenPR.
func (f *Fake) MergePR(number int, headSHA, method string) (*forge.PR, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("MergePR", number, headSHA, method); err != nil {
		return nil, err
	}
	if headSHA == "" {
		return nil, errors.New("forgetest: merge needs the head commit")
	}
	for _, pr := range f.prs {
		if pr.Number != number {
			continue
		}
		switch {
		case f.merged[number]:
			return nil, forge.ErrNotMergeable
		case f.heads[pr.Head] != headSHA:
			return nil, forge.ErrHeadMoved
		}
		f.merged[number] = true
		return &pr, nil
	}
	return nil, forge.ErrNotFound
}

func cloneRelease(r forge.Release) forge.Release {
	r.Assets = slices.Clone(r.Assets)
	return r
}

// releaseByID returns the tag of the release with id. The caller holds mu.
func (f *Fake) releaseByID(id int64) (tag string, ok bool) {
	for tag, r := range f.releases {
		if r.ID == id {
			return tag, true
		}
	}
	return
}

// FindRelease returns the release for tag, staged or final, or forge.ErrNotFound. A Fake
// without drafts reports a staged release as not found.
func (f *Fake) FindRelease(tag string) (*forge.Release, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("FindRelease", tag); err != nil {
		return nil, err
	}
	r, ok := f.releases[tag]
	if !ok || (!f.drafts && !r.Final) {
		return nil, forge.ErrNotFound
	}
	r = cloneRelease(r)
	return &r, nil
}

// create adds the release of tag. The caller holds mu. The Fake holds no tags, so target
// is only recorded by the caller's call.
func (f *Fake) create(tag, name, body string, final bool) forge.Release {
	f.nextRelease++
	r := forge.Release{
		ID:        f.nextRelease,
		Tag:       tag,
		Name:      name,
		Body:      body,
		URL:       "https://github.com/fake/repo/releases/tag/" + tag,
		Final:     final,
		UploadURL: fmt.Sprintf("https://uploads.github.com/repos/fake/repo/releases/%d/assets{?name,label}", f.nextRelease),
	}
	f.releases[tag] = r
	return cloneRelease(r)
}

// StageRelease creates the staged release for tag. It errors when tag already has a
// release, except in a Fake without drafts, where a staged release is returned again.
func (f *Fake) StageRelease(tag, target, name, body string, marks forge.Marks) (*forge.Release, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("StageRelease", tag, target, name, body, marks); err != nil {
		return nil, err
	}
	if old, ok := f.releases[tag]; ok {
		if !f.drafts && !old.Final {
			old = cloneRelease(old)
			return &old, nil
		}
		return nil, fmt.Errorf("forgetest: release for tag %q already exists", tag)
	}
	r := f.create(tag, name, body, false)
	return &r, nil
}

// PublishRelease creates the final release for tag. It errors when tag already has a
// release, except in a Fake without drafts, where a release staged under the tag is
// made final, with its files and the name and body given here.
func (f *Fake) PublishRelease(tag, target, name, body string, marks forge.Marks) (*forge.Release, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("PublishRelease", tag, target, name, body, marks); err != nil {
		return nil, err
	}
	if old, ok := f.releases[tag]; ok {
		if f.drafts || old.Final {
			return nil, fmt.Errorf("forgetest: release for tag %q already exists", tag)
		}
		old.Name, old.Body, old.Final = name, body, true
		f.releases[tag] = old
		f.mark(tag, marks)
		old = cloneRelease(old)
		return &old, nil
	}
	r := f.create(tag, name, body, true)
	f.mark(tag, marks)
	return &r, nil
}

// AttachAsset stores body as an asset of rel under forge.AssetName(name), replacing the
// asset of that name rel already holds. It returns forge.ErrNotFound when rel does not
// exist. Only the call's name and content type are recorded, not the bytes.
func (f *Fake) AttachAsset(rel forge.Release, name string, body io.ReadSeeker, contentType string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("AttachAsset", rel.ID, name, contentType); err != nil {
		return err
	}
	tag, ok := f.releaseByID(rel.ID)
	if !ok {
		return forge.ErrNotFound
	}
	if _, err := body.Seek(0, io.SeekStart); err != nil {
		return err
	}
	data, err := io.ReadAll(body)
	if err != nil {
		return err
	}
	stored := forge.AssetName(name)
	r := f.releases[tag]
	kept := slices.DeleteFunc(slices.Clone(r.Assets), func(a forge.Asset) bool {
		if a.Name != stored {
			return false
		}
		delete(f.assets, a.ID)
		return true
	})
	f.nextAsset++
	f.assets[f.nextAsset] = data
	r.Assets = append(kept, forge.Asset{ID: f.nextAsset, Name: stored})
	f.releases[tag] = r
	return nil
}

// FinalizeRelease makes the release rel final, or returns forge.ErrNotFound.
func (f *Fake) FinalizeRelease(rel forge.Release, marks forge.Marks) (*forge.Release, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("FinalizeRelease", rel.ID, marks); err != nil {
		return nil, err
	}
	tag, ok := f.releaseByID(rel.ID)
	if !ok {
		return nil, forge.ErrNotFound
	}
	r := f.releases[tag]
	r.Final = true
	f.releases[tag] = r
	f.mark(tag, marks)
	r = cloneRelease(r)
	return &r, nil
}
