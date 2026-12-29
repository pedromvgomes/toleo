package release

import (
	"errors"
	"fmt"
	"io/fs"

	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/forge"
	"github.com/pedromvgomes/toleo/internal/git"
	"github.com/pedromvgomes/toleo/internal/output"
)

// Remote is the remote the release branch is pushed to and the base branch is compared with.
const Remote = "origin"

// The steps of an [Error] that only [Open] fails at.
const (
	// StepBase is a base branch the release cannot be opened from: not checked out, behind
	// or ahead of its remote, or the release branch itself.
	StepBase = "base"
	// StepGitHub is a GitHub request that fails.
	StepGitHub = "github"
)

// OpenDeps are what [Open] reads and changes the repository and GitHub through.
type OpenDeps struct {
	// Deps are [Prepare]'s. Their Git also resets, commits and pushes the release branch.
	Deps
	// Changes returns the files the last call of Deps.Write wrote, which the release commit
	// holds.
	Changes func() []Change
	// Forge returns the forge client that finds, opens and updates the release pull request.
	// Open calls it once the working tree, the configuration and the base branch pass their
	// checks and before it changes any branch, so a client that cannot be made neither hides
	// what those checks report nor leaves a pushed release branch without a pull request.
	Forge func() (forge.Forge, error)
	// Effects performs every change Open makes to a branch, the remote or GitHub. Deps.Write
	// is expected to write through the same Effects.
	Effects output.Effects
}

// OpenOptions are the answers [Open] needs that the prompter does not ask for.
type OpenOptions struct {
	// Options are [Prepare]'s.
	Options
	// Base is the branch the release pull request merges into. Empty means the default
	// branch of [Remote].
	Base string
}

// Opened is the outcome of one [Open].
type Opened struct {
	// Result is the release [Prepare] decided.
	Result
	// Base is the branch the release pull request merges into, and Branch the release branch.
	Base, Branch string
	// Message is the message of the release commit. It is empty when nothing releases.
	Message string
	// PullRequest is the release pull request, nil when nothing releases. In a dry run it
	// has the title and body it would be given, and the number and URL only of an open pull
	// request it would update.
	PullRequest *PullRequest
}

// PullRequest is the release pull request as Open left it, or would leave it in a dry run.
type PullRequest struct {
	Number int
	URL    string
	Title  string
	Body   string
	// Created is true for a pull request Open opens, false for an open one it updates.
	Created bool
}

// Open prepares the release on the release branch and opens the release pull request, or
// updates the one already open from that branch.
//
// The working tree must be clean and on the base branch, and the base branch must match
// its remote-tracking branch once [Remote] is fetched. The release branch, release.branch
// in the configuration, is then reset to the base branch and checked out, and [Prepare]
// writes the release there. When anything releases, the written files are committed with
// the message of [CommitMessage], the branch is force-pushed, and the pull request is given
// that message's first line as its title and [PRBody] as its body. The base branch is
// checked out again before Open returns, whether or not it succeeds.
//
// The branch reset, the commit, the push and the GitHub writes are steps of
// deps.Effects, so a dry run fetches and reads but changes no branch, remote or pull
// request. Every error is an [*Error].
func Open(deps OpenDeps, opts OpenOptions) (_ Opened, err error) {
	g := deps.Git
	clean, err := g.StatusClean()
	if err != nil {
		return Opened{}, &Error{Step: StepGit, Err: err}
	}
	if !clean {
		return Opened{}, &Error{Step: StepDirty, Err: ErrDirty}
	}
	cfg, err := config.Load(deps.FS)
	if err != nil {
		return Opened{}, &Error{Step: StepConfig, Err: err}
	}
	base, err := checkBase(g, opts.Base)
	if err != nil {
		return Opened{}, err
	}
	out := Opened{Base: base, Branch: cfg.Release.Branch}
	if out.Branch == base {
		return Opened{}, &Error{Step: StepBase, Err: fmt.Errorf(
			"the release branch %s is the base branch: pass another --base or set release.branch", base)}
	}
	gh, err := deps.Forge()
	if err != nil {
		return Opened{}, &Error{Step: StepGitHub, Err: err}
	}

	if err := checkWorkspace(deps.FS, cfg, opts.Force); err != nil {
		return Opened{}, err
	}

	switched := false
	err = deps.Effects.Do("reset branch "+out.Branch+" to "+base, func() error {
		if err := g.ResetBranch(out.Branch, base); err != nil {
			return err
		}
		switched = true
		return nil
	})
	if err != nil {
		return Opened{}, &Error{Step: StepGit, Err: err}
	}
	defer func() {
		if !switched {
			return
		}
		if serr := g.Switch(base); serr != nil {
			err = errors.Join(err, &Error{Step: StepGit, Err: serr})
		}
	}()

	if out.Result, err = Prepare(deps.Deps, opts.Options); err != nil {
		return Opened{}, err
	}
	if len(out.Releases) == 0 {
		return out, nil
	}
	if err := commitAndPush(deps, &out); err != nil {
		return Opened{}, err
	}
	if out.PullRequest, err = openPR(gh, deps.Effects, out); err != nil {
		return Opened{}, err
	}
	return out, nil
}

