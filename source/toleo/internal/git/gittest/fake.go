// Package gittest provides test doubles for package git: Fake, an in-memory git.Git, and
// Repo, a real temporary repository driven through the git binary. Only tests import it.
package gittest

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"path"
	"slices"
	"sort"
	"strings"

	"github.com/pedromvgomes/toleo/internal/git"
)

// CreatedTag records one CreateAnnotatedTag call.
type CreatedTag struct {
	Name    string
	Commit  string
	Message string
}

// PushedTags records one PushTags call.
type PushedTags struct {
	Remote string
	Tags   []string
}

// PushedBranch records one Push call.
type PushedBranch struct {
	Remote string
	Branch string
	Force  bool
}

// CreatedBranch records one CreateBranch call.
type CreatedBranch struct {
	Name   string
	Commit string
}

// MadeCommit records one Commit call.
type MadeCommit struct {
	Message string
	Paths   []string
	SHA     string
}

// Restored records one Restore call.
type Restored struct {
	Rev   string
	Paths []string
}

// Fake is an in-memory git.Git over a linear history: each commit's parent is the one added
// before it, and HEAD is the newest commit. Its methods follow git.Exec: the same tag
// filtering, the same log ordering and path matching, and a *git.ShallowError where the
// shallow flag is set and a needed revision is absent.
//
// A revision is a commit SHA, a tag name, a branch name or "HEAD". Log's until also takes
// "<rev>^!", the commit rev names without its ancestors.
type Fake struct {
	// CreatedTags, MovedTags, DeletedTags, PushedTags, ForcePushedTags, PushedBranches, CreatedBranches, ResetBranches,
	// Switches, Fetches, MadeCommits and Restores record the mutating calls in the order they were
	// made.
	CreatedTags     []CreatedTag
	MovedTags       []CreatedTag
	ForcePushedTags []PushedTags
	DeletedTags     []string
	PushedTags      []PushedTags
	PushedBranches  []PushedBranch
	CreatedBranches []CreatedBranch
	ResetBranches   []CreatedBranch
	Switches        []string
	Fetches         []string
	MadeCommits     []MadeCommit
	Restores        []Restored

	commits       []git.Commit
	tags          map[string]string
	branches      map[string]string
	current       string
	defaultBranch string
	blobs         map[string]map[string][]byte
	trees         map[string]string
	shallow       bool
	dirty         bool
	failures      map[string]error
}

var _ git.Git = (*Fake)(nil)

// NewFake returns an empty, non-shallow, clean repository on branch "main", whose remotes
// name "main" as their default branch.
func NewFake() *Fake {
	return &Fake{
		tags:          map[string]string{},
		branches:      map[string]string{},
		current:       "main",
		defaultBranch: "main",
		blobs:         map[string]map[string][]byte{},
		trees:         map[string]string{},
		failures:      map[string]error{},
	}
}

// AddCommit appends a commit touching files and returns its generated SHA. The current
// branch moves to it.
//
// The SHA is the commit's position in the history, counting from 1, as 40 lowercase hex
// digits: deterministic, unique within the Fake, and never git's all-zero null object name.
func (f *Fake) AddCommit(subject, body string, files ...string) string {
	sha := fmt.Sprintf("%040x", len(f.commits)+1)
	f.commits = append(f.commits, git.Commit{SHA: sha, Subject: subject, Body: body, Files: slices.Clone(files)})
	f.branches[f.current] = sha
	return sha
}

// SetFile sets the contents of path as of rev. The contents carry forward to every later
// commit until SetFile sets them again. It panics when rev is unknown.
func (f *Fake) SetFile(rev, path string, content []byte) {
	sha := f.commits[f.must(rev)].SHA
	if f.blobs[sha] == nil {
		f.blobs[sha] = map[string][]byte{}
	}
	f.blobs[sha][path] = slices.Clone(content)
}

// SetTreeHash sets the tree hash TreeHash reports for dir as of rev. An empty dir or "."
// is the repository root. It panics when rev is unknown.
func (f *Fake) SetTreeHash(rev, dir, hash string) {
	f.trees[f.commits[f.must(rev)].SHA+"\x00"+rootDir(dir)] = hash
}

