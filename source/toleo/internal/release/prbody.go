package release

import (
	"cmp"
	"fmt"
	"strconv"
	"strings"

	"github.com/pedromvgomes/toleo/internal/version"
)

// PRBody returns the body of the release pull request of res: a table of the releasing
// modules, which of them are pre-releases, the skipped modules, the dependents of a forced module that do not release with
// it, the ranges updated in packages that do not release, the requirements of installed
// packages that the release leaves unmet, each module's notes under a heading
// of its own, which says why the module joined the release when it did, and what
// merging does. A module that migrates to a new major version is marked under its heading
// with its new import path, since consumers outside the repository must change their
// imports to reach the release.
//
// The notes are each module's CHANGELOG.md section, whose headings start at level two, so
// they are demoted one level to sit under the module's heading. Lines inside a fenced code
// block are not headings and are left as they are.
func PRBody(res Result) string {
	var b strings.Builder
	b.WriteString("| Module | Current | Next | Level | Reason |\n| --- | --- | --- | --- | --- |\n")
	for _, r := range res.Releases {
		fmt.Fprintf(&b, "| %s | %s | %s | %d | %s |\n",
			cell(r.Dir), cell(cmp.Or(r.Previous, "none")), cell(r.Version), r.Level, cell(r.Reason))
	}
	var betas []string
	for _, r := range res.Releases {
		if version.Channel(r.Version) == version.Beta {
			betas = append(betas, r.Dir)
		}
	}
	switch {
	case len(betas) == 0:
	case len(betas) == len(res.Releases):
		b.WriteString("\nThis is a beta release: once it is merged, a plain `toleo release` makes its versions final.\n")
	default:
		fmt.Fprintf(&b, "\nPre-releases, which a plain `toleo release` makes final once this pull request is merged: %s.\n",
			strings.Join(betas, ", "))
	}
	if len(res.Skipped) > 0 {
		b.WriteString("\nSkipped:\n\n")
		for _, s := range res.Skipped {
			fmt.Fprintf(&b, "- %s: %s\n", s.Path, s.Reason)
		}
	}
	if len(res.Unreleased) > 0 {
		b.WriteString("\nNot released, and still requiring a forced module's earlier version:\n\n")
		for _, u := range res.Unreleased {
			fmt.Fprintf(&b, "- %s requires %s %s\n", u.Dir, u.Requires, u.Version)
		}
	}
	released := map[string]string{}
	for _, r := range res.Releases {
		released[r.Dir] = r.Version
	}
	if len(res.UpdatedRanges) > 0 {
		b.WriteString("\nRanges updated without a release:\n\n")
		for _, u := range res.UpdatedRanges {
			fmt.Fprintf(&b, "- %s\n", rangeSentence(u.Dir, u.Requires, u.Version, released[u.Requires]))
		}
	}
	if len(res.UnmetRequirements) > 0 {
		b.WriteString("\nInstalled packages left on a version they exclude:\n\n")
		for _, u := range res.UnmetRequirements {
			fmt.Fprintf(&b, "- %s\n", unmetSentence(u.Dir, u.Requires, u.Version, released[u.Requires]))
		}
	}
	for _, r := range res.Releases {
		fmt.Fprintf(&b, "\n## %s %s\n\n", r.Dir, r.Version)
		for _, j := range r.Joined {
			fmt.Fprintf(&b, "%s\n\n", joinSentence(j.Dir, j.Requires, j.Version, released[j.Requires]))
		}
		if r.MigratedFrom != "" {
			fmt.Fprintf(&b, "> major migration: import path changed to `%s`. Consumers outside this repository "+
				"must change their imports from `%s` to `%s`.\n\n", r.Module, r.MigratedFrom, r.Module)
		}
		b.WriteString(demote(r.Notes))
	}
	b.WriteString("\n---\n\nMerging this pull request releases the versions above. The notes can be edited " +
		"in the CHANGELOG.md files on this branch before merging; running toleo release again " +
		"rebuilds the branch and discards those edits.\n")
	return b.String()
}

// joinSentence says why the package in dir joins a release: its requirement spec of the
// module in requires excludes the version that module releases as.
func joinSentence(dir, requires, spec, version string) string {
	return "joins because " + excludes("`"+dir+"`", requires, spec, version)
}

// rangeSentence says that the package in dir, which is no module of the language of requires, only has its requirement
// spec of the module in requires updated.
func rangeSentence(dir, requires, spec, version string) string {
	return fmt.Sprintf("`%s` isn't released and only its range is updated, because %s", dir, excludes("it", requires, spec, version))
}

// unmetSentence says that the installed package in dir gets version of the module in requires,
// which its requirement spec excludes. spec is empty when it is no version range.
func unmetSentence(dir, requires, spec, version string) string {
	if spec == "" {
		return fmt.Sprintf("`%s` requires `%s` by something other than a version range, and gets %s", dir, requires, strings.TrimPrefix(version, "v"))
	}
	return excludes("`"+dir+"`", requires, spec, version)
}

// excludes says that subject requires spec of requires, which does not admit version.
func excludes(subject, requires, spec, version string) string {
	return fmt.Sprintf("%s requires `%s` of `%s`, which excludes %s", subject, spec, requires, strings.TrimPrefix(version, "v"))
}

// cell returns s escaped for a cell of a Markdown table, where a bare "|" ends the cell.
func cell(s string) string {
	return strings.ReplaceAll(s, "|", `\|`)
}

// demote returns notes with every heading one level deeper, ending in a newline.
func demote(notes string) string {
	var b strings.Builder
	fenced := false
	for _, line := range strings.Split(strings.TrimRight(notes, "\n"), "\n") {
		trimmed := strings.TrimLeft(line, " ")
		switch {
		case strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~"):
			fenced = !fenced
		case !fenced && strings.HasPrefix(line, "#"):
			line = "#" + line
		}
		b.WriteString(line + "\n")
	}
	return b.String()
}

// commitSubjectLimit is the longest first line a release commit lists its releases in.
const commitSubjectLimit = 72

// CommitMessage returns the message of the release commit of releases and its first line,
// which is also the pull request's title. The first line lists each release as
// <dir>@<version> when that fits in 72 characters; otherwise it counts them and the body
// lists them.
func CommitMessage(releases []Release) (subject, message string) {
	items := make([]string, len(releases))
	for i, r := range releases {
		items[i] = r.Dir + "@" + r.Version
	}
	subject = "chore(release): " + strings.Join(items, ", ")
	if len(subject) <= commitSubjectLimit {
		return subject, subject
	}
	noun := "modules"
	if len(releases) == 1 {
		noun = "module"
	}
	subject = "chore(release): release " + strconv.Itoa(len(releases)) + " " + noun
	return subject, subject + "\n\n- " + strings.Join(items, "\n- ") + "\n"
}
