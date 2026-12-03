package publish

import (
	"errors"
	"fmt"
	"path"
	"strings"

	"github.com/vipengele/modyard/internal/git"
	"github.com/vipengele/modyard/internal/github"
	"github.com/vipengele/modyard/internal/notes"
	"github.com/vipengele/modyard/internal/output"
)

// The codes of the errors [Publish] returns beside those of [Determine].
const (
	// CodeNotes is a release whose changelog at the release commit cannot be
	// read or holds no section for its version.
	CodeNotes = "notes"
	// CodeGitHub is a GitHub client that cannot be built or a GitHub request
	// that fails.
	CodeGitHub = "github"
)

// Remote is the remote the tags are pushed to.
const Remote = "origin"

// PublishDeps are what [Publish] changes the repository through.
type PublishDeps struct {
	// Git is the repository's git. Tags are created in it and pushed from it.
	Git git.Git
	// GitHub returns the client the GitHub Releases are read and created
	// through. It is called only when the plan releases something.
	GitHub func() (github.Client, error)
	// Effects runs every change: the tags, the push, the GitHub Releases and
	// the floating tags.
	// Under [output.DryRun] none of them happens.
	Effects output.Effects
}

// PublishOptions configure [Publish].
type PublishOptions struct {
	// RunURL is the URL of the workflow run that publishes, appended to every
	// tag message when it is not empty.
	RunURL string
}

// Published is a release that [Publish] acted on.
type Published struct {
	Release
	// ReleaseURL is the URL of the GitHub Release created for the tag. It is
	// empty in a dry run, where no Release is created.
	ReleaseURL string
}

// Outcome is what [Publish] did, or in a dry run would do.
type Outcome struct {
	// Released are the releases whose tags this run created, in level order.
	// It is empty, never null, when none was.
	Released []Published
	// Swept are the releases whose tags existed without a GitHub Release and
	// got one this run, in level order. It is empty, never null, when none
	// did.
	Swept []Published
	// Floated are the floating major tags this run moved to the release
	// commit, in level order. It is empty, never null, when none moved.
	Floated []Floated
}

// Publish makes the repository agree with res, as [Determine] returned it.
// It creates an annotated tag for every pending release on the release
// commit, in level order, and pushes them all to [Remote] in one atomic push.
// It then creates the GitHub Release of every release of the plan whose tag
// has none, the new tags' and the existing ones' alike, and finally moves the
// floating major tag of every new release that has one.
//
// Every changelog section and every existing Release is looked up before the
// first change, so a missing section or an unreachable GitHub changes
// nothing. A tag that fails to be created or pushed has every tag this run
// created deleted again, so the next run finds them pending rather than
// treating tags origin lacks as released. A failure after the push leaves
// tags without Releases, which the next run finds and sweeps. Every Release
// names the release commit as its target, so GitHub can never create its tag
// anywhere else. A floating tag that fails to move leaves the version tags
// and Releases in place.
func Publish(d PublishDeps, res Result, o PublishOptions) (Outcome, error) {
	out := Outcome{Released: []Published{}, Swept: []Published{}, Floated: []Floated{}}
	if len(res.Releases) == 0 {
		return out, nil
	}
	gh, err := d.GitHub()
	if err != nil {
		return Outcome{}, &output.Error{Code: CodeGitHub, Message: err.Error()}
	}

	var todo []Release
	for _, r := range res.Releases {
		if !r.Tagged {
			todo = append(todo, r)
			continue
		}
		_, err := gh.GetReleaseByTag(r.Tag)
		if errors.Is(err, github.ErrNotFound) {
			todo = append(todo, r)
			continue
		}
		if err != nil {
			return Outcome{}, &output.Error{Code: CodeGitHub, Message: fmt.Sprintf("look up the release of %s: %v", r.Tag, err)}
		}
	}
	bodies := map[string]string{}
	for _, r := range todo {
		body, err := releaseNotes(d.Git, res.Commit, r)
		if err != nil {
			return Outcome{}, err
		}
		bodies[r.Tag] = body
	}

	if err := tag(d, res, o); err != nil {
		return Outcome{}, err
	}

	for _, r := range todo {
		p := Published{Release: r}
		name := releaseName(r, res)
		err := d.Effects.Do(fmt.Sprintf("create release %q for %s", name, r.Tag), func() error {
			rel, err := gh.CreateRelease(r.Tag, res.Commit, name, bodies[r.Tag], false)
			if err != nil {
				return err
			}
			p.ReleaseURL = rel.URL
			return nil
		})
		if err != nil {
			return Outcome{}, &output.Error{Code: CodeGitHub, Message: fmt.Sprintf(
				"create the release of %s: %v; the tags are pushed, and the next run creates the releases still missing", r.Tag, err)}
		}
		if r.Tagged {
			out.Swept = append(out.Swept, p)
		} else {
			out.Released = append(out.Released, p)
		}
	}

	out.Floated, err = floatTags(d, res, o)
	if err != nil {
		return Outcome{}, err
	}
	return out, nil
}

