package publish

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/mod/modfile"

	"github.com/pedromvgomes/toleo/internal/forge"
	"github.com/pedromvgomes/toleo/internal/git"
	"github.com/pedromvgomes/toleo/internal/modrewrite"
	"github.com/pedromvgomes/toleo/internal/output"
)

// CodeCleanup is a cleanup that cannot run on the working tree as it is, or a cleanup
// pull request that is left open unmerged: its diff is not exactly the expected removals,
// its head moved, or the forge refuses to squash-merge it.
const CodeCleanup = "cleanup"

// CleanupBranch is the branch the cleanup pull request proposes.
const CleanupBranch = "toleo/cleanup"

// CleanupTitle is the commit message of the cleanup commit and the title of its pull request.
const CleanupTitle = "chore(release): remove go.work replaces for released versions"

// workFile is the go.work at the repository root.
const workFile = "go.work"

// CleanupDeps are what [Cleanup] changes the repository through.
type CleanupDeps struct {
	// Git is the repository's git. The cleanup branch is created, committed and pushed in it.
	Git git.Git
	// Forge returns the client the pull request is opened and merged through. It is called
	// only when there is something to remove.
	Forge func() (forge.Forge, error)
	// Effects runs every change: the branch, the commit, the push, the pull request and the
	// merge. Under [output.DryRun] none of them happens.
	Effects output.Effects
	// Dir is the repository root, where go.work is written.
	Dir string
}

// CleanupOptions configure [Cleanup].
type CleanupOptions struct {
	// Base is the branch the cleanup pull request merges into. Its tip on [Remote] is
	// the commit the cleanup branch starts from.
	Base string
}

// Cleaned is what [Cleanup] did, or in a dry run would do.
type Cleaned struct {
	// Removed are the replaces removed from go.work, as `<module> <version> => <dir>`, in
	// file order. It is empty, never nil, when there were none.
	Removed []string
	// Branch is the branch pushed, empty when nothing was removed.
	Branch string
	// PullRequest is the pull request opened or updated, nil when nothing was removed. Its
	// number and URL are zero in a dry run that would open it.
	PullRequest *forge.PR
	// Merged is true once the pull request is merged.
	Merged bool
}

// Cleanup removes from the go.work that the tip of o.Base on [Remote] tracks the versioned
// replaces of every release of res whose tag exists, through a pull request it merges. A
// release whose tag is missing keeps its replace. An untracked go.work, or one with nothing
// to remove, changes nothing: no branch is pushed and no pull request is opened.
//
// Otherwise it resets [CleanupBranch] to the base, commits the edited go.work on it,
// force-pushes it, and updates the open pull request from it into o.Base or opens one, so a
// run that failed part way is finished by the next. It then checks that the pushed commit
// changes go.work alone and only by the expected removals, and squash-merges the pull
// request only while its head is that commit. The merge is the step a branch protection
// would otherwise review, so the check refuses any other change, and a refused check, a
// moved head or a forge that refuses to squash-merge leaves the pull request open and
// returns a [CodeCleanup] error. The working tree must be clean and a branch checked out, and
// that branch is checked out again after the run.
func Cleanup(d CleanupDeps, res Result, o CleanupOptions) (Cleaned, error) {
	out := Cleaned{Removed: []string{}}
	g := d.Git
	_, dry := d.Effects.(*output.DryRun)
	if err := g.Fetch(Remote); err != nil {
		return Cleaned{}, gitError(err)
	}
	base := Remote + "/" + o.Base
	baseSHA, err := g.ResolveRev(base)
	if err != nil {
		return Cleaned{}, gitError(err)
	}
	files, err := g.ListTree(baseSHA, ".")
	if err != nil {
		return Cleaned{}, gitError(err)
	}
	if !slices.Contains(files, workFile) {
		return out, nil
	}
	before, err := g.ShowFile(baseSHA, workFile)
	if err != nil {
		return Cleaned{}, gitError(err)
	}
	var drop []modrewrite.WorkReplace
	for _, r := range res.Releases {
		if r.Tagged {
			drop = append(drop, modrewrite.WorkReplace{Path: r.Module, Version: r.Version, Dir: r.Path})
		}
	}
	after, err := modrewrite.RemoveWorkReplaces(before, drop)
	if err != nil {
		return Cleaned{}, &output.Error{Code: CodeCleanup, Message: fmt.Sprintf("%s at %s: %v", workFile, base, err)}
	}
	if bytes.Equal(before, after) {
		return out, nil
	}
	out.Removed = removedReplaces(before, drop)

	clean, err := g.StatusClean()
	if err != nil {
		return Cleaned{}, gitError(err)
	}
	if !clean {
		return Cleaned{}, &output.Error{Code: CodeCleanup, Message: "the working tree has uncommitted changes: commit or discard them before cleaning up go.work"}
	}
	current, err := g.CurrentBranch()
	if err != nil {
		return Cleaned{}, &output.Error{Code: CodeCleanup, Message: fmt.Sprintf("no branch is checked out (HEAD is detached): check out a branch before cleaning up go.work: %v", err)}
	}
	gh, err := d.Forge()
	if err != nil {
		return Cleaned{}, githubError(err)
	}

	cleaned, err := cleanupBranch(d, baseSHA, base, after, current)
	if err != nil {
		return Cleaned{}, err
	}
	out.Branch = CleanupBranch
	if out.PullRequest, err = cleanupPR(gh, d.Effects, o.Base, out.Removed); err != nil {
		return Cleaned{}, err
	}
	if !dry {
		if err := checkCleanup(g, baseSHA, cleaned, before, drop); err != nil {
			return Cleaned{}, refused(out.PullRequest, err)
		}
	}
	err = d.Effects.Do(fmt.Sprintf("squash-merge the pull request from %s into %s", CleanupBranch, o.Base), func() error {
		_, err := gh.MergePR(out.PullRequest.Number, cleaned, "squash")
		return err
	})
	switch {
	case errors.Is(err, forge.ErrHeadMoved):
		return Cleaned{}, refused(out.PullRequest, fmt.Errorf("its head is no longer the pushed commit %s", cleaned))
	case errors.Is(err, forge.ErrNotMergeable):
		return Cleaned{}, refused(out.PullRequest, errors.New("the forge refuses to squash-merge it"))
	case err != nil:
		return Cleaned{}, githubError(err)
	}
	out.Merged = !dry
	return out, nil
}

