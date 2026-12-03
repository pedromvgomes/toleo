// Package github is how modyard reaches the GitHub REST API: one interface, so every
// caller can be tested against a fake.
package github

import (
	"errors"
	"io"
	"strings"
)

var (
	// ErrNotFound is returned when the requested resource does not exist.
	ErrNotFound = errors.New("github: not found")
	// ErrUnauthorized is returned when GitHub rejects the token or the token lacks
	// permission for the operation.
	ErrUnauthorized = errors.New("github: unauthorized")
)

// PR is a pull request.
type PR struct {
	Number int    `json:"number"`
	URL    string `json:"url"`
	Title  string `json:"title"`
	Body   string `json:"body"`
	// Head is the name of the branch the pull request proposes to merge.
	Head string `json:"head"`
	// Base is the name of the branch the pull request merges into.
	Base string `json:"base"`
}

// Release is a GitHub release.
type Release struct {
	ID      int64  `json:"id"`
	TagName string `json:"tag_name"`
	Name    string `json:"name"`
	Body    string `json:"body"`
	URL     string `json:"url"`
	// Draft is true for a release that is not published. A draft is visible only to a
	// token with write access to the repository.
	Draft bool `json:"draft"`
	// UploadURL is the RFC 6570 URI template assets are uploaded to, as GitHub returns
	// it, such as https://uploads.github.com/repos/o/r/releases/1/assets{?name,label}.
	UploadURL string `json:"upload_url"`
	// Assets are the files attached to the release, under the names GitHub stored them
	// as (see AssetName).
	Assets []Asset `json:"assets"`
}

// Asset is a file attached to a release.
type Asset struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// Client is the set of GitHub operations modyard performs against one repository.
type Client interface {
	// FindOpenPR returns the open pull request from head into base, or nil, nil when
	// there is none.
	FindOpenPR(head, base string) (*PR, error)
	// CreatePR opens a pull request from head into base.
	CreatePR(head, base, title, body string) (*PR, error)
	// UpdatePR replaces the title and body of the pull request with the given number.
	// It returns ErrNotFound when no such pull request exists.
	UpdatePR(number int, title, body string) (*PR, error)
	// GetReleaseByTag returns the published release for tag, or ErrNotFound when the tag
	// has none. A draft release is never returned.
	GetReleaseByTag(tag string) (*Release, error)
	// CreateRelease creates a release for tag. target is the commit the tag must point
	// to: GitHub creates a tag that does not exist at target, never at the head of the
	// default branch. A draft release is created unpublished.
	CreateRelease(tag, target, name, body string, draft bool) (*Release, error)
	// FindRelease returns the release, draft or published, for tag, or ErrNotFound when
	// the tag has none. A token without write access sees no drafts, so a draft reads
	// as ErrNotFound for it.
	FindRelease(tag string) (*Release, error)
	// UploadAsset attaches body, read in full from its start, to rel as name with the
	// given content type. GitHub refuses a name rel already has an asset under, after
	// AssetName's normalisation.
	UploadAsset(rel Release, name string, body io.ReadSeeker, contentType string) error
	// DeleteAsset deletes the release asset with id, or returns ErrNotFound.
	DeleteAsset(id int64) error
	// PublishRelease publishes the draft release with id and returns it, or returns
	// ErrNotFound.
	PublishRelease(id int64) (*Release, error)
}

// AssetName returns the name GitHub stores an asset uploaded as name under, so a caller
// can tell whether a release already has it. GitHub renames names with special
// characters without documenting the exact rule; AssetName applies the part that is
// known: ASCII letters, digits, '.', '_', '-' and '+' are kept, and every other
// character, a space or a non-ASCII rune included, becomes '.'. GitHub also renames
// names with a leading or trailing period in a way AssetName does not model, so such
// a name is returned unchanged apart from that mapping.
func AssetName(name string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case 'a' <= r && r <= 'z', 'A' <= r && r <= 'Z', '0' <= r && r <= '9',
			r == '.', r == '_', r == '-', r == '+':
			return r
		}
		return '.'
	}, name)
}
