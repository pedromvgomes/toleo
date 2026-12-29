// Package history gathers, for every workspace module, its latest release tag, its last
// stable one and the commits made to it since each, through the git.Git interface. It reads git and decides
// nothing: what the commits mean for a module's next version is the plan's concern.
package history

import (
	"fmt"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/mod/semver"

	"github.com/pedromvgomes/toleo/internal/git"
	"github.com/pedromvgomes/toleo/internal/planfile"
	"github.com/pedromvgomes/toleo/internal/version"
	"github.com/pedromvgomes/toleo/internal/workspace"
)

// StartKind says where a module's history starts and whether the start commit belongs to it.
type StartKind int

const (
	// FromTag starts after the commit the module's latest tag points to, or, for a module
	// with no tag within its major, the latest tag of an earlier major. That commit was
	// released with the tag, so it is not among the module's commits.
	FromTag StartKind = iota + 1
	// FromBootstrap starts at the module's configured bootstrap_sha, which is among the
	// module's commits when it touches the module's directory.
	FromBootstrap
	// FromGoMod starts at the commit that added the module's manifest, go.mod for a Go
	// module, or for a module without one the commit that first added anything under
	// its directory. It is among the module's commits.
	FromGoMod
)

// String names the kind as the configuration and the release notes do.
func (k StartKind) String() string {
	switch k {
	case FromTag:
		return "tag"
	case FromBootstrap:
		return "bootstrap_sha"
	case FromGoMod:
		return "go.mod"
	}
	return fmt.Sprintf("StartKind(%d)", int(k))
}

// History is what git says about every workspace module up to Head.
type History struct {
	// Head is the revision the history was collected up to.
	Head string
	// Modules holds one entry per workspace module, sorted by Dir.
	Modules []Module
	// ReleaseWrites holds, by SHA, the files [LeaveOutReleaseWrites] leaves out of each
	// commit that touches the plan file, that file included.
	ReleaseWrites map[string][]string
}

// Module is one module's release state and the commits made to it since.
type Module struct {
	// Dir is the module's directory, slash-separated and relative to the repository root;
	// "." is the root.
	Dir string
	// TagPrefix precedes the version in the module's tag names.
	TagPrefix string
	// Latest is the module's tag with the highest version within the major its name
	// pins, pre-releases included in the ordering: a Go path ending in /vN takes only vN
	// tags, and a path without a suffix takes v0 and v1 tags. A name that pins no major
	// takes the highest tag of any major. A pre-release tag counts only when its commit is
	// in the history of Head, since the tree at Head is otherwise without its code; a
	// stable one counts wherever its commit is, since its version is taken. It is the zero
	// Tag when the module has no such tag.
	Latest git.Tag
	// Version is Latest's version, such as "v1.2.0" or "v1.3.0-rc.1", and empty when Latest
	// is the zero Tag.
	Version string
	// Taken holds the versions the module's tags name, whatever their major and wherever
	// their commits are: a release can take none of them, though Latest may leave them out.
	// A tag that names a floating major or a version with build metadata is among them.
	Taken []string
	// Start is the SHA of the commit the history starts from; StartKind says how it was
	// chosen and whether it is among Commits.
	Start     string
	StartKind StartKind
	// Commits are the commits that touch any file under Dir, newest first. A commit under
	// a module nested inside Dir is among them too: telling a nested module's commits
	// apart is left to the caller, which knows every module's directory. Each commit's
	// Files lists every file the commit touched, in any module, so a commit that touches
	// several modules appears, with the same Files, in each of their histories. A commit
	// that both touches the plan file and carries one of the module's pre-release tags is a
	// beta's own release commit and is not among them. Of the Files, only what
	// [LeaveOutReleaseWrites] leaves out is missing.
	Commits []git.Commit
	// Stable and StableVersion are the module's last stable release. A module is on a
	// beta when Version has a pre-release suffix, and then they name the highest tag
	// without one within the major the name pins, or else of an earlier major; both are
	// zero when there is none. For any other module they equal Latest and Version.
	Stable        git.Tag
	StableVersion string
	// SinceStable are the commits made since the last stable release, in the form of
	// Commits, which they equal unless the history starts after a pre-release tag: Latest,
	// or for a module with no tag within its major, that of an earlier one. Then they start
	// after the highest stable tag of the pinned or an earlier major, which Stable names only
	// for a module with a Latest, or, with no such tag, where an untagged module's history
	// does.
	SinceStable []git.Commit
}

