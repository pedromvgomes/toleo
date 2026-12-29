// Package history gathers, for every workspace module, its latest release tag and the
// commits made to it since, through the git.Git interface. It reads git and decides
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
	// takes the highest tag of any major. It is the zero Tag when the module has no
	// release tag within its major.
	Latest git.Tag
	// Version is Latest's version, such as "v1.2.0" or "v1.3.0-rc.1", and empty when the
	// module has no release tag within its major.
	Version string
	// Start is the SHA of the commit the history starts from; StartKind says how it was
	// chosen and whether it is among Commits.
	Start     string
	StartKind StartKind
	// Commits are the commits that touch any file under Dir, newest first. A commit under
	// a module nested inside Dir is among them too: telling a nested module's commits
	// apart is left to the caller, which knows every module's directory. Each commit's
	// Files lists every file the commit touched, in any module, so a commit that touches
	// several modules appears, with the same Files, in each of their histories. Only what
	// [LeaveOutReleaseWrites] leaves out is missing from it.
	Commits []git.Commit
}

// Collect gathers the history of every module in ws up to head. A module's history
// starts after its latest release tag within its major. A module with none, whose name
// has moved to a new major, starts after the latest tag of an earlier major; an
// untagged module's starts at its bootstrap_sha when one is configured, and otherwise
// at the commit that added its manifest, or anything under its directory when its
// language has no manifest.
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
		for i, c := range m.Commits {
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
			m.Commits[i].Files = slices.DeleteFunc(c.Files, func(f string) bool {
				return slices.Contains(h.ReleaseWrites[c.SHA], f)
			})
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
	hm.Latest, hm.Version = latest(tags, hm.TagPrefix, func(v string) bool { return pinned == 0 || withinMajor(v, major) })
	earlier, earlierVersion := latest(tags, hm.TagPrefix, func(v string) bool { return pinned != 0 && semver.Compare(semver.Major(v), major) == -1 })

	switch {
	case hm.Version != "":
		hm.Start, hm.StartKind = hm.Latest.Commit, FromTag
	case earlierVersion != "":
		hm.Start, hm.StartKind = earlier.Commit, FromTag
	case m.Config.BootstrapSHA != "":
		hm.Start, hm.StartKind = m.Config.BootstrapSHA, FromBootstrap
	default:
		if hm.Start, err = g.FirstCommitAdding(manifestOrDir(m)); err != nil {
			return Module{}, err
		}
		hm.StartKind = FromGoMod
	}

	paths := pathspec(m.Dir)
	if hm.Commits, err = g.Log(hm.Start, head, paths); err != nil {
		return Module{}, err
	}
	if hm.StartKind != FromTag {
		own, err := g.Log("", startOnly(hm.Start), paths)
		if err != nil {
			return Module{}, err
		}
		hm.Commits = append(hm.Commits, own...)
	}
	return hm, nil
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
