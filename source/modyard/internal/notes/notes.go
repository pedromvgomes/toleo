// Package notes turns the conventional commits of a release into changelog sections. It is pure:
// it reads no files and runs no git commands.
package notes

import (
	"strings"

	"github.com/vipengele/modyard/internal/commits"
)

// shortSHALen is how many leading characters of a commit sha a note entry shows.
const shortSHALen = 7

// Section is the release notes of one module version. Each group holds rendered bullet lines in
// commit order.
type Section struct {
	Version  string
	Date     string
	Breaking []string
	Features []string
	Fixes    []string
	Other    []string
}

// Generate groups commits into the section for version, released on date (YYYY-MM-DD). msgs[i]
// is the parsed message of the commit shas[i]; when the slices differ in length, the extra
// elements of the longer one are ignored.
//
// A breaking commit appears under Breaking only. Otherwise feat lands in Features, fix in Fixes,
// and every other type, conventional or not, in Other. A commit that touches several modules
// appears in the notes of each, because the caller passes it to each module's Generate.
func Generate(version, date string, msgs []commits.Message, shas []string) Section {
	s := Section{Version: version, Date: date}
	for i := 0; i < len(msgs) && i < len(shas); i++ {
		m := msgs[i]
		line := entry(m, shas[i])
		switch {
		case m.Conventional && m.Breaking:
			s.Breaking = append(s.Breaking, line)
		case m.Conventional && m.Type == "feat":
			s.Features = append(s.Features, line)
		case m.Conventional && m.Type == "fix":
			s.Fixes = append(s.Fixes, line)
		default:
			s.Other = append(s.Other, line)
		}
	}
	return s
}

// entry renders one bullet: the description with its scope prefix, or the whole subject of a
// non-conventional commit, followed by the short sha.
func entry(m commits.Message, sha string) string {
	text := m.Subject
	if m.Conventional {
		text = m.Description
		if m.Scope != "" {
			text = "**" + m.Scope + ":** " + text
		}
	}
	if len(sha) > shortSHALen {
		sha = sha[:shortSHALen]
	}
	return "- " + text + " (" + sha + ")"
}

// String renders the section as markdown: a "## version - date" heading, then each non-empty
// group under its own heading, separated by blank lines and ending in a single newline.
func (s Section) String() string {
	var b strings.Builder
	b.WriteString("## " + s.Version + " - " + s.Date + "\n")
	for _, g := range []struct {
		title string
		lines []string
	}{
		{"Breaking changes", s.Breaking},
		{"Features", s.Features},
		{"Fixes", s.Fixes},
		{"Other changes", s.Other},
	} {
		if len(g.lines) == 0 {
			continue
		}
		b.WriteString("\n### " + g.title + "\n\n" + strings.Join(g.lines, "\n") + "\n")
	}
	return b.String()
}
