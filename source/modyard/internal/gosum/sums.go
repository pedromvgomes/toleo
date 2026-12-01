package gosum

import (
	"strings"

	"golang.org/x/mod/module"
	"golang.org/x/mod/semver"
)

// goModSuffix ends the version field of a go.sum line that hashes only the go.mod.
const goModSuffix = "/go.mod"

// Entry is a planned version of a workspace module and its two go.sum hashes, as Hashes
// returns them: ZipHash for the "<Version>" line and ModHash for the "<Version>/go.mod"
// line.
type Entry struct {
	Module, Version, ZipHash, ModHash string
}

// sumLine is one line of a go.sum. key is nil for a line that is not three
// whitespace-separated fields, which is kept as it is and never matched or compared.
type sumLine struct {
	text string
	key  *module.Version
}

// UpdateSums returns goSum with the two lines of every entry, "<Module> <Version> <ZipHash>"
// and "<Module> <Version>/go.mod <ModHash>".
//
// A line whose module and version field match one of these is rewritten with the entry's
// hash where it stands; a line that has no match is inserted before the first line that
// sorts after it in the go command's order: by module path, then by version in semver
// order, with "<v>" before "<v>/go.mod". Every other line, malformed ones included, is
// kept byte for byte, so applying the same entries twice yields the same bytes. The output
// ends in a newline when goSum is empty or ends in one.
func UpdateSums(goSum []byte, entries []Entry) []byte {
	lines, trailing := parseSums(goSum)
	for _, e := range entries {
		lines = setSum(lines, module.Version{Path: e.Module, Version: e.Version}, e.ZipHash)
		lines = setSum(lines, module.Version{Path: e.Module, Version: e.Version + goModSuffix}, e.ModHash)
	}
	return formatSums(lines, trailing)
}

// PruneSums returns goSum without the lines of workspace modules at versions the module no
// longer requires.
//
// A line is removed only when its module path is one of workspace and its version, with
// any "/go.mod" suffix dropped, is not a version of that path in required. required is
// every version the module's graph still needs, so an older version some other dependency
// requires stays, with both of its lines. Lines of modules outside workspace and
// malformed lines are always kept, byte for byte. The output ends in a newline when goSum
// is empty or ends in one.
func PruneSums(goSum []byte, workspace []string, required []module.Version) []byte {
	isWorkspace := make(map[string]bool, len(workspace))
	for _, p := range workspace {
		isWorkspace[p] = true
	}
	isRequired := make(map[module.Version]bool, len(required))
	for _, v := range required {
		isRequired[v] = true
	}
	lines, trailing := parseSums(goSum)
	kept := lines[:0]
	for _, l := range lines {
		if l.key != nil && isWorkspace[l.key.Path] {
			v := module.Version{Path: l.key.Path, Version: strings.TrimSuffix(l.key.Version, goModSuffix)}
			if !isRequired[v] {
				continue
			}
		}
		kept = append(kept, l)
	}
	return formatSums(kept, trailing)
}

// parseSums splits goSum into lines and reports whether its last line ends in a newline.
// An empty goSum has no lines and counts as ending in one.
func parseSums(goSum []byte) ([]sumLine, bool) {
	if len(goSum) == 0 {
		return nil, true
	}
	text := string(goSum)
	trailing := strings.HasSuffix(text, "\n")
	var lines []sumLine
	for _, t := range strings.Split(strings.TrimSuffix(text, "\n"), "\n") {
		l := sumLine{text: t}
		if f := strings.Fields(t); len(f) == 3 {
			l.key = &module.Version{Path: f[0], Version: f[1]}
		}
		lines = append(lines, l)
	}
	return lines, trailing
}

// formatSums joins lines back into a go.sum, ending it in a newline when trailing is set
// and there is at least one line.
func formatSums(lines []sumLine, trailing bool) []byte {
	var b strings.Builder
	for i, l := range lines {
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(l.text)
	}
	if trailing && len(lines) > 0 {
		b.WriteByte('\n')
	}
	return []byte(b.String())
}

// setSum rewrites every line keyed key to carry hash, or inserts one in sorted position
// when no line is.
func setSum(lines []sumLine, key module.Version, hash string) []sumLine {
	l := sumLine{text: key.Path + " " + key.Version + " " + hash, key: &key}
	found := false
	for i := range lines {
		if lines[i].key != nil && *lines[i].key == key {
			lines[i] = l
			found = true
		}
	}
	if found {
		return lines
	}
	at := len(lines)
	for i, existing := range lines {
		if existing.key != nil && sumLess(key, *existing.key) {
			at = i
			break
		}
	}
	lines = append(lines, sumLine{})
	copy(lines[at+1:], lines[at:])
	lines[at] = l
	return lines
}

// sumLess orders go.sum keys as module.Sort does: by path, then by version in semver
// order with any "/go.mod" suffix set aside, then by the whole version field, which puts
// "<v>" before "<v>/go.mod".
func sumLess(a, b module.Version) bool {
	if a.Path != b.Path {
		return a.Path < b.Path
	}
	av := strings.TrimSuffix(a.Version, goModSuffix)
	bv := strings.TrimSuffix(b.Version, goModSuffix)
	if c := semver.Compare(av, bv); c != 0 {
		return c < 0
	}
	return a.Version < b.Version
}