// tag creates the tag of every pending release of res on the release commit,
// in level order, and pushes them together in one atomic push. When a tag
// cannot be created or the push fails, it deletes the tags it created, since
// a local tag is what [Determine] takes for a release that is done.
func tag(d PublishDeps, res Result, o PublishOptions) error {
	pending := res.Pending()
	if len(pending) == 0 {
		return nil
	}
	var created []string
	names := make([]string, len(pending))
	for i, r := range pending {
		names[i] = r.Tag
		msg := releaseName(r, res)
		if o.RunURL != "" {
			msg += "\n\n" + o.RunURL
		}
		err := d.Effects.Do(fmt.Sprintf("tag %s at %s", r.Tag, res.Commit), func() error {
			if err := d.Git.CreateAnnotatedTag(r.Tag, res.Commit, msg); err != nil {
				return err
			}
			created = append(created, r.Tag)
			return nil
		})
		if err != nil {
			return untag(d.Git, created, err)
		}
	}
	err := d.Effects.Do(fmt.Sprintf("push %s to %s", strings.Join(names, ", "), Remote), func() error {
		return d.Git.PushTags(Remote, names)
	})
	if err != nil {
		return untag(d.Git, created, err)
	}
	return nil
}

// untag deletes the local tags created, which never reached [Remote], and
// returns cause as a git error. A tag that cannot be deleted is named in the
// error, because the next run would take it for a release that is done.
func untag(g git.Git, created []string, cause error) error {
	var left []string
	for _, t := range created {
		if err := g.DeleteTag(t); err != nil {
			left = append(left, fmt.Sprintf("%s (%v)", t, err))
		}
	}
	if len(left) == 0 {
		return gitError(cause)
	}
	return &output.Error{Code: CodeGit, Message: fmt.Sprintf(
		"%v; these local tags were not pushed and could not be deleted, so delete them before the next run: %s",
		cause, strings.Join(left, ", "))}
}

// releaseName is the title of the tag message and the GitHub Release of r:
// its directory and version, or the version alone for a module whose tags
// have no prefix.
func releaseName(r Release, res Result) string {
	if res.Workspace.Module(r.Path).Config.TagPrefix == "" {
		return r.Version
	}
	return r.Path + " " + r.Version
}

// releaseNotes returns the section of r's version in the module's
// CHANGELOG.md at commit, the release commit its tag points to.
func releaseNotes(g git.Git, commit string, r Release) (string, error) {
	name := path.Join(r.Path, "CHANGELOG.md")
	data, err := g.ShowFile(commit, name)
	if err != nil {
		return "", &output.Error{Code: CodeNotes, Message: fmt.Sprintf("read %s at %s: %v", name, commit, err)}
	}
	body, err := notes.Extract(data, r.Version)
	if err != nil {
		return "", &output.Error{Code: CodeNotes, Message: fmt.Sprintf("%s at %s: %v", name, commit, err)}
	}
	return body, nil
}
