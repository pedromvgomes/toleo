// Package github is how modyard reaches the GitHub REST API: one interface, so every
// caller can be tested against a fake.
package github

import "errors"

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
}

// Installation is a GitHub App installed on the repository.
type Installation struct {
	ID      int64  `json:"id"`
	AppSlug string `json:"app_slug"`
	AppID   int64  `json:"app_id"`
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
	// GetReleaseByTag returns the release for tag, or ErrNotFound when the tag has none.
	GetReleaseByTag(tag string) (*Release, error)
	// CreateRelease creates a release for tag. target is the commit the tag must point
	// to: GitHub creates a tag that does not exist at target, never at the head of the
	// default branch.
	CreateRelease(tag, target, name, body string) (*Release, error)
	// RepoPublicKey returns the repository's Actions secrets public key and its ID.
	RepoPublicKey() (keyID, key string, err error)
	// SetRepoSecret stores a repository Actions secret. sealed is the value already
	// encrypted to the key identified by keyID.
	SetRepoSecret(name, keyID string, sealed []byte) error
	// RepoInstallations lists the GitHub Apps installed on the repository's owner account.
	// The listing is organisation-wide, so a listed App may not have access to this
	// repository. It returns ErrNotFound when the owner is not an organisation.
	RepoInstallations() ([]Installation, error)
}