// Collect gathers the history of every module in ws up to head. A module's history
// since its latest release starts after its latest release tag within its major. A module with none, whose name
// has moved to a new major, starts after the latest tag of an earlier major; an
// untagged module's starts at its bootstrap_sha when one is configured, and otherwise
// at the commit that added its manifest, or anything under its directory when its
// language has no manifest. A pre-release tag whose commit is not in the history of head
// is not a release of the module, in any major.
//
// A *git.ShallowError from g comes back wrapped, so errors.As still finds it and its
// message still says how to deepen the clone.
func Collect(g git.Git, ws workspace.Workspace, head string) (History, error) {
	h := History{Head: head}
	for _, m := range ws.Modules {
		hm, err := collectModule(g, m, head)
		if err != nil {
			return History{}, fmt.Errorf("history of module %s: %w", m.Dir, err)
		}
		h.Modules = append(h.Modules, hm)
	}
	slices.SortFunc(h.Modules, func(a, b Module) int { return strings.Compare(a.Dir, b.Dir) })
	if err := LeaveOutReleaseWrites(g, &h); err != nil {
		return History{}, err
	}
	return h, nil
}

// LeaveOutReleaseWrites removes, from the Files of every commit in h that touches the plan
// file, the plan file and the files that the plan of that commit records as written outside
// the modules it releases, and sets h.ReleaseWrites. A recorded file stays in Files when the
// commit deletes it, or when its blob at the commit is not the one the plan records: the
// release did not leave it so. A plan the commit deletes, or that does not parse, records
// nothing.
func LeaveOutReleaseWrites(g git.Git, h *History) error {
	h.ReleaseWrites = map[string][]string{}
	for _, m := range h.Modules {
		for _, list := range [][]git.Commit{m.Commits, m.SinceStable} {
			for i, c := range list {
				if !slices.Contains(c.Files, planfile.FileName) {
					continue
				}
				if h.ReleaseWrites[c.SHA] == nil {
					files, err := releaseWrites(g, c.SHA)
					if err != nil {
						return fmt.Errorf("release plan of commit %s: %w", c.SHA, err)
					}
					h.ReleaseWrites[c.SHA] = files
				}
				// The two lists may share a Files array, which DeleteFunc rewrites.
				list[i].Files = slices.DeleteFunc(slices.Clone(c.Files), func(f string) bool {
					return slices.Contains(h.ReleaseWrites[c.SHA], f)
				})
			}
		}
	}
	return nil
}

// releaseWrites returns the plan file and the files the plan as of the commit sha records
// that hold there what the release wrote. A file recorded without a hash only has to exist.
func releaseWrites(g git.Git, sha string) ([]string, error) {
	out := []string{planfile.FileName}
	tree, err := g.ListTree(sha, ".")
	if err != nil || !slices.Contains(tree, planfile.FileName) {
		return out, err
	}
	data, err := g.ShowFile(sha, planfile.FileName)
	if err != nil {
		return nil, err
	}
	f, err := planfile.Parse(data)
	if err != nil {
		return out, nil
	}
	for _, w := range f.Written {
		if !slices.Contains(tree, w.Path) {
			continue
		}
		if w.Blob != "" {
			blob, err := g.TreeHash(sha, w.Path)
			if err != nil {
				return nil, err
			}
			if blob != w.Blob {
				continue
			}
		}
		out = append(out, w.Path)
	}
	return out, nil
}

func collectModule(g git.Git, m *workspace.Module, head string) (Module, error) {
	hm := Module{Dir: m.Dir, TagPrefix: m.Config.TagPrefix}
	tags, err := g.Tags(hm.TagPrefix)
	if err != nil {
		return Module{}, err
	}
	pinned := m.Major()
	major := "v" + strconv.Itoa(pinned)
	hm.Latest, hm.Version, err = latestAt(g, head, tags, hm.TagPrefix, func(v string) bool { return pinned == 0 || withinMajor(v, major) })
	if err != nil {
		return Module{}, err
	}

	tag, tagged := hm.Latest, hm.Version
	if tagged == "" {
		tag, tagged, err = latestAt(g, head, tags, hm.TagPrefix, func(v string) bool { return pinned != 0 && semver.Compare(semver.Major(v), major) == -1 })
		if err != nil {
			return Module{}, err
		}
	}
	if hm.Start, hm.StartKind, err = start(g, m, tag, tagged); err != nil {
		return Module{}, err
	}
	stable := func(v string) bool { return version.Channel(v) == version.Stable }
	betas := map[string]bool{}
	for _, t := range tags {
		if v := strings.TrimPrefix(t.Name, hm.TagPrefix); semver.IsValid(v) {
			hm.Taken = append(hm.Taken, v)
		}
		if _, v := latest([]git.Tag{t}, hm.TagPrefix, func(v string) bool { return !stable(v) }); v != "" {
			betas[t.Commit] = true
		}
	}
	// commits is commitsFrom without the betas' own release commits, which are not changes.
	commits := func(from string, kind StartKind) ([]git.Commit, error) {
		list, err := commitsFrom(g, m, from, kind, head)
		return slices.DeleteFunc(list, func(c git.Commit) bool {
			return betas[c.SHA] && slices.Contains(c.Files, planfile.FileName)
		}), err
	}
	if hm.Commits, err = commits(hm.Start, hm.StartKind); err != nil {
		return Module{}, err
	}

	// An untagged module, whose tagged is empty, counts as stable.
	if stable(tagged) {
		hm.Stable, hm.StableVersion, hm.SinceStable = hm.Latest, hm.Version, slices.Clone(hm.Commits)
		return hm, nil
	}
	// The versions of the pinned major order above those of the earlier ones.
	stableTag, stableVersion := latest(tags, hm.TagPrefix, func(v string) bool {
		return stable(v) && (pinned == 0 || semver.Compare(semver.Major(v), major) <= 0)
	})
	// A module with no tag within its major has no last stable release: one of an earlier
	// major only says where SinceStable starts.
	if hm.Version != "" {
		hm.Stable, hm.StableVersion = stableTag, stableVersion
	}
	from, kind, err := start(g, m, stableTag, stableVersion)
	if err != nil {
		return Module{}, err
	}
	if hm.SinceStable, err = commits(from, kind); err != nil {
		return Module{}, err
	}
	return hm, nil
}

