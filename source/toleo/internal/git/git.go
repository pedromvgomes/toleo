// Package git is how toleo reaches a git repository: one interface, implemented by
// executing the git binary, so every caller can be tested against a fake.
package git

import "fmt"

// Tag is a tag and the commit it points to.
type Tag struct {
	// Name is the full tag name, including any module prefix, e.g. "libs/a/v1.2.0".
	Name string
	// Commit is the SHA of the commit the tag points to. Annotated tags are peeled to
	// the commit they annotate.
	Commit string
}

// Commit is a commit and the files it touched.
type Commit struct {
	// SHA is the full commit hash.
	SHA string
	// Subject is the first line of the commit message.
	Subject string
	// Body is the rest of the commit message after the subject.
	Body string
	// Files are the repository-relative paths the commit touched.
	Files []string
}

// Git is the set of git operations toleo performs.
type Git interface {
	// Tags returns the tags named "<prefix>v*". An empty prefix matches only bare "v*"
	// tags; "libs/a/" matches only "libs/a/v*" tags.
	Tags(prefix string) ([]Tag, error)

	// Log returns the commits reachable from until and not from since, with the files
	// each touched. An empty since starts from the root. A non-empty paths limits the
	// result to commits touching those paths. It returns a *ShallowError when the
	// history needed to answer is missing.
	Log(since, until string, paths []string) ([]Commit, error)

	// FirstCommitAdding returns the oldest commit that added the file at path.
	FirstCommitAdding(path string) (string, error)

	// LastCommitTouching returns the most recent commit reachable from rev that touched path.
	LastCommitTouching(path, rev string) (string, error)

	// ResolveRev returns the SHA of the commit rev names, whether or not that commit
	// touched any file. It returns a *ShallowError when rev does not resolve in a
	// shallow clone.
	ResolveRev(rev string) (string, error)

	// ShowFile returns the contents of path as of rev.
	ShowFile(rev, path string) ([]byte, error)

	// ListTree returns the files under dir as of rev, as repository-relative paths in
	// byte order, recursing into subdirectories. A dir of "" or "." is the repository
	// root. A directory with no files, or none at all, gives an empty list.
	ListTree(rev, dir string) ([]string, error)

	// TreeHash returns the hash of the tree for the directory path as of rev, or of the
	// blob when path is a file.
	TreeHash(rev, path string) (string, error)

	// IsShallow reports whether the repository is a shallow clone.
	IsShallow() (bool, error)

	// CreateAnnotatedTag creates an annotated tag called name at rev with message.
	CreateAnnotatedTag(name, rev, message string) error

	// DeleteTag deletes the local tag called name. It returns an error when there is
	// no such tag.
	DeleteTag(name string) error

	// PushTags pushes tags to remote in a single atomic push: either every tag lands or
	// none does.
	PushTags(remote string, tags []string) error

	// MoveAnnotatedTag points the annotated tag called name at rev with message, replacing
	// the local tag when it exists.
	MoveAnnotatedTag(name, rev, message string) error

	// ForcePushTag pushes the one tag called name to remote, overwriting the remote's tag of
	// that name. No other ref is forced.
	ForcePushTag(remote, name string) error

	// CurrentBranch returns the name of the checked-out branch.
	CurrentBranch() (string, error)

	// CreateBranch creates a branch called name at rev and checks it out.
	CreateBranch(name, rev string) error

	// ResetBranch points the branch called name at rev, creating it when it does not exist,
	// and checks it out.
	ResetBranch(name, rev string) error

	// Switch checks out the existing branch called name.
	Switch(name string) error

	// DefaultBranch returns the branch the HEAD of remote names, as a clone or
	// `git remote set-head` records it.
	DefaultBranch(remote string) (string, error)

	// Fetch updates the remote-tracking branches of remote, dropping those whose branch the
	// remote no longer has.
	Fetch(remote string) error

	// IsAncestor reports whether ancestor is reachable from rev. A commit is its own ancestor.
	IsAncestor(ancestor, rev string) (bool, error)

	// Commit commits the changes to paths with message and returns the new commit's SHA.
	Commit(message string, paths []string) (string, error)

	// Restore restores paths in the index and working tree to their content at rev.
	Restore(rev string, paths []string) error

	// Push pushes branch to remote, forcing the update when force is set.
	Push(remote, branch string, force bool) error

	// StatusClean reports whether the working tree has no uncommitted changes.
	StatusClean() (bool, error)
}

// ShallowError reports that history needed to answer a query is absent because the
// repository is a shallow clone. Match it with errors.As.
type ShallowError struct {
	// Rev is the revision whose history is incomplete.
	Rev string
}

// Error names the revision and the two ways to deepen the clone.
func (e *ShallowError) Error() string {
	return fmt.Sprintf("history for %q is missing because the repository is a shallow clone: "+
		"run `git fetch --unshallow`, or set `fetch-depth: 0` on the checkout step in CI", e.Rev)
}
