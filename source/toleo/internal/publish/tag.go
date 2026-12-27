package publish

import (
	"fmt"
	"path"
	"strings"

	"github.com/pedromvgomes/toleo/internal/forge"
	"github.com/pedromvgomes/toleo/internal/git"
	"github.com/pedromvgomes/toleo/internal/notes"
	"github.com/pedromvgomes/toleo/internal/output"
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
	// Forge returns the client the Releases are read and created through. It
	// is called only when the plan releases something.
	Forge func() (forge.Forge, error)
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
	// ReleaseURL is the URL of the GitHub Release created or published for the
	// tag. It is empty in a dry run, where no Release is created.
	ReleaseURL string
}

// Outcome is what [Publish], [Assets] or [Finalize] did, or in a dry run would
// do. Every list is empty, never nil, when it holds nothing.
type Outcome struct {
	// Released are the releases whose tags this run created, in level order.
	Released []Published
	// Swept are the releases whose tags existed without a GitHub Release and
	// got one this run, in level order: a published one from [Publish] and
	// [Finalize], a draft from [Assets].
	Swept []Published
	// Published are the releases whose draft GitHub Release this run
	// published, in level order.
	Published []Published
	// Drafts are the draft GitHub Releases [Assets] created or reused and the
	// files it attached to them, in level order.
	Drafts []Draft
	// Floated are the floating major tags this run moved to the release
	// commit, in level order.
	Floated []Floated
}

// newOutcome returns an Outcome whose every list is empty and not nil.
func newOutcome() Outcome {
	return Outcome{Released: []Published{}, Swept: []Published{}, Published: []Published{}, Drafts: []Draft{}, Floated: []Floated{}}
}

// Publish makes the repository agree with res, as [Determine] returned it.
// It creates an annotated tag for every pending release on the release
// commit, in level order, and pushes them all to [Remote] in one atomic push.
// It then makes the GitHub Release of every release of the plan published:
// it creates the Release of every tag that has none, the new tags' and the
// existing ones' alike, and publishes every draft one, so a draft is never
// duplicated. Finally it moves the floating major tag of every new release
// that has one.
//
// Every changelog section and every existing Release is looked up before the
// first change, so a missing section or an unreachable GitHub changes
// nothing. A tag that fails to be created or pushed has every tag this run
// created deleted again, so the next run finds them pending rather than
// treating tags origin lacks as released. A failure after the push leaves
// tags without published Releases, which the next run finds and sweeps.
// Every Release names the release commit as its target, so GitHub can never
// create its tag anywhere else. A floating tag that fails to move leaves the
// version tags and Releases in place.
func Publish(d PublishDeps, res Result, o PublishOptions) (Outcome, error) {
	out := newOutcome()
	if len(res.Releases) == 0 {
		return out, nil
	}
	gh, err := d.Forge()
	if err != nil {
		return Outcome{}, githubError(err)
	}
	st, err := Plan(func() (forge.Forge, error) { return gh, nil }, res)
	if err != nil {
		return Outcome{}, err
	}
	todo := st.targets(res)
	bodies, err := notesOf(d.Git, res.Commit, todo, st.found)
	if err != nil {
		return Outcome{}, err
	}

	if err := tag(d, res, o); err != nil {
		return Outcome{}, err
	}

	for _, r := range todo {
		p, err := finish(d, gh, res, r, st.found[r.Tag], bodies[r.Tag])
		if err != nil {
			return Outcome{}, err
		}
		switch {
		case st.found[r.Tag] != nil:
			out.Published = append(out.Published, p)
		case r.Tagged:
			out.Swept = append(out.Swept, p)
		default:
			out.Released = append(out.Released, p)
		}
	}

	out.Floated, err = floatTags(d, res, res.Pending(), o)
	if err != nil {
		return Outcome{}, err
	}
	return out, nil
}

// githubError gives a GitHub client that cannot be built its code.
func githubError(err error) error {
	return &output.Error{Code: CodeGitHub, Message: err.Error()}
}

// notesOf returns, per tag, the release notes of every release of rels whose
// GitHub Release is to be created: those found holds no Release for.
func notesOf(g git.Git, commit string, rels []Release, found map[string]*forge.Release) (map[string]string, error) {
	bodies := map[string]string{}
	for _, r := range rels {
		if found[r.Tag] != nil {
			continue
		}
		body, err := releaseNotes(g, commit, r)
		if err != nil {
			return nil, err
		}
		bodies[r.Tag] = body
	}
	return bodies, nil
}

// finish makes the GitHub Release of r published: it publishes rel, r's
// draft, or creates r's Release published with body as its notes when rel is
// nil. The tags are pushed by then, so a failure says that the next run
// finishes the job.
func finish(d PublishDeps, gh forge.Forge, res Result, r Release, rel *forge.Release, body string) (Published, error) {
	p := Published{Release: r}
	verb, desc := "create", fmt.Sprintf("create release %q for %s", releaseName(r, res), r.Tag)
	if rel != nil {
		verb, desc = "publish", "publish the draft release of "+r.Tag
	}
	err := d.Effects.Do(desc, func() error {
		var made *forge.Release
		var err error
		if rel != nil {
			made, err = gh.FinalizeRelease(*rel, forge.Marks{Latest: true})
		} else {
			made, err = gh.PublishRelease(r.Tag, res.Commit, releaseName(r, res), body, forge.Marks{Latest: true})
		}
		if err != nil {
			return err
		}
		p.ReleaseURL = made.URL
		return nil
	})
	if err != nil {
		return Published{}, &output.Error{Code: CodeGitHub, Message: fmt.Sprintf(
			"%s the release of %s: %v; %s", verb, r.Tag, err, rerun)}
	}
	return p, nil
}

// rerun ends the message of a GitHub failure after the tags are pushed.
const rerun = "the tags are pushed, and the next run finishes the releases still missing or unpublished"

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
