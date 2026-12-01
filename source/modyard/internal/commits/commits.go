// Package commits parses commit messages written to the Conventional Commits 1.0 grammar.
package commits

import (
	"regexp"
	"strings"
)

// Footer is one trailer of a commit body: a token and its (possibly multi-line) value.
type Footer struct {
	Token string
	Value string
}

// Message is a parsed commit message. A message whose header does not match the grammar has
// Conventional false and an empty Type; Subject always holds the header as written.
type Message struct {
	Type         string
	Scope        string
	Breaking     bool
	Description  string
	Footers      []Footer
	Conventional bool
	Subject      string
}

var (
	headerRE = regexp.MustCompile(`^([a-zA-Z]+)(?:\(([^()]*)\))?(!)?: (.*\S.*)$`)
	// A footer starts with a token, then ": " or " #". Bullet lines of a squash commit begin
	// with "* " and so never match.
	footerRE = regexp.MustCompile(`^(BREAKING[ -]CHANGE|[A-Za-z][A-Za-z0-9-]*)(?:: | #)(.*)$`)
)

// Parse reads a commit's subject line and body. Only the header and the footers in the body's
// last paragraph carry meaning; the rest of the body, including the bullet list of original
// commits in a squash commit, is ignored.
func Parse(subject, body string) Message {
	m := Message{Subject: strings.TrimSpace(subject)}
	h := headerRE.FindStringSubmatch(m.Subject)
	if h == nil {
		return m
	}
	m.Conventional = true
	m.Type = strings.ToLower(h[1])
	m.Scope = h[2]
	m.Breaking = h[3] == "!"
	m.Description = strings.TrimSpace(h[4])

	m.Footers = parseFooters(body)
	for _, f := range m.Footers {
		if f.Token == "BREAKING CHANGE" || f.Token == "BREAKING-CHANGE" {
			m.Breaking = true
		}
	}
	return m
}

// parseFooters returns the footers of the last paragraph of body. A paragraph that does not
// open with a footer is prose and yields none; later lines that do not start a footer continue
// the previous footer's value.
func parseFooters(body string) []Footer {
	body = strings.TrimSpace(strings.ReplaceAll(body, "\r\n", "\n"))
	// LastIndex is -1 for a single paragraph, which keeps the whole body; otherwise the slice
	// starts at the second newline of the separator, which TrimLeft drops.
	para := strings.TrimLeft(body[strings.LastIndex(body, "\n\n")+1:], "\n")
	var footers []Footer
	for _, line := range strings.Split(para, "\n") {
		line = strings.TrimRight(line, " \t")
		if f := footerRE.FindStringSubmatch(line); f != nil {
			footers = append(footers, Footer{Token: f[1], Value: f[2]})
			continue
		}
		if footers == nil {
			return nil
		}
		last := &footers[len(footers)-1]
		last.Value += "\n" + line
	}
	return footers
}
