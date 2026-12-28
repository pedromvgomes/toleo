package git

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
)

// Runner runs git with args in the repository at dir and returns its standard output.
// A failing run returns an error that carries git's standard error.
type Runner func(dir string, args ...string) ([]byte, error)

// RunGit is the Runner that executes the git binary found on PATH as `git -C dir args...`.
// git runs in the C locale (LC_ALL=C), so its diagnostics are in English whatever the
// user's locale is and callers can match them.
func RunGit(dir string, args ...string) ([]byte, error) {
	// The binary is the constant "git", started without a shell, and every argument is assembled by Exec from values toleo supplies, never from external input.
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...) // #nosec G204 -- constant binary, no shell, trusted arguments
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if msg := strings.TrimSpace(stderr.String()); msg != "" {
			return nil, fmt.Errorf("%w: %s", err, msg)
		}
		return nil, err
	}
	return stdout.Bytes(), nil
}

// Exec implements Git by running the git binary against the repository at its root.
type Exec struct {
	root string
	run  Runner
}

var _ Git = (*Exec)(nil)

// New returns an Exec for the repository at root that runs the git binary.
func New(root string) *Exec {
	return NewWithRunner(root, RunGit)
}

// NewWithRunner returns an Exec for the repository at root that runs git through run.
func NewWithRunner(root string, run Runner) *Exec {
	return &Exec{root: root, run: run}
}

