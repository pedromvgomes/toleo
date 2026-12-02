// Package githubtest provides Fake, an in-memory github.Client. Only tests import it.
package githubtest

import (
	"fmt"
	"slices"
	"sync"

	"github.com/vipengele/modyard/internal/github"
)

// Call records one method call with its arguments in call order.
type Call struct {
	Method string
	Args   []any
}

// Secret is a repository Actions secret as stored: the key it was sealed to and the
// sealed bytes.
type Secret struct {
	KeyID  string
	Sealed []byte
}

// Fake is an in-memory github.Client for one repository. Its methods follow the
// github.Client contract. Every call is recorded, and Fail makes a method return a chosen
// error. It is safe for concurrent use.
type Fake struct {
	mu            sync.Mutex
	prs           []github.PR
	releases      map[string]github.Release
	keyID, key    string
	secrets       map[string]Secret
	installations []github.Installation
	calls         []Call
	failures      map[string]error
	nextRelease   int64
}

var _ github.Client = (*Fake)(nil)

// NewFake returns an empty Fake with no pull requests, releases, secrets or installations.
func NewFake() *Fake {
	return &Fake{
		releases: map[string]github.Release{},
		secrets:  map[string]Secret{},
		failures: map[string]error{},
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

// SetPublicKey sets what RepoPublicKey returns.
func (f *Fake) SetPublicKey(keyID, key string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.keyID, f.key = keyID, key
}

// SetInstallations sets what RepoInstallations returns.
func (f *Fake) SetInstallations(installations ...github.Installation) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.installations = slices.Clone(installations)
}

// Secret returns the stored secret called name and whether it exists.
func (f *Fake) Secret(name string) (Secret, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	s, ok := f.secrets[name]
	s.Sealed = slices.Clone(s.Sealed)
	return s, ok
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

// GetReleaseByTag returns the release for tag, or github.ErrNotFound.
func (f *Fake) GetReleaseByTag(tag string) (*github.Release, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("GetReleaseByTag", tag); err != nil {
		return nil, err
	}
	r, ok := f.releases[tag]
	if !ok {
		return nil, github.ErrNotFound
	}
	return &r, nil
}

// CreateRelease creates the release for tag, and errors when tag already has one. The
// Fake holds no tags, so target is only recorded.
func (f *Fake) CreateRelease(tag, target, name, body string) (*github.Release, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("CreateRelease", tag, target, name, body); err != nil {
		return nil, err
	}
	if _, ok := f.releases[tag]; ok {
		return nil, fmt.Errorf("githubtest: release for tag %q already exists", tag)
	}
	f.nextRelease++
	r := github.Release{
		ID:      f.nextRelease,
		TagName: tag,
		Name:    name,
		Body:    body,
		URL:     "https://github.com/fake/repo/releases/tag/" + tag,
	}
	f.releases[tag] = r
	return &r, nil
}

// RepoPublicKey returns the key set with SetPublicKey.
func (f *Fake) RepoPublicKey() (keyID, key string, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("RepoPublicKey"); err != nil {
		return "", "", err
	}
	return f.keyID, f.key, nil
}

// SetRepoSecret stores the secret, replacing any with the same name.
func (f *Fake) SetRepoSecret(name, keyID string, sealed []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("SetRepoSecret", name, keyID, slices.Clone(sealed)); err != nil {
		return err
	}
	f.secrets[name] = Secret{KeyID: keyID, Sealed: slices.Clone(sealed)}
	return nil
}

// RepoInstallations returns the installations set with SetInstallations, standing for the
// Apps installed on the repository's owner account. A failure injected for it models
// ErrNotFound for an owner that is not an organisation.
func (f *Fake) RepoInstallations() ([]github.Installation, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := f.begin("RepoInstallations"); err != nil {
		return nil, err
	}
	return slices.Clone(f.installations), nil
}
