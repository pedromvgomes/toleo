package typescript

import (
	"cmp"
	"encoding/json"
	"errors"
	"slices"
)

// span is a half-open range of bytes of a file.
type span struct{ start, end int }

// member is one entry of a JSON object: its key and where its value is.
type member struct {
	key string
	val span
}

// edit replaces the bytes of a span with text.
type edit struct {
	at   span
	text string
}

// errMalformed is returned for a file that is not valid JSON.
var errMalformed = errors.New("malformed JSON")

// skipSpace returns the offset of the first byte at or after i that is not
// white space.
func skipSpace(data []byte, i int) int {
	for i < len(data) && (data[i] == ' ' || data[i] == '\t' || data[i] == '\n' || data[i] == '\r') {
		i++
	}
	return i
}

// skipString returns the offset just after the string that starts at i.
func skipString(data []byte, i int) int {
	for i++; data[i] != '"'; i++ {
		if data[i] == '\\' {
			i++
		}
	}
	return i + 1
}

// skipValue returns the offset just after the value that starts at i.
func skipValue(data []byte, i int) int {
	switch data[i] {
	case '"':
		return skipString(data, i)
	case '{', '[':
		for depth := 0; ; i++ {
			switch data[i] {
			case '"':
				i = skipString(data, i) - 1
			case '{', '[':
				depth++
			case '}', ']':
				if depth--; depth == 0 {
					return i + 1
				}
			}
		}
	}
	for i < len(data) && data[i] != ',' && data[i] != '}' && data[i] != ']' && !isSpace(data[i]) {
		i++
	}
	return i
}

// isSpace reports whether b is JSON white space.
func isSpace(b byte) bool { return b == ' ' || b == '\t' || b == '\n' || b == '\r' }

// members lists the entries of the object whose value starts at the first
// non-space byte at or after at, in file order, with the span of each value.
// A value that is not an object has no entries. data must be valid JSON,
// which [parse] checks.
func members(data []byte, at int) []member {
	i := skipSpace(data, at)
	if data[i] != '{' {
		return nil
	}
	var out []member
	for i = skipSpace(data, i+1); data[i] != '}'; {
		end := skipString(data, i)
		var key string
		// A key of valid JSON unmarshals.
		_ = json.Unmarshal(data[i:end], &key)
		start := skipSpace(data, skipSpace(data, end)+1)
		end = skipValue(data, start)
		out = append(out, member{key: key, val: span{start, end}})
		i = skipSpace(data, end)
		if data[i] == ',' {
			i = skipSpace(data, i+1)
		}
	}
	return out
}

// parse returns the top-level entries of the JSON object in data, and an
// error when data is not valid JSON.
func parse(data []byte) ([]member, error) {
	if !json.Valid(data) {
		return nil, errMalformed
	}
	return members(data, 0), nil
}

// lookup returns the entry named key.
func lookup(ms []member, key string) (member, bool) {
	for _, m := range ms {
		if m.key == key {
			return m, true
		}
	}
	return member{}, false
}

// child returns the entries of the object that the entry named key holds, and
// none when there is no such entry.
func child(data []byte, ms []member, key string) []member {
	e, ok := lookup(ms, key)
	if !ok {
		return nil
	}
	return members(data, e.val.start)
}

// stringValue returns the string a value span holds, and false when the
// value is not a string.
func stringValue(data []byte, v span) (string, bool) {
	if data[v.start] != '"' {
		return "", false
	}
	var s string
	// A string of valid JSON unmarshals.
	_ = json.Unmarshal(data[v.start:v.end], &s)
	return s, true
}

// stringEdit replaces the string the value span holds with s. The text of a
// version or a specifier needs no escaping.
func stringEdit(v span, s string) edit {
	return edit{at: v, text: `"` + s + `"`}
}

// apply returns data with the edits made. The spans must not overlap.
func apply(data []byte, edits []edit) []byte {
	slices.SortFunc(edits, func(a, b edit) int { return cmp.Compare(b.at.start, a.at.start) })
	out := append([]byte(nil), data...)
	for _, e := range edits {
		out = append(out[:e.at.start], append([]byte(e.text), out[e.at.end:]...)...)
	}
	return out
}

// dependencySections are the sections of a package.json whose entries are
// requirements, in the order Load lists them.
var dependencySections = []string{"dependencies", "devDependencies", "peerDependencies", "optionalDependencies"}