// git runs one git command and names its arguments in any failure.
func (g *Exec) git(args ...string) ([]byte, error) {
	out, err := g.run(g.root, args...)
	if err != nil {
		return nil, fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	return out, nil
}

// graftDecoration makes %D print only the "grafted" marker git puts on the boundary
// commits of a shallow clone. A history query that reaches one of them has walked off
// the end of the history the clone holds.
var graftDecoration = []string{"--decorate-refs-exclude=refs/*", "--decorate-refs-exclude=HEAD"}

func isGrafted(decoration string) bool {
	for _, d := range strings.Split(decoration, ", ") {
		if d == "grafted" {
			return true
		}
	}
	return false
}

// shallowOr returns a *ShallowError for rev when the repository is shallow, since a
// history query that finds nothing there may have stopped at the clone's boundary, and
// err otherwise.
func (g *Exec) shallowOr(rev string, err error) error {
	if shallow, serr := g.IsShallow(); serr == nil && shallow {
		return &ShallowError{Rev: rev}
	}
	return err
}

// missingOr explains a history query git refused. In a shallow clone a rev that does not
// resolve to a commit most likely lies beyond the clone's boundary, so the failure is a
// *ShallowError naming it. When rev resolves, or the repository is complete, the failure
// has another cause and err stands.
func (g *Exec) missingOr(rev string, err error) error {
	if shallow, serr := g.IsShallow(); serr != nil || !shallow || g.resolves(rev) {
		return err
	}
	return &ShallowError{Rev: rev}
}

// resolves reports whether rev names a commit the repository holds.
func (g *Exec) resolves(rev string) bool {
	_, err := g.git("rev-parse", "--verify", "--quiet", rev+"^{commit}")
	return err == nil
}

func isSHA(s string) bool {
	if len(s) != 40 && len(s) != 64 {
		return false
	}
	for _, c := range s {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// Tags lists the tags matching "<prefix>v*" through git's glob, then keeps only the names
// whose remainder after "<prefix>v" holds no slash: git's glob lets "*" cross "/", so
// "v*" alone would also match "vx/y".
func (g *Exec) Tags(prefix string) ([]Tag, error) {
	out, err := g.git("tag", "--list", prefix+"v*",
		"--format=%(refname)%00%(objecttype)%00%(objectname)%00%(*objecttype)%00%(*objectname)")
	if err != nil {
		return nil, err
	}
	var tags []Tag
	for _, line := range strings.Split(string(out), "\n") {
		if line == "" {
			continue
		}
		f := strings.Split(line, "\x00")
		if len(f) != 5 || !strings.HasPrefix(f[0], "refs/tags/") {
			return nil, fmt.Errorf("git tag --list: unparsable line %q", line)
		}
		name := strings.TrimPrefix(f[0], "refs/tags/")
		rest, ok := strings.CutPrefix(name, prefix+"v")
		if !ok || strings.Contains(rest, "/") {
			continue
		}
		kind, commit := f[1], f[2]
		if kind == "tag" {
			kind, commit = f[3], f[4]
		}
		if kind != "commit" {
			return nil, fmt.Errorf("tag %s points to a %s, not a commit", name, kind)
		}
		tags = append(tags, Tag{Name: name, Commit: commit})
	}
	return tags, nil
}

// Log returns the commits newest first. Each record is "\x01<sha>\x00<decoration>\x00
// <subject>\x00<body>\x00" followed by NUL-terminated file names, so subjects, bodies and
// paths may hold any character but NUL, which git allows in none of them. paths selects
// commits but not their files: --full-diff lists every file a selected commit touched.
//
// A failure is a *ShallowError only when until resolves and since does not, in a shallow
// clone: until is the end the clone checked out, so an until that does not resolve is a
// bad revision, whatever the clone's depth.
func (g *Exec) Log(since, until string, paths []string) ([]Commit, error) {
	rev, rng := until, until
	if since != "" {
		rev, rng = since, since+".."+until
	}
	args := append([]string{"log", "--format=%x01%H%x00%D%x00%s%x00%b",
		"--name-only", "--full-diff", "-z", "--no-renames", "--no-show-signature"}, graftDecoration...)
	args = append(append(args, rng, "--"), paths...)
	out, err := g.git(args...)
	if err != nil {
		if since != "" && g.resolves(until) {
			return nil, g.missingOr(since, err)
		}
		return nil, err
	}
	commits, grafted, err := parseLog(string(out))
	if err != nil {
		return nil, err
	}
	if grafted {
		return nil, &ShallowError{Rev: rev}
	}
	return commits, nil
}

func isMarker(tok string) bool {
	return strings.HasPrefix(tok, "\x01") && isSHA(tok[1:])
}

// parseLog parses Log's output and reports whether any commit is a shallow boundary.
func parseLog(out string) ([]Commit, bool, error) {
	if out == "" {
		return nil, false, nil
	}
	toks := strings.Split(out, "\x00")
	var commits []Commit
	grafted := false
	for i := 0; i < len(toks); {
		if !isMarker(toks[i]) || i+3 >= len(toks) {
			return nil, false, fmt.Errorf("git log: unparsable output at %q", toks[i])
		}
		c := Commit{
			SHA:     toks[i][1:],
			Subject: toks[i+2],
			Body:    strings.TrimRight(toks[i+3], "\n"),
		}
		grafted = grafted || isGrafted(toks[i+1])
		// git separates a commit's header from its file list with a newline.
		first := true
		for i += 4; i < len(toks) && !isMarker(toks[i]); i++ {
			f := toks[i]
			if first {
				f = strings.TrimPrefix(f, "\n")
				first = false
			}
			if f != "" {
				c.Files = append(c.Files, f)
			}
		}
		commits = append(commits, c)
	}
	return commits, grafted, nil
}

// headLines runs a git log whose format is "%H%x00%D" and returns each commit's SHA and
// whether it is a shallow boundary.
func (g *Exec) headLines(args ...string) ([]string, bool, error) {
	out, err := g.git(args...)
	if err != nil {
		return nil, false, err
	}
	var shas []string
	grafted := false
	for _, line := range strings.Split(strings.TrimRight(string(out), "\n"), "\n") {
		if line == "" {
			continue
		}
		sha, decoration, ok := strings.Cut(line, "\x00")
		if !ok || !isSHA(sha) {
			return nil, false, fmt.Errorf("git log: unparsable line %q", line)
		}
		shas = append(shas, sha)
		grafted = grafted || isGrafted(decoration)
	}
	return shas, grafted, nil
}

// FirstCommitAdding walks the history of HEAD. In a shallow clone the boundary commit
// adds every file it holds, so an answer that lands on it is a *ShallowError. A failing
// git is never one: HEAD is the commit the clone checked out, so the clone always holds it.
func (g *Exec) FirstCommitAdding(path string) (string, error) {
	args := append([]string{"log", "--diff-filter=A", "--no-renames", "--format=%H%x00%D"},
		graftDecoration...)
	shas, grafted, err := g.headLines(append(args, "HEAD", "--", path)...)
	if err != nil {
		return "", err
	}
	if grafted {
		return "", &ShallowError{Rev: "HEAD"}
	}
	if len(shas) == 0 {
		return "", g.shallowOr("HEAD", fmt.Errorf("no commit adds %s", path))
	}
	return shas[len(shas)-1], nil
}

// LastCommitTouching returns a *ShallowError when the answer is a shallow boundary
// commit, whose diff against nothing touches every file it holds. A failing git is a
// *ShallowError only when rev does not resolve in a shallow clone.
func (g *Exec) LastCommitTouching(path, rev string) (string, error) {
	args := append([]string{"log", "-1", "--format=%H%x00%D"}, graftDecoration...)
	shas, grafted, err := g.headLines(append(args, rev, "--", path)...)
	if err != nil {
		return "", g.missingOr(rev, err)
	}
	if grafted {
		return "", &ShallowError{Rev: rev}
	}
	if len(shas) == 0 {
		return "", g.shallowOr(rev, fmt.Errorf("no commit reachable from %s touches %s", rev, path))
	}
	return shas[0], nil
}

// ResolveRev peels rev to a commit, so a tag resolves to the commit it points to. A failure
// is a *ShallowError only when rev does not resolve in a shallow clone.
func (g *Exec) ResolveRev(rev string) (string, error) {
	out, err := g.git("rev-parse", "--verify", rev+"^{commit}")
	if err != nil {
		return "", g.missingOr(rev, err)
	}
	return strings.TrimSpace(string(out)), nil
}

// ShowFile reads the blob itself, so no textconv or filter rewrites its contents.
func (g *Exec) ShowFile(rev, path string) ([]byte, error) {
	return g.git("cat-file", "blob", rev+":"+path)
}

// ListTree lists the blobs under dir, and the whole tree for the root. Names come NUL
// separated, so no path is quoted.
func (g *Exec) ListTree(rev, dir string) ([]string, error) {
	args := []string{"ls-tree", "-r", "--name-only", "-z", rev}
	if dir != "" && dir != "." {
		args = append(args, "--", dir)
	}
	out, err := g.git(args...)
	if err != nil {
		return nil, err
	}
	files := []string{}
	for _, name := range strings.Split(string(out), "\x00") {
		if name != "" {
			files = append(files, name)
		}
	}
	return files, nil
}

// TreeHash treats an empty path or "." as the repository root.
func (g *Exec) TreeHash(rev, path string) (string, error) {
	if path == "." {
		path = ""
	}
	out, err := g.git("rev-parse", "--verify", rev+":"+path)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// IsShallow asks git rather than looking for the shallow file, so it holds for worktrees
// and any GIT_DIR layout.
func (g *Exec) IsShallow() (bool, error) {
	out, err := g.git("rev-parse", "--is-shallow-repository")
	if err != nil {
		return false, err
	}
	switch s := strings.TrimSpace(string(out)); s {
	case "true":
		return true, nil
	case "false":
		return false, nil
	default:
		return false, fmt.Errorf("git rev-parse --is-shallow-repository: unexpected output %q", s)
	}
}

// CreateAnnotatedTag creates the tag with `git tag -a`, signing it only when the
// repository's configuration asks git to.
func (g *Exec) CreateAnnotatedTag(name, rev, message string) error {
	_, err := g.git("tag", "-a", "-m", message, name, rev)
	return err
}

// DeleteTag deletes the tag with `git tag -d`. The remote is left untouched.
func (g *Exec) DeleteTag(name string) error {
	_, err := g.git("tag", "-d", name)
	return err
}

// PushTags pushes every tag in one `git push --atomic`, so the remote applies all of
// them or none.
func (g *Exec) PushTags(remote string, tags []string) error {
	if len(tags) == 0 {
		return errors.New("no tags to push")
	}
	args := []string{"push", "--atomic", remote}
	for _, t := range tags {
		args = append(args, "refs/tags/"+t+":refs/tags/"+t)
	}
	_, err := g.git(args...)
	return err
}

// MoveAnnotatedTag replaces the tag with `git tag -a -f`, signing it only when the
// repository's configuration asks for it.
func (g *Exec) MoveAnnotatedTag(name, rev, message string) error {
	_, err := g.git("tag", "-a", "-f", "-m", message, name, rev)
	return err
}

// ForcePushTag runs `git push --force` with the single refspec of the tag, so no ref but
// that tag is overwritten.
func (g *Exec) ForcePushTag(remote, name string) error {
	_, err := g.git("push", "--force", remote, "refs/tags/"+name)
	return err
}

// CurrentBranch fails on a detached HEAD, where no branch is checked out.
func (g *Exec) CurrentBranch() (string, error) {
	out, err := g.git("symbolic-ref", "--short", "HEAD")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// CreateBranch uses `git switch -c`, which never mistakes rev for a path.
func (g *Exec) CreateBranch(name, rev string) error {
	_, err := g.git("switch", "-c", name, rev)
	return err
}

// ResetBranch uses `git switch -C`, which discards the branch's own commits.
func (g *Exec) ResetBranch(name, rev string) error {
	_, err := g.git("switch", "-C", name, rev)
	return err
}

// Switch uses `git switch --no-guess`, so a name only a remote has is an error rather than
// a new tracking branch.
func (g *Exec) Switch(name string) error {
	_, err := g.git("switch", "--no-guess", name)
	return err
}

// DefaultBranch reads refs/remotes/<remote>/HEAD, which a fetch never sets: a repository
// that was not cloned has it only after `git remote set-head <remote> --auto`.
func (g *Exec) DefaultBranch(remote string) (string, error) {
	prefix := "refs/remotes/" + remote + "/"
	out, err := g.git("symbolic-ref", "--quiet", prefix+"HEAD")
	if err != nil {
		return "", err
	}
	return strings.TrimPrefix(strings.TrimSpace(string(out)), prefix), nil
}

// Fetch runs `git fetch --prune`.
func (g *Exec) Fetch(remote string) error {
	_, err := g.git("fetch", "--quiet", "--prune", remote)
	return err
}

// IsAncestor counts the commits of ancestor that rev does not reach: none means rev
// reaches ancestor.
func (g *Exec) IsAncestor(ancestor, rev string) (bool, error) {
	out, err := g.git("rev-list", "--count", rev+".."+ancestor, "--")
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(string(out)) == "0", nil
}

// Commit stages paths, including deletions, and commits only those paths: anything
// else already staged stays staged and out of the commit.
func (g *Exec) Commit(message string, paths []string) (string, error) {
	if len(paths) == 0 {
		return "", errors.New("no paths to commit")
	}
	if _, err := g.git(append([]string{"add", "--all", "--"}, paths...)...); err != nil {
		return "", err
	}
	if _, err := g.git(append([]string{"commit", "-m", message, "--"}, paths...)...); err != nil {
		return "", err
	}
	out, err := g.git("rev-parse", "HEAD")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// Restore uses `git checkout <rev> --`, which resets the index and the working tree and
// leaves HEAD where it is.
func (g *Exec) Restore(rev string, paths []string) error {
	if len(paths) == 0 {
		return errors.New("no paths to restore")
	}
	_, err := g.git(append([]string{"checkout", rev, "--"}, paths...)...)
	return err
}

// Push forces with --force-with-lease, which refuses to overwrite a remote branch that
// has moved away from this repository's remote-tracking ref for it, and refuses when
// there is no such ref to compare with.
func (g *Exec) Push(remote, branch string, force bool) error {
	args := []string{"push"}
	if force {
		args = append(args, "--force-with-lease")
	}
	ref := "refs/heads/" + branch
	_, err := g.git(append(args, remote, ref+":"+ref)...)
	return err
}

// StatusClean counts untracked files as changes.
func (g *Exec) StatusClean() (bool, error) {
	out, err := g.git("status", "--porcelain")
	if err != nil {
		return false, err
	}
	return len(bytes.TrimSpace(out)) == 0, nil
}