// start is where a module's history starts: after tag, whose version is tagged, or,
// when tagged is empty, where an untagged module's does.
func start(g git.Git, m *workspace.Module, tag git.Tag, tagged string) (string, StartKind, error) {
	switch {
	case tagged != "":
		return tag.Commit, FromTag, nil
	case m.Config.BootstrapSHA != "":
		return m.Config.BootstrapSHA, FromBootstrap, nil
	}
	sha, err := g.FirstCommitAdding(manifestOrDir(m))
	return sha, FromGoMod, err
}

// commitsFrom returns the module's commits from the start commit from, of kind kind,
// up to head, newest first.
func commitsFrom(g git.Git, m *workspace.Module, from string, kind StartKind, head string) ([]git.Commit, error) {
	paths := pathspec(m.Dir)
	commits, err := g.Log(from, head, paths)
	if err != nil || kind == FromTag {
		return commits, err
	}
	own, err := g.Log("", startOnly(from), paths)
	if err != nil {
		return nil, err
	}
	return append(commits, own...), nil
}

// manifestOrDir is the path whose first commit starts the history of an untagged
// module: its manifest, or its directory when its language has none.
func manifestOrDir(m *workspace.Module) string {
	if m.ManifestPath != "" {
		return m.ManifestPath
	}
	return m.Dir
}

// startOnly is the revision range "<sha>^!": the start commit and none of its ancestors,
// so reading the start commit's own record diffs that one commit instead of walking its
// history back to the root. A root commit has no parents to exclude, so its range is the
// root commit alone.
func startOnly(sha string) string {
	return sha + "^!"
}

// latestAt is latest without the pre-release tags whose commit is not in the history of
// head. It asks git only about a pre-release that would be the result.
func latestAt(g git.Git, head string, tags []git.Tag, prefix string, keep func(version string) bool) (git.Tag, string, error) {
	for {
		tag, v := latest(tags, prefix, keep)
		if v == "" || version.Channel(v) == version.Stable {
			return tag, v, nil
		}
		reached, err := g.IsAncestor(tag.Commit, head)
		if err != nil || reached {
			return tag, v, err
		}
		tags = slices.DeleteFunc(slices.Clone(tags), func(t git.Tag) bool { return t == tag })
	}
}

// latest returns the tag with the highest version keep accepts, and that version. A tag
// counts only when what follows the prefix is a canonical semantic version: "v1" and
// "v1.2", which name floating major and minor tags, and versions with build metadata are
// skipped.
func latest(tags []git.Tag, prefix string, keep func(version string) bool) (git.Tag, string) {
	var best git.Tag
	var bestVersion string
	for _, t := range tags {
		v := strings.TrimPrefix(t.Name, prefix)
		if !semver.IsValid(v) || semver.Canonical(v) != v || !keep(v) {
			continue
		}
		if bestVersion == "" || semver.Compare(v, bestVersion) > 0 {
			best, bestVersion = t, v
		}
	}
	return best, bestVersion
}

// withinMajor reports whether version belongs to major, such as "v2", which is what
// workspace.Module.Major gives a module path. Major "v1" stands for a path without a
// suffix, which takes v0 versions as well.
func withinMajor(version, major string) bool {
	m := semver.Major(version)
	return m == major || major == "v1" && m == "v0"
}

// pathspec is the path filter git.Git's Log takes for a module directory. The root
// module takes none, since every file lies under it.
func pathspec(dir string) []string {
	if dir == "." {
		return nil
	}
	return []string{dir}
}
