package notes

import "strings"

// title is the top-level heading a changelog starts with.
const title = "# Changelog"

// NotFoundError reports that a changelog holds no section for Version. Extract returns it as a
// value, so callers match it with errors.As against a NotFoundError, not a pointer.
type NotFoundError struct {
	Version string
}

func (e NotFoundError) Error() string {
	return "changelog has no section for version " + e.Version
}

// block is one "## " section of a changelog, as byte offsets into its text: start is the heading
// line, body the line after it, and end the next section's heading or the end of the text.
type block struct {
	version          string
	start, body, end int
}

// parse finds the "## " sections of text. Headings are line-based: a line is a section heading
// when it starts with "## ", and its version is the first whitespace-separated token after that,
// so "## 1.2.0 - 2026-01-02" and "## 1.2.0" both belong to 1.2.0 and neither to 1.2.0-rc.1. Lines
// inside a ``` or ~~~ fenced code block are never headings. Line endings are "\n"; a "\r" before
// it is kept as part of the line.
func parse(text string) []block {
	var blocks []block
	fence := ""
	off := 0
	for _, line := range strings.SplitAfter(text, "\n") {
		start := off
		off += len(line)
		trimmed := strings.TrimLeft(line, " ")
		switch {
		case fence != "":
			if strings.HasPrefix(trimmed, fence) {
				fence = ""
			}
			continue
		case strings.HasPrefix(trimmed, "```"):
			fence = "```"
			continue
		case strings.HasPrefix(trimmed, "~~~"):
			fence = "~~~"
			continue
		case !strings.HasPrefix(line, "## "):
			continue
		}
		version := ""
		if fields := strings.Fields(line[len("## "):]); len(fields) > 0 {
			version = fields[0]
		}
		if n := len(blocks); n > 0 {
			blocks[n-1].end = start
		}
		blocks = append(blocks, block{version: version, start: start, body: off})
	}
	if n := len(blocks); n > 0 {
		blocks[n-1].end = len(text)
	}
	return blocks
}

// Prepend returns the changelog existing with s added as its newest section.
//
// When existing already holds a section for s.Version, that section alone is replaced, from its
// heading up to the next section, and every other byte is kept; rewriting the same section twice
// therefore gives the same result as once. Otherwise s goes above every older section: after a
// "# Changelog" heading and whatever preamble precedes the first section, separated from each by
// one blank line. Blank existing content becomes "# Changelog", a blank line and s. When no
// "# Changelog" heading precedes the first section, one is added at the top and any text before
// that section stays above s as its preamble: text placed after s would read as part of s, and the
// next rewrite of s would discard it. The result ends in a newline.
func Prepend(existing []byte, s Section) []byte {
	text := string(existing)
	rendered := s.String()
	if strings.TrimSpace(text) == "" {
		return []byte(title + "\n\n" + rendered)
	}
	blocks := parse(text)
	for i, b := range blocks {
		if b.version != s.Version {
			continue
		}
		replacement := rendered
		if i+1 < len(blocks) {
			replacement += "\n"
		}
		return []byte(text[:b.start] + replacement + text[b.end:])
	}
	head, rest := text, ""
	if len(blocks) > 0 {
		head, rest = text[:blocks[0].start], text[blocks[0].start:]
	}
	if !hasTitle(head) {
		head = title + "\n\n" + strings.Trim(head, "\n")
	}
	out := strings.TrimRight(head, " \t\n") + "\n\n" + rendered
	if rest = strings.Trim(rest, "\n"); rest != "" {
		out += "\n" + rest + "\n"
	}
	return []byte(out)
}

// hasTitle reports whether head holds a "# Changelog" line.
func hasTitle(head string) bool {
	for _, line := range strings.Split(head, "\n") {
		if strings.TrimSpace(line) == title {
			return true
		}
	}
	return false
}

// Extract returns the body of version's section in changelog: the text after its heading line up
// to the next section, without leading or trailing blank lines and without a final newline, and
// otherwise exactly as written. A changelog with no section for version gives a NotFoundError.
func Extract(changelog []byte, version string) (string, error) {
	text := string(changelog)
	for _, b := range parse(text) {
		if b.version != version {
			continue
		}
		lines := strings.Split(text[b.body:b.end], "\n")
		for len(lines) > 0 && strings.TrimSpace(lines[0]) == "" {
			lines = lines[1:]
		}
		for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
			lines = lines[:len(lines)-1]
		}
		return strings.Join(lines, "\n"), nil
	}
	return "", NotFoundError{Version: version}
}
