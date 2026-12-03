package publish

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"mime"
	"path"
	"slices"
	"strings"

	"github.com/toleomoja/toleomoja/internal/github"
	"github.com/toleomoja/toleomoja/internal/output"
)

// CodeAssets is an asset directory [Assets] cannot attach: one that holds an
// entry that is not the directory of a pending or unfinished tag, a tag
// directory that holds anything but regular files, or a file that cannot be
// read.
const CodeAssets = "assets"

// Stages is what publishing a [Result] has left to do, as [Plan] found it.
type Stages struct {
	// Pending are the releases whose tag does not exist, in level order. It is
	// empty, never nil, when there are none.
	Pending []Release
	// Unfinished are the releases whose tag exists and whose GitHub Release is
	// a draft or missing, in level order. It is empty, never nil, when there
	// are none.
	Unfinished []Release
	// found is the draft Release of every unfinished tag that has one.
	found map[string]*github.Release
}

// Plan looks up the GitHub Release of every tagged release of res and
// returns what publishing res has left to do. It changes nothing. The client
// is built only when a release of res is tagged, so a plan whose every tag is
// pending never reaches GitHub. A token that cannot see drafts reads a draft
// as missing, which is unfinished all the same.
func Plan(client func() (github.Client, error), res Result) (Stages, error) {
	st := Stages{Pending: []Release{}, Unfinished: []Release{}, found: map[string]*github.Release{}}
	var tagged []Release
	for _, r := range res.Releases {
		if r.Tagged {
			tagged = append(tagged, r)
		} else {
			st.Pending = append(st.Pending, r)
		}
	}
	if len(tagged) == 0 {
		return st, nil
	}
	gh, err := client()
	if err != nil {
		return Stages{}, githubError(err)
	}
	for _, r := range tagged {
		rel, err := gh.FindRelease(r.Tag)
		switch {
		case errors.Is(err, github.ErrNotFound):
			st.Unfinished = append(st.Unfinished, r)
		case err != nil:
			return Stages{}, &output.Error{Code: CodeGitHub, Message: fmt.Sprintf("look up the release of %s: %v", r.Tag, err)}
		case rel.Draft:
			st.Unfinished = append(st.Unfinished, r)
			st.found[r.Tag] = rel
		}
	}
	return st, nil
}

// targets returns the releases of res that are pending or unfinished, in
// level order.
func (s Stages) targets(res Result) []Release {
	in := map[string]bool{}
	for _, r := range slices.Concat(s.Pending, s.Unfinished) {
		in[r.Tag] = true
	}
	var out []Release
	for _, r := range res.Releases {
		if in[r.Tag] {
			out = append(out, r)
		}
	}
	return out
}

// only returns s with its unfinished releases narrowed to tags, or s itself
// when tags is empty. A tag whose Release is published already is skipped, so
// finalizing it again does nothing; a tag that the plan does not release or
// that has no tag yet is a usage error.
func (s Stages) only(res Result, tags []string) (Stages, error) {
	if len(tags) == 0 {
		return s, nil
	}
	var keep []Release
	for _, tag := range tags {
		i := slices.IndexFunc(res.Releases, func(r Release) bool { return r.Tag == tag })
		switch {
		case i < 0:
			return Stages{}, &output.Error{Code: CodeUsage, Message: fmt.Sprintf("--tags names %s, which the release plan at HEAD does not release", tag)}
		case !res.Releases[i].Tagged:
			return Stages{}, &output.Error{Code: CodeUsage, Message: fmt.Sprintf("--tags names %s, which has no tag yet: publish --assets tags it", tag)}
		}
	}
	for _, r := range s.Unfinished {
		if slices.Contains(tags, r.Tag) {
			keep = append(keep, r)
		}
	}
	s.Unfinished = append([]Release{}, keep...)
	return s, nil
}

