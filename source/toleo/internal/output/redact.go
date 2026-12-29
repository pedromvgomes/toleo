package output

import "regexp"

var (
	// urlWithHost matches a URL that has a host, which it captures. Its userinfo,
	// path and query can each carry a token. The match ends before the punctuation
	// that follows a URL in a sentence, such as the colon in front of a status.
	urlWithHost = regexp.MustCompile(`(://)(?:[^/\s"?#]*@)?([^/\s"?#@]*[^/\s"?#@:,)])(?:[^\s"]*[^\s":,)])?`)
	// encodedURL matches a percent-encoded URL, once or repeatedly encoded, as a
	// yarn berry locator holds its __archiveUrl. It captures the encoded "://".
	encodedURL = regexp.MustCompile(`(?i)(%(?:25)*3A(?:%(?:25)*2F){2})[^\s"]+`)
)

// RedactURLs returns s with every URL that has a host cut down to its scheme and
// host, and every percent-encoded URL to its scheme, so that no credential a URL
// carries is printed.
func RedactURLs(s string) string {
	// Plain URLs go first: a password can hold an encoded "://", and cutting there first
	// removes the "@" that tells the userinfo from the host, so the password is printed as one.
	s = urlWithHost.ReplaceAllString(s, "${1}${2}/[redacted]")
	return encodedURL.ReplaceAllString(s, "${1}[redacted]")
}