// AddTag points the tag name at rev, replacing any tag of that name. It panics when rev is
// unknown.
func (f *Fake) AddTag(name, rev string) {
	f.tags[name] = f.commits[f.must(rev)].SHA
}

// SetShallow marks the repository as a shallow clone.
func (f *Fake) SetShallow(shallow bool) { f.shallow = shallow }

// SetClean sets whether the working tree has no uncommitted changes. A new Fake is clean.
func (f *Fake) SetClean(clean bool) { f.dirty = !clean }

// SetBranch points the branch name at rev without checking it out. A remote-tracking
// branch is a branch named "<remote>/<branch>". It panics when rev is unknown.
func (f *Fake) SetBranch(name, rev string) {
	f.branches[name] = f.commits[f.must(rev)].SHA
}

// SetDefaultBranch sets the branch DefaultBranch reports for every remote. An empty name
// makes DefaultBranch fail, as git does for a remote whose HEAD is not recorded.
func (f *Fake) SetDefaultBranch(name string) { f.defaultBranch = name }

// SetCurrentBranch checks out the branch name. The branch has no commit until one is added
// or the branch is created with CreateBranch.
func (f *Fake) SetCurrentBranch(name string) { f.current = name }

// FailNext makes the next call to method return err; the call after it behaves normally.
// method is the name of a git.Git method, such as "Tags".
func (f *Fake) FailNext(method string, err error) { f.failures[method] = err }

// fail returns and clears the error queued for method.
func (f *Fake) fail(method string) error {
	err := f.failures[method]
	delete(f.failures, method)
	return err
}

func rootDir(dir string) string {
	if dir == "." {
		return ""
	}
	return dir
}

// resolve returns the index of the commit rev names. An unknown rev is a *git.ShallowError
// in a shallow repository and a plain error otherwise.
func (f *Fake) resolve(rev string) (int, error) {
	idx, err := f.lookup(rev)
	if err != nil {
		return -1, f.shallowOr(rev, err)
	}
	return idx, nil
}

// lookup returns the index of the commit rev names, or an error when it names none. A
// full SHA wins over a tag or branch of the same name, as it does in git.
func (f *Fake) lookup(rev string) (int, error) {
	var idx int
	if rev == "HEAD" {
		idx = len(f.commits) - 1
	} else if idx = f.indexOf(rev); idx < 0 {
		if sha, ok := f.tags[rev]; ok {
			idx = f.indexOf(sha)
		} else if sha, ok := f.branches[rev]; ok {
			idx = f.indexOf(sha)
		}
	}
	if idx < 0 {
		return -1, fmt.Errorf("unknown revision %q", rev)
	}
	return idx, nil
}

func (f *Fake) indexOf(sha string) int {
	return slices.IndexFunc(f.commits, func(c git.Commit) bool { return c.SHA == sha })
}

func (f *Fake) must(rev string) int {
	idx, err := f.resolve(rev)
	if err != nil {
		panic("gittest: " + err.Error())
	}
	return idx
}

func (f *Fake) shallowOr(rev string, err error) error {
	if f.shallow {
		return &git.ShallowError{Rev: rev}
	}
	return err
}

// touches reports whether any file equals a path or lies under it. No paths match all.
func touches(files, paths []string) bool {
	if len(paths) == 0 {
		return true
	}
	for _, file := range files {
		for _, p := range paths {
			if file == p || strings.HasPrefix(file, p+"/") {
				return true
			}
		}
	}
	return false
}