// Draft is a draft GitHub Release [Assets] created or reused, and the files it
// attached to it.
type Draft struct {
	Tag string
	// ReleaseURL is the URL of the draft. It is empty in a dry run that would
	// create it.
	ReleaseURL string
	// Assets are the names of the files attached, in name order. It is empty,
	// never nil, when the tag has no files.
	Assets []string
}

// AssetDir is the directory of the files [Assets] attaches: one directory per
// tag, at the tag's name, holding that tag's files.
type AssetDir struct {
	// FS is the directory.
	FS fs.FS
	// Name names the directory in errors.
	Name string
}

// Assets tags and pushes every pending release of res as [Publish] does, then
// makes sure every pending and unfinished release, as st found them, has a
// draft GitHub Release, and attaches to it the files of its tag's directory
// in dir. It creates a draft, with the version's changelog section as its
// notes, for a tag without a Release and reuses an existing draft. A file
// whose name the draft already has an asset under replaces that asset. It
// never publishes a Release and moves no floating tag; [Finalize] does both.
//
// dir is read before any change: an entry that is not the directory of a
// pending or unfinished tag, or a path to one, fails with [CodeAssets], and so
// does a tag directory holding anything but regular files. A tag without a
// directory has nothing to attach. A GitHub failure after the push leaves the
// tags pushed and the drafts as far as they got, which the next run finishes.
func Assets(d PublishDeps, res Result, st Stages, dir AssetDir, o PublishOptions) (Outcome, error) {
	out := newOutcome()
	todo := st.targets(res)
	files, err := scanAssets(dir, todo)
	if err != nil {
		return Outcome{}, err
	}
	if len(todo) == 0 {
		return out, nil
	}
	gh, err := d.GitHub()
	if err != nil {
		return Outcome{}, githubError(err)
	}
	bodies, err := notesOf(d.Git, res.Commit, todo, st.found)
	if err != nil {
		return Outcome{}, err
	}

	if err := tag(d, res, o); err != nil {
		return Outcome{}, err
	}

	for _, r := range todo {
		rel := st.found[r.Tag]
		draft := Draft{Tag: r.Tag, Assets: []string{}}
		if rel == nil {
			err := d.Effects.Do(fmt.Sprintf("create draft release %q for %s", releaseName(r, res), r.Tag), func() error {
				var err error
				rel, err = gh.CreateRelease(r.Tag, res.Commit, releaseName(r, res), bodies[r.Tag], true)
				return err
			})
			if err != nil {
				return Outcome{}, &output.Error{Code: CodeGitHub, Message: fmt.Sprintf("create the draft release of %s: %v; %s", r.Tag, err, rerun)}
			}
			p := Published{Release: r}
			if rel != nil {
				p.ReleaseURL = rel.URL
			}
			if r.Tagged {
				out.Swept = append(out.Swept, p)
			} else {
				out.Released = append(out.Released, p)
			}
		}
		if rel != nil {
			draft.ReleaseURL = rel.URL
		}
		for _, name := range files[r.Tag] {
			if err := attach(d, gh, dir, r.Tag, rel, name); err != nil {
				return Outcome{}, err
			}
			draft.Assets = append(draft.Assets, name)
		}
		out.Drafts = append(out.Drafts, draft)
	}
	return out, nil
}

// attach uploads the file name of tag's directory in dir to rel, the draft of
// tag, deleting first the asset rel holds under the same name. rel is nil in
// a dry run that would create the draft.
func attach(d PublishDeps, gh github.Client, dir AssetDir, tag string, rel *github.Release, name string) error {
	file := path.Join(tag, name)
	data, err := fs.ReadFile(dir.FS, file)
	if err != nil {
		return &output.Error{Code: CodeAssets, Message: fmt.Sprintf("read %s: %v; %s", path.Join(dir.Name, file), err, rerun)}
	}
	var old *github.Asset
	if rel != nil {
		if i := slices.IndexFunc(rel.Assets, func(a github.Asset) bool { return a.Name == github.AssetName(name) }); i >= 0 {
			old = &rel.Assets[i]
		}
	}
	desc := fmt.Sprintf("upload %s to the release of %s", name, tag)
	if old != nil {
		desc = fmt.Sprintf("replace %s on the release of %s", name, tag)
	}
	err = d.Effects.Do(desc, func() error {
		if old != nil {
			if err := gh.DeleteAsset(old.ID); err != nil && !errors.Is(err, github.ErrNotFound) {
				return err
			}
		}
		return gh.UploadAsset(*rel, name, bytes.NewReader(data), contentType(name))
	})
	if err != nil {
		return &output.Error{Code: CodeGitHub, Message: fmt.Sprintf("attach %s to the release of %s: %v; %s", name, tag, err, rerun)}
	}
	return nil
}

