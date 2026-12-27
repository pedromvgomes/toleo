// Package forge is how release and publish reach a code forge: pull requests, Releases
// and the files attached to them. The interface is shaped by the release flow, not by
// any one forge's API, so every forge implements the same steps and a caller never
// branches on what a forge can do. github implements it over the GitHub REST API and
// forgetest holds an in-memory implementation and the contract suite every
// implementation passes.
package forge

import (
	"errors"
	"io"
	"strings"
)

var (
	// ErrNotFound is returned when the requested resource does not exist, or is not
	// visible to the credential in use.
	ErrNotFound = errors.New("forge: not found")
	// ErrUnauthorized is returned when the forge rejects the credential or the
	// credential lacks permission for the operation.
	ErrUnauthorized = errors.New("forge: unauthorized")
	// ErrHeadMoved is returned by MergePR when the head of the pull request is not the
	// commit the caller named.
	ErrHeadMoved = errors.New("forge: head moved")
	// ErrNotMergeable is returned by MergePR when the forge refuses to merge the pull
	// request, because it is closed, already merged or blocked.
	ErrNotMergeable = errors.New("forge: not mergeable")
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

// Release is a forge's release of one tag.
type Release struct {
	ID   int64  `json:"id"`
	Tag  string `json:"tag"`
	Name string `json:"name"`
	Body string `json:"body"`
	URL  string `json:"url"`
	// Final is true once the release is published: visible to everyone and done. A
	// staged release is not Final.
	Final bool `json:"final"`
	// UploadURL is where the forge takes the files of the release. Only the
	// implementation that produced it reads it.
	UploadURL string `json:"upload_url"`
	// Assets are the files attached to the release, under the names the forge stored
	// them as (see AssetName).
	Assets []Asset `json:"assets"`
}

// Asset is a file attached to a release.
type Asset struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// Marks is how a release is presented next to the other releases of the repository.
type Marks struct {
	// Prerelease marks a release of a version that is not stable.
	Prerelease bool
	// Latest asks for the release to be the one the forge presents as the latest.
	Latest bool
}

// IsLatest reports whether a release carrying m becomes the latest one: a pre-release
// never does, whatever Latest says.
func (m Marks) IsLatest() bool { return m.Latest && !m.Prerelease }

// Capabilities says what a forge can do beyond the steps every forge implements.
// Callers never branch on it: it describes a forge, for documentation and for the
// contract suite, which holds each implementation to what it declares.
type Capabilities struct {
	// DraftReleases is true when a staged release exists on the forge before it is
	// finalized, visible to a credential with write access. A forge without drafts
	// holds a staged release back some other way.
	DraftReleases bool
}

// Forge is the set of operations toleo performs against one repository on a forge.
//
// The release steps are staged: StageRelease makes the release of a tag without
// publishing it, AttachAsset adds files to it, and FinalizeRelease publishes it.
// PublishRelease does all of that at once for a release with no files. What staging
// and finalizing mean on a forge is that implementation's own business.
//
// Each of the three steps takes the Marks of the release. They take effect when the
// release becomes final: it becomes the latest one when Marks.IsLatest, and otherwise
// the latest one stays as it is.
type Forge interface {
	// FindOpenPR returns the open pull request from head into base, or nil, nil when
	// there is none.
	FindOpenPR(head, base string) (*PR, error)
	// CreatePR opens a pull request from head into base.
	CreatePR(head, base, title, body string) (*PR, error)
	// UpdatePR replaces the title and body of the pull request with the given number.
	// It returns ErrNotFound when no such pull request exists.
	UpdatePR(number int, title, body string) (*PR, error)
	// MergePR merges the pull request with the given number using method (the forge's
	// own name for it, such as "squash") and returns it. A nil error means the merge
	// happened, even when the returned PR holds only its number because the forge could
	// not be read afterwards. It merges only while the head of the pull request is
	// headSHA: ErrHeadMoved when it is another commit, ErrNotMergeable when the forge
	// refuses the merge, and ErrNotFound when no such pull request exists. An error
	// other than ErrHeadMoved or ErrNotFound does not prove the merge did not happen,
	// so ErrNotMergeable on a retry can mean the earlier call merged it. An empty headSHA
	// is refused without merging, since it would leave the merge with no head to guard.
	MergePR(number int, headSHA, method string) (*PR, error)

	// FindRelease returns the release for tag, or ErrNotFound when the credential
	// sees none. A release that is staged is returned with Final false, or not at
	// all by a forge that hides it from the credential, so ErrNotFound means the
	// release is not final and callers treat it as unfinished.
	FindRelease(tag string) (*Release, error)
	// StageRelease creates the release of tag without publishing it. target is the
	// commit the tag must point to: the forge creates a tag that does not exist at
	// target, never at the head of the default branch. It fails when tag already has
	// a final release.
	StageRelease(tag, target, name, body string, marks Marks) (*Release, error)
	// PublishRelease creates the release of tag already final, in one step, with the
	// same target as StageRelease. It fails when tag already has a final release.
	PublishRelease(tag, target, name, body string, marks Marks) (*Release, error)
	// AttachAsset attaches body, read in full from its start, to the staged release
	// rel as name with the given content type. A file rel already holds under the same
	// stored name (see AssetName) is replaced, so attaching is repeatable.
	AttachAsset(rel Release, name string, body io.ReadSeeker, contentType string) error
	// FinalizeRelease publishes the staged release rel and returns it. It returns
	// ErrNotFound when rel does not exist.
	FinalizeRelease(rel Release, marks Marks) (*Release, error)

	// Capabilities reports what this forge can do.
	Capabilities() Capabilities
}

// AssetName returns the name a forge stores an asset attached as name under, so a
// caller can tell whether a release already holds it. Forges rename names with special
// characters without documenting the exact rule; AssetName applies the part that is
// known: ASCII letters, digits, '.', '_', '-' and '+' are kept, and every other
// character, a space or a non-ASCII rune included, becomes '.'. A leading or trailing
// period is renamed in a way AssetName does not model, so such a name is returned
// unchanged apart from that mapping.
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