// Tags returns the tags named "<prefix>v*" with no slash after the "v", sorted by name.
func (f *Fake) Tags(prefix string) ([]git.Tag, error) {
	if err := f.fail("Tags"); err != nil {
		return nil, err
	}
	var names []string
	for name := range f.tags {
		if rest, ok := strings.CutPrefix(name, prefix+"v"); ok && !strings.Contains(rest, "/") {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	var tags []git.Tag
	for _, name := range names {
		tags = append(tags, git.Tag{Name: name, Commit: f.tags[name]})
	}
	return tags, nil
}

// Log returns the commits reachable from until and not from since, newest first. An
// unknown until is a plain error even in a shallow repository, since the clone holds the
// end it checked out; only an unknown since is a *git.ShallowError there.
//
// An until of the form "<rev>^!" names rev alone, without its ancestors, and takes the
// same path filter. git accepts no since alongside it, and neither does Log.
func (f *Fake) Log(since, until string, paths []string) ([]git.Commit, error) {
	if err := f.fail("Log"); err != nil {
		return nil, err
	}
	rev, only := strings.CutSuffix(until, "^!")
	if only && since != "" {
		return nil, fmt.Errorf("unknown revision %q", since+".."+until)
	}
	end, err := f.lookup(rev)
	if err != nil {
		return nil, err
	}
	start := 0
	if only {
		start = end
	} else if since != "" {
		s, err := f.resolve(since)
		if err != nil {
			return nil, err
		}
		start = s + 1
	}
	var out []git.Commit
	for i := end; i >= start; i-- {
		if c := f.commits[i]; touches(c.Files, paths) {
			c.Files = slices.Clone(c.Files)
			out = append(out, c)
		}
	}
	return out, nil
}

// FirstCommitAdding returns the oldest commit that touches path, or path's directory.
func (f *Fake) FirstCommitAdding(path string) (string, error) {
	if err := f.fail("FirstCommitAdding"); err != nil {
		return "", err
	}
	for _, c := range f.commits {
		if touches(c.Files, []string{path}) {
			return c.SHA, nil
		}
	}
	return "", f.shallowOr("HEAD", fmt.Errorf("no commit adds %s", path))
}

// LastCommitTouching returns the newest commit at or before rev that touches path.
func (f *Fake) LastCommitTouching(path, rev string) (string, error) {
	if err := f.fail("LastCommitTouching"); err != nil {
		return "", err
	}
	idx, err := f.resolve(rev)
	if err != nil {
		return "", err
	}
	for i := idx; i >= 0; i-- {
		if touches(f.commits[i].Files, []string{path}) {
			return f.commits[i].SHA, nil
		}
	}
	return "", f.shallowOr(rev, fmt.Errorf("no commit reachable from %s touches %s", rev, path))
}

// ResolveRev returns the SHA of the commit rev names.
func (f *Fake) ResolveRev(rev string) (string, error) {
	if err := f.fail("ResolveRev"); err != nil {
		return "", err
	}
	idx, err := f.resolve(rev)
	if err != nil {
		return "", err
	}
	return f.commits[idx].SHA, nil
}

// ShowFile returns the contents SetFile set for path at rev or at the newest earlier commit.
func (f *Fake) ShowFile(rev, path string) ([]byte, error) {
	if err := f.fail("ShowFile"); err != nil {
		return nil, err
	}
	idx, err := f.resolve(rev)
	if err != nil {
		return nil, err
	}
	for i := idx; i >= 0; i-- {
		if b, ok := f.blobs[f.commits[i].SHA][path]; ok {
			return slices.Clone(b), nil
		}
	}
	return nil, fmt.Errorf("path %q does not exist in %q", path, rev)
}

// ListTree lists the paths SetFile set at rev or at an earlier commit that lie under dir,
// in byte order.
func (f *Fake) ListTree(rev, dir string) ([]string, error) {
	if err := f.fail("ListTree"); err != nil {
		return nil, err
	}
	idx, err := f.resolve(rev)
	if err != nil {
		return nil, err
	}
	dir = path.Clean(dir)
	seen := map[string]bool{}
	files := []string{}
	for i := 0; i <= idx; i++ {
		for p := range f.blobs[f.commits[i].SHA] {
			if !seen[p] && (dir == "." || strings.HasPrefix(p, dir+"/")) {
				seen[p] = true
				files = append(files, p)
			}
		}
	}
	slices.Sort(files)
	return files, nil
}

// TreeHash returns the hash SetTreeHash set for path at rev, or the SHA-256 blob hash of the
// contents SetFile gave path at rev or at an earlier commit.
func (f *Fake) TreeHash(rev, path string) (string, error) {
	if err := f.fail("TreeHash"); err != nil {
		return "", err
	}
	idx, err := f.resolve(rev)
	if err != nil {
		return "", err
	}
	hash, ok := f.trees[f.commits[idx].SHA+"\x00"+rootDir(path)]
	if ok {
		return hash, nil
	}
	data, err := f.ShowFile(rev, path)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sha256.Sum256(fmt.Appendf(nil, "blob %d\x00%s", len(data), data))), nil
}

// IsShallow reports the flag SetShallow set.
func (f *Fake) IsShallow() (bool, error) {
	if err := f.fail("IsShallow"); err != nil {
		return false, err
	}
	return f.shallow, nil
}

// CreateAnnotatedTag adds the tag and records it. A tag that exists is an error.
func (f *Fake) CreateAnnotatedTag(name, rev, message string) error {
	if err := f.fail("CreateAnnotatedTag"); err != nil {
		return err
	}
	idx, err := f.resolve(rev)
	if err != nil {
		return err
	}
	if _, ok := f.tags[name]; ok {
		return fmt.Errorf("tag %q already exists", name)
	}
	sha := f.commits[idx].SHA
	f.tags[name] = sha
	f.CreatedTags = append(f.CreatedTags, CreatedTag{Name: name, Commit: sha, Message: message})
	return nil
}

// DeleteTag removes the tag and records it. A tag that does not exist is an error.
func (f *Fake) DeleteTag(name string) error {
	if err := f.fail("DeleteTag"); err != nil {
		return err
	}
	if _, ok := f.tags[name]; !ok {
		return fmt.Errorf("tag %q does not exist", name)
	}
	delete(f.tags, name)
	f.DeletedTags = append(f.DeletedTags, name)
	return nil
}

// PushTags records the push. An empty list or a tag that does not exist is an error.
func (f *Fake) PushTags(remote string, tags []string) error {
	if err := f.fail("PushTags"); err != nil {
		return err
	}
	if len(tags) == 0 {
		return errors.New("no tags to push")
	}
	for _, t := range tags {
		if _, ok := f.tags[t]; !ok {
			return fmt.Errorf("tag %q does not exist", t)
		}
	}
	f.PushedTags = append(f.PushedTags, PushedTags{Remote: remote, Tags: slices.Clone(tags)})
	return nil
}

// MoveAnnotatedTag points the tag at rev, creating it when it does not exist, and records
// it.
func (f *Fake) MoveAnnotatedTag(name, rev, message string) error {
	if err := f.fail("MoveAnnotatedTag"); err != nil {
		return err
	}
	idx, err := f.resolve(rev)
	if err != nil {
		return err
	}
	sha := f.commits[idx].SHA
	f.tags[name] = sha
	f.MovedTags = append(f.MovedTags, CreatedTag{Name: name, Commit: sha, Message: message})
	return nil
}

// ForcePushTag records the push of the one tag. A tag that does not exist is an error.
func (f *Fake) ForcePushTag(remote, name string) error {
	if err := f.fail("ForcePushTag"); err != nil {
		return err
	}
	if _, ok := f.tags[name]; !ok {
		return fmt.Errorf("tag %q does not exist", name)
	}
	f.ForcePushedTags = append(f.ForcePushedTags, PushedTags{Remote: remote, Tags: []string{name}})
	return nil
}

// CurrentBranch returns the checked-out branch.
func (f *Fake) CurrentBranch() (string, error) {
	if err := f.fail("CurrentBranch"); err != nil {
		return "", err
	}
	return f.current, nil
}

// CreateBranch creates the branch at rev, checks it out and records it. A branch that
// exists is an error.
func (f *Fake) CreateBranch(name, rev string) error {
	if err := f.fail("CreateBranch"); err != nil {
		return err
	}
	idx, err := f.resolve(rev)
	if err != nil {
		return err
	}
	if _, ok := f.branches[name]; ok {
		return fmt.Errorf("branch %q already exists", name)
	}
	sha := f.commits[idx].SHA
	f.branches[name] = sha
	f.current = name
	f.CreatedBranches = append(f.CreatedBranches, CreatedBranch{Name: name, Commit: sha})
	return nil
}

// ResetBranch points the branch at rev, creating it when it does not exist, checks it out
// and records it.
func (f *Fake) ResetBranch(name, rev string) error {
	if err := f.fail("ResetBranch"); err != nil {
		return err
	}
	idx, err := f.resolve(rev)
	if err != nil {
		return err
	}
	sha := f.commits[idx].SHA
	f.branches[name] = sha
	f.current = name
	f.ResetBranches = append(f.ResetBranches, CreatedBranch{Name: name, Commit: sha})
	return nil
}

// Switch checks out the branch and records it. A branch that does not exist is an error.
func (f *Fake) Switch(name string) error {
	if err := f.fail("Switch"); err != nil {
		return err
	}
	if _, ok := f.branches[name]; !ok {
		return fmt.Errorf("branch %q does not exist", name)
	}
	f.current = name
	f.Switches = append(f.Switches, name)
	return nil
}

// DefaultBranch returns the branch SetDefaultBranch set, whatever the remote.
func (f *Fake) DefaultBranch(remote string) (string, error) {
	if err := f.fail("DefaultBranch"); err != nil {
		return "", err
	}
	if f.defaultBranch == "" {
		return "", fmt.Errorf("remote %q has no recorded HEAD", remote)
	}
	return f.defaultBranch, nil
}

// Fetch records the fetch. The remote-tracking branches change only through SetBranch.
func (f *Fake) Fetch(remote string) error {
	if err := f.fail("Fetch"); err != nil {
		return err
	}
	f.Fetches = append(f.Fetches, remote)
	return nil
}

// IsAncestor compares positions in the linear history: ancestor is reachable from rev when
// it was added no later than rev.
func (f *Fake) IsAncestor(ancestor, rev string) (bool, error) {
	if err := f.fail("IsAncestor"); err != nil {
		return false, err
	}
	a, err := f.resolve(ancestor)
	if err != nil {
		return false, err
	}
	r, err := f.resolve(rev)
	if err != nil {
		return false, err
	}
	return a <= r, nil
}

// Commit appends a commit touching paths, splitting message into subject and body as
// git does, and records it. No paths is an error.
func (f *Fake) Commit(message string, paths []string) (string, error) {
	if err := f.fail("Commit"); err != nil {
		return "", err
	}
	if len(paths) == 0 {
		return "", errors.New("no paths to commit")
	}
	subject, body := splitMessage(message)
	sha := f.AddCommit(subject, body, paths...)
	f.MadeCommits = append(f.MadeCommits, MadeCommit{Message: message, Paths: slices.Clone(paths), SHA: sha})
	return sha, nil
}

// Restore records the restore. The Fake holds no working tree, so nothing else changes. No
// paths, or a revision that does not resolve, is an error.
func (f *Fake) Restore(rev string, paths []string) error {
	if err := f.fail("Restore"); err != nil {
		return err
	}
	if len(paths) == 0 {
		return errors.New("no paths to restore")
	}
	if _, err := f.resolve(rev); err != nil {
		return err
	}
	f.Restores = append(f.Restores, Restored{Rev: rev, Paths: slices.Clone(paths)})
	return nil
}

// splitMessage splits message as `git commit -m` stores it and `git log` prints it. git
// strips trailing whitespace from every line, drops blank lines at either end and runs of
// blank lines in between; %s then joins the lines of the first paragraph with spaces, and
// %b is everything after the blank line that ends that paragraph.
func splitMessage(message string) (subject, body string) {
	var kept []string
	for _, line := range strings.Split(message, "\n") {
		line = strings.TrimRight(line, " \t\r")
		if line == "" && (len(kept) == 0 || kept[len(kept)-1] == "") {
			continue
		}
		kept = append(kept, line)
	}
	text := strings.TrimSuffix(strings.Join(kept, "\n"), "\n")
	paragraph, body, _ := strings.Cut(text, "\n\n")
	return strings.ReplaceAll(paragraph, "\n", " "), body
}

// Push records the push. A branch that does not exist is an error.
func (f *Fake) Push(remote, branch string, force bool) error {
	if err := f.fail("Push"); err != nil {
		return err
	}
	if _, ok := f.branches[branch]; !ok {
		return fmt.Errorf("branch %q does not exist", branch)
	}
	f.PushedBranches = append(f.PushedBranches, PushedBranch{Remote: remote, Branch: branch, Force: force})
	return nil
}

// StatusClean reports the flag SetClean set.
func (f *Fake) StatusClean() (bool, error) {
	if err := f.fail("StatusClean"); err != nil {
		return false, err
	}
	return !f.dirty, nil
}