// contentType is the media type of an asset called name, from its extension,
// or application/octet-stream when the extension names none.
func contentType(name string) string {
	if t := mime.TypeByExtension(path.Ext(name)); t != "" {
		return t
	}
	return "application/octet-stream"
}

// scanAssets returns, per tag of rels, the names of the files in the tag's
// directory of dir, in name order. Every other entry of dir has to be a
// directory on the path to one of them.
func scanAssets(dir AssetDir, rels []Release) (map[string][]string, error) {
	want := map[string]bool{}
	for _, r := range rels {
		want[r.Tag] = true
	}
	onPath := func(p string) bool {
		for tag := range want {
			if strings.HasPrefix(tag, p+"/") {
				return true
			}
		}
		return false
	}
	files := map[string][]string{}
	problem := func(format string, args ...any) error {
		return &output.Error{Code: CodeAssets, Message: fmt.Sprintf(format, args...)}
	}
	err := fs.WalkDir(dir.FS, ".", func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			return problem("read %s: %v", path.Join(dir.Name, p), err)
		}
		full := path.Join(dir.Name, p)
		switch parent := path.Dir(p); {
		case p == ".":
		case want[parent]:
			if !e.Type().IsRegular() {
				return problem("%s is not a regular file: the directory of %s holds only the files to attach", full, parent)
			}
			files[parent] = append(files[parent], e.Name())
		case want[p] && e.IsDir(), onPath(p) && e.IsDir():
		default:
			return problem("%s is not the directory of a pending or unfinished tag", full)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return files, nil
}

// Finalize publishes the GitHub Release of every unfinished release of st:
// it publishes a draft, or creates the Release published, with the version's
// changelog section as its notes, for a tag that has none. It then moves the
// floating major tag of every release it published. It creates no tag, so a
// pending release is left for [Assets] or [Publish], and a run that finds
// nothing unfinished does nothing.
//
// Every changelog section is read before the first change. A Release that
// fails to publish stops the run, after the floating tags of the releases it
// published before the failure are moved; the next run publishes the rest
// but, as with [Publish], does not retry a floating tag.
func Finalize(d PublishDeps, res Result, st Stages, o PublishOptions) (Outcome, error) {
	out := newOutcome()
	if len(st.Unfinished) == 0 {
		return out, nil
	}
	gh, err := d.GitHub()
	if err != nil {
		return Outcome{}, githubError(err)
	}
	bodies, err := notesOf(d.Git, res.Commit, st.Unfinished, st.found)
	if err != nil {
		return Outcome{}, err
	}
	var done []Release
	var failed error
	for _, r := range st.Unfinished {
		p, err := finish(d, gh, res, r, st.found[r.Tag], bodies[r.Tag])
		if err != nil {
			failed = err
			break
		}
		if st.found[r.Tag] != nil {
			out.Published = append(out.Published, p)
		} else {
			out.Swept = append(out.Swept, p)
		}
		done = append(done, r)
	}
	floated, ferr := floatTags(d, res, done, o)
	switch {
	case failed != nil && ferr != nil:
		return Outcome{}, &output.Error{Code: CodeGitHub, Message: fmt.Sprintf("%v; %v", failed, ferr)}
	case failed != nil:
		return Outcome{}, failed
	case ferr != nil:
		return Outcome{}, ferr
	}
	out.Floated = floated
	return out, nil
}
