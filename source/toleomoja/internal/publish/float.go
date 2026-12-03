package publish

import (
	"fmt"
	"strings"

	"golang.org/x/mod/semver"

	"github.com/toleomoja/toleomoja/internal/output"
)

// Floated is a floating major tag [Publish] moved, or in a dry run would
// move, to the release commit.
type Floated struct {
	// Tag is the floating tag: the module's tag prefix followed by the major
	// version, such as "libs/a/v2" or "v1".
	Tag string
	// Commit is the release commit the tag points to.
	Commit string
}

// floatTag returns the floating major tag that releasing r moves, and false
// when it moves none. Only a module that sets float_major floats, and only
// from v1.0.0 on without a pre-release: a v0 line promises no compatibility
// to float within, and a pre-release must not become what a major resolves
// to. The tag is that of r's own major alone, so a v1 patch released beside a
// v2 line moves "v1" and leaves "v2".
func floatTag(res Result, r Release) (string, bool) {
	m := res.Workspace.Module(r.Path).Config
	major := semver.Major(r.Version)
	if !m.FloatMajor || major == "v0" || semver.Prerelease(r.Version) != "" {
		return "", false
	}
	return m.TagPrefix + major, true
}

// floatTags moves the floating major tag of every release of rels that has
// one to the release commit of res, once the version tags are pushed. Each tag
// is replaced locally as an annotated tag and force-pushed on its own, so
// only floating tags are ever forced and a version tag never is. It returns
// the tags it moved, empty and never nil when there are none.
//
// [Publish] floats the releases whose tags it created and [Finalize] those
// whose Releases it published, so a run that finds every one of them done
// moves nothing. A tag that fails to move does not stop the others, so one
// failure never strands the floating tags of later releases. The failures come
// back as one error naming every tag with its target commit and cause: the
// version tags are pushed and the next run does not retry floating tags, so
// each is moved by hand.
func floatTags(d PublishDeps, res Result, rels []Release, o PublishOptions) ([]Floated, error) {
	moved := []Floated{}
	var failed []string
	for _, r := range rels {
		name, ok := floatTag(res, r)
		if !ok {
			continue
		}
		msg := releaseName(r, res)
		if o.RunURL != "" {
			msg += "\n\n" + o.RunURL
		}
		err := d.Effects.Do(fmt.Sprintf("move %s to %s", name, res.Commit), func() error {
			if err := d.Git.MoveAnnotatedTag(name, res.Commit, msg); err != nil {
				return err
			}
			return d.Git.ForcePushTag(Remote, name)
		})
		if err != nil {
			failed = append(failed, fmt.Sprintf("%s to %s (%v)", name, res.Commit, err))
			continue
		}
		moved = append(moved, Floated{Tag: name, Commit: res.Commit})
	}
	if len(failed) > 0 {
		return nil, &output.Error{Code: CodeGit, Message: fmt.Sprintf(
			"move the floating tags: the version tags are pushed, and the next run does not retry floating tags, so move each by hand: %s",
			strings.Join(failed, "; "))}
	}
	return moved, nil
}