// cleanupBranch resets [CleanupBranch] to baseSHA, commits after as go.work on it, pushes it
// and checks out current again. It returns the commit pushed, empty in a dry run.
func cleanupBranch(d CleanupDeps, baseSHA, base string, after []byte, current string) (sha string, err error) {
	g := d.Git
	switched := false
	defer func() {
		if !switched {
			return
		}
		if serr := g.Switch(current); serr != nil {
			err = errors.Join(err, gitError(serr))
		}
	}()
	err = d.Effects.Do("reset branch "+CleanupBranch+" to "+base, func() error {
		if err := g.ResetBranch(CleanupBranch, baseSHA); err != nil {
			return err
		}
		switched = true
		return nil
	})
	if err == nil {
		err = d.Effects.Do(fmt.Sprintf("commit %q on %s", CleanupTitle, CleanupBranch), func() error {
			err := os.WriteFile(filepath.Join(d.Dir, workFile), after, 0o644)
			if err == nil {
				sha, err = g.Commit(CleanupTitle, []string{workFile})
			}
			if err != nil {
				// A failed write or commit may leave go.work truncated or staged and edited,
				// which the switch back would carry onto the user's branch.
				err = errors.Join(err, g.Restore(baseSHA, []string{workFile}))
			}
			return err
		})
	}
	if err == nil {
		err = d.Effects.Do("force-push "+CleanupBranch+" to "+Remote, func() error {
			return g.Push(Remote, CleanupBranch, true)
		})
	}
	if err != nil {
		return "", gitError(err)
	}
	return sha, nil
}

// cleanupPR updates the open pull request from [CleanupBranch] into base, or opens one when
// there is none, so the branch never has two.
func cleanupPR(gh forge.Forge, fx output.Effects, base string, removed []string) (*forge.PR, error) {
	var b strings.Builder
	fmt.Fprintf(&b, "Removes the go.work replaces of the versions whose tags exist:\n\n")
	for _, r := range removed {
		fmt.Fprintf(&b, "- `%s`\n", r)
	}
	body := b.String()
	found, err := gh.FindOpenPR(CleanupBranch, base)
	if err != nil {
		return nil, githubError(err)
	}
	pr := &forge.PR{Title: CleanupTitle, Body: body, Head: CleanupBranch, Base: base}
	var got *forge.PR
	if found != nil {
		pr.Number, pr.URL = found.Number, found.URL
		err = fx.Do(fmt.Sprintf("update pull request #%d", found.Number), func() (e error) {
			got, e = gh.UpdatePR(found.Number, CleanupTitle, body)
			return e
		})
	} else {
		err = fx.Do("open a pull request from "+CleanupBranch+" into "+base, func() (e error) {
			got, e = gh.CreatePR(CleanupBranch, base, CleanupTitle, body)
			return e
		})
	}
	if err != nil {
		return nil, githubError(err)
	}
	if got != nil {
		pr = got
	}
	return pr, nil
}