// checkWorkspace fails with a [StepWorkspace] error when the workspace the base branch holds
// cannot be loaded or released, and with a [StepForce] error when force names a directory that
// is not one of its modules. [Open] calls it before the release branch is reset, so a release
// that cannot be prepared leaves the branch where it was.
func checkWorkspace(fsys fs.FS, cfg config.Config, force []string) error {
	ws, err := loadWorkspace(fsys, cfg)
	if err != nil {
		return err
	}
	_, err = checkForce(ws, force)
	return err
}

// checkBase returns the base branch, base or the default branch of [Remote] when base is
// empty, once it is checked out and matches its remote-tracking branch.
func checkBase(g git.Git, base string) (string, error) {
	if base == "" {
		b, err := defaultBranch(g, "pass --base, or ")
		if err != nil {
			return "", err
		}
		base = b
	}
	current, err := g.CurrentBranch()
	if err != nil {
		return "", &Error{Step: StepGit, Err: err}
	}
	if current != base {
		return "", &Error{Step: StepBase, Err: fmt.Errorf(
			"%s is checked out: switch to the base branch %s, or pass --base %s", current, base, current)}
	}
	if err := g.Fetch(Remote); err != nil {
		return "", &Error{Step: StepGit, Err: err}
	}
	upstream := Remote + "/" + base
	upToDate, err := g.IsAncestor(upstream, "HEAD")
	if err != nil {
		return "", &Error{Step: StepGit, Err: err}
	}
	if !upToDate {
		return "", &Error{Step: StepBase, Err: fmt.Errorf("%s is behind %s: pull before releasing", base, upstream)}
	}
	pushed, err := g.IsAncestor("HEAD", upstream)
	if err != nil {
		return "", &Error{Step: StepGit, Err: err}
	}
	if !pushed {
		return "", &Error{Step: StepBase, Err: fmt.Errorf(
			"%s has commits %s does not: push them before releasing", base, upstream)}
	}
	return base, nil
}

// defaultBranch returns the default branch of [Remote]. The error for an unknown one puts
// advice before the git command that records it.
func defaultBranch(g git.Git, advice string) (string, error) {
	b, err := g.DefaultBranch(Remote)
	if err != nil {
		return "", &Error{Step: StepBase, Err: fmt.Errorf(
			"the default branch of %s is unknown: %srun `git remote set-head %s --auto`: %w", Remote, advice, Remote, err)}
	}
	return b, nil
}

// checkBetaBase refuses a beta release from a base other than the default branch of [Remote].
// An empty base is the default branch. With inPlace, the release is written on the checked-out
// branch, which has to be the default branch too.
func checkBetaBase(g git.Git, base string, inPlace bool) error {
	def, err := defaultBranch(g, "")
	if err != nil {
		return err
	}
	if base != "" && base != def {
		return &Error{Step: CodeUsage, Err: fmt.Errorf("--beta releases from the default branch %s only, not from --base %s", def, base)}
	}
	if !inPlace {
		return nil
	}
	current, err := g.CurrentBranch()
	if err != nil {
		return &Error{Step: StepGit, Err: err}
	}
	if current != def {
		return &Error{Step: CodeUsage, Err: fmt.Errorf("--beta releases from the default branch %s only, but %s is checked out", def, current)}
	}
	return nil
}

// commitAndPush commits the written files on the release branch and force-pushes it.
func commitAndPush(deps OpenDeps, out *Opened) error {
	subject, message := CommitMessage(out.Releases)
	out.Message = message
	changes := deps.Changes()
	paths := make([]string, len(changes))
	for i, c := range changes {
		paths[i] = c.File
	}
	err := deps.Effects.Do(fmt.Sprintf("commit %q on %s", subject, out.Branch), func() error {
		_, err := deps.Git.Commit(message, paths)
		return err
	})
	if err == nil {
		err = deps.Effects.Do("force-push "+out.Branch+" to "+Remote, func() error {
			return deps.Git.Push(Remote, out.Branch, true)
		})
	}
	if err != nil {
		return &Error{Step: StepGit, Err: err}
	}
	return nil
}

// openPR updates the open pull request from the release branch into the base branch, or
// opens one when there is none.
func openPR(gh forge.Forge, fx output.Effects, out Opened) (*PullRequest, error) {
	title, _ := CommitMessage(out.Releases)
	pr := &PullRequest{Title: title, Body: PRBody(out.Result)}
	found, err := gh.FindOpenPR(out.Branch, out.Base)
	if err != nil {
		return nil, &Error{Step: StepGitHub, Err: err}
	}
	var got *forge.PR
	if found != nil {
		pr.Number, pr.URL = found.Number, found.URL
		err = fx.Do(fmt.Sprintf("update pull request #%d", found.Number), func() (e error) {
			got, e = gh.UpdatePR(found.Number, pr.Title, pr.Body)
			return e
		})
	} else {
		pr.Created = true
		err = fx.Do("open a pull request from "+out.Branch+" into "+out.Base, func() (e error) {
			got, e = gh.CreatePR(out.Branch, out.Base, pr.Title, pr.Body)
			return e
		})
	}
	if err != nil {
		return nil, &Error{Step: StepGitHub, Err: err}
	}
	if got != nil {
		pr.Number, pr.URL = got.Number, got.URL
	}
	return pr, nil
}