// refused is the error of a cleanup pull request left open unmerged because of why.
func refused(pr *forge.PR, why error) error {
	return &output.Error{Code: CodeCleanup, Message: fmt.Sprintf(
		"pull request #%d (%s) is left open unmerged: %v", pr.Number, pr.URL, why)}
}

// checkCleanup checks that sha is one commit on baseSHA that changes go.work alone, to the
// content removing drop from before gives, and that its non-blank lines differ from
// before's only by removed replaces of drop and the delimiters of an emptied block. Lines
// are compared with their whitespace normalised, since reformatting go.work collapses the
// aligned columns of the lines it keeps, and blank lines are not judged: removing a replace
// from a block leaves one in its place.
func checkCleanup(g git.Git, baseSHA, sha string, before []byte, drop []modrewrite.WorkReplace) error {
	commits, err := g.Log(baseSHA, sha, nil)
	if err != nil {
		return err
	}
	if len(commits) != 1 || !slices.Equal(commits[0].Files, []string{workFile}) {
		var files []string
		for _, c := range commits {
			files = append(files, c.Files...)
		}
		return fmt.Errorf("the pushed commits change %s, not %s alone", strings.Join(files, ", "), workFile)
	}
	pushed, err := g.ShowFile(sha, workFile)
	if err != nil {
		return err
	}
	kept := nonBlank(pushed)
	for _, line := range nonBlank(before) {
		if len(kept) > 0 && kept[0] == line {
			kept = kept[1:]
			continue
		}
		if line != "replace (" && line != ")" && !dropped(line, drop) {
			return fmt.Errorf("the pushed %s removes %q, which is not a replace of a released version", workFile, line)
		}
	}
	if len(kept) > 0 {
		return fmt.Errorf("the pushed %s adds %q", workFile, kept[0])
	}
	// before parsed when the edit was computed, so removing drop again cannot fail.
	want, _ := modrewrite.RemoveWorkReplaces(before, drop)
	if !bytes.Equal(pushed, want) {
		return fmt.Errorf("the pushed %s is not the expected removal", workFile)
	}
	return nil
}

// nonBlank returns the lines of data that are not blank, each with its runs of whitespace
// collapsed to one space and its surrounding space trimmed.
func nonBlank(data []byte) []string {
	var out []string
	for _, line := range strings.Split(string(data), "\n") {
		if line = strings.Join(strings.Fields(line), " "); line != "" {
			out = append(out, line)
		}
	}
	return out
}

// dropped reports whether line, whitespace-normalised, is a replace [modrewrite.RemoveWorkReplaces]
// drops: of the path and version of one of drop, pointing at its target with no version. A
// trailing comment is ignored and a quoted target is compared unquoted, as the go.work parser reads them.
func dropped(line string, drop []modrewrite.WorkReplace) bool {
	line, _, _ = strings.Cut(line, "//")
	f := strings.Fields(strings.TrimPrefix(line, "replace "))
	if len(f) < 4 || f[2] != "=>" {
		return false
	}
	target := strings.Join(f[3:], " ")
	if u, err := strconv.Unquote(target); err == nil {
		target = u
	} else if len(f) != 4 {
		return false
	}
	return slices.ContainsFunc(drop, func(r modrewrite.WorkReplace) bool {
		return r.Path == f[0] && r.Version == f[1] && r.Target() == target
	})
}

// removedReplaces lists the replaces of work that [modrewrite.RemoveWorkReplaces] drops for drop,
// as `<module> <version> => <dir>`, in file order. work has already parsed.
func removedReplaces(work []byte, drop []modrewrite.WorkReplace) []string {
	f, _ := modfile.ParseWork(workFile, work, nil)
	out := []string{}
	for _, r := range f.Replace {
		if slices.ContainsFunc(drop, func(d modrewrite.WorkReplace) bool {
			return d.Path == r.Old.Path && d.Version == r.Old.Version && r.New.Version == "" && d.Target() == r.New.Path
		}) {
			out = append(out, strings.TrimSpace(fmt.Sprintf("%s %s => %s %s", r.Old.Path, r.Old.Version, r.New.Path, r.New.Version)))
		}
	}
	return out
}
