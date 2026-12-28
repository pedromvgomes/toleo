package typescript

import (
	"regexp"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/mod/semver"
)

// comparator is one bound of a range: op is =, >, >=, < or <=, and version is
// a full version with its leading v and without build metadata.
type comparator struct {
	op, version string
}

// semverRange is an npm version range: one set of comparators for each
// alternative of the range split on ||, so set i reads
// strings.Split(s, "||")[i]. A version is in a set when it is within every comparator, so an empty set holds every release.
//
// A range such as ^1.2 or 1 - 2 is held as the bounds npm expands it to. An
// expanded upper bound is < a version ending in -0, so a pre-release on a <
// bound does not mean the range names one.
type semverRange [][]comparator

const (
	number        = `(0|[1-9]\d*|[xX*])`
	preIdentifier = `(?:\d*[A-Za-z-][0-9A-Za-z-]*|0|[1-9]\d*)`
	// partial is a version that may stop early or hold wildcards. It captures
	// its major, minor, patch and pre-release, and follows a prefix.
	partial = number + `(?:\.` + number + `(?:\.` + number +
		`(?:-(` + preIdentifier + `(?:\.` + preIdentifier + `)*))?)?)?`
)

var (
	buildMetadata = regexp.MustCompile(`\+[0-9A-Za-z-]+(?:\.[0-9A-Za-z-]+)*`)
	// The ends of a hyphen range alone may hold spaces in their prefixes.
	hyphenRange = regexp.MustCompile(`^([v= ]*)` + partial + ` - ([v= ]*)` + partial + `$`)
	simpleRange = regexp.MustCompile(`^(\^|~>?|[<>]?=?)([v=]*)` + partial + `$`)
	// A space may separate an operator from its version, unless a v or a
	// second = runs into the operator.
	comparatorSpace = regexp.MustCompile(`(^|[^v=])([<>]=?|=) ([v= ]*[0-9xX*])`)
	// npm drops the > of ~> along with the space, so ~> >1 reads as ~>1.
	caretTildeSpace = regexp.MustCompile(`(\^|~)>? `)
)

// parseRange reads an npm version range as npm does by default, and reports
// false for a string that is not one, such as a tag, a URL or a path. npm also
// drops a stray * that runs into a version, as in *1.2.3; such a string is not
// a range here.
func parseRange(s string) (semverRange, bool) {
	var out semverRange
	for _, alternative := range strings.Split(s, "||") {
		set, ok := parseComparators(alternative)
		if !ok {
			return nil, false
		}
		out = append(out, set)
	}
	return out, true
}

// parseComparators reads one alternative of a range.
func parseComparators(s string) ([]comparator, bool) {
	s = strings.Join(strings.Fields(buildMetadata.ReplaceAllString(s, "")), " ")
	if m := hyphenRange.FindStringSubmatch(s); m != nil {
		from, _, okFrom := numbers(m[2:5])
		to, _, okTo := numbers(m[7:10])
		// A full version takes no prefix but v, unless it is an upper end
		// with a pre-release.
		if !okFrom || !okTo || badPrefix(m[1], from) || (m[10] == "" && badPrefix(m[6], to)) {
			return nil, false
		}
		return append(expand(">=", m[1], from, m[5]), expand("<=", m[6], to, m[10])...), true
	}
	s = caretTildeSpace.ReplaceAllString(comparatorSpace.ReplaceAllString(s, "$1$2$3"), "$1")
	var out []comparator
	for _, token := range strings.Fields(s) {
		m := simpleRange.FindStringSubmatch(token)
		if m == nil {
			return nil, false
		}
		op, prefix := m[1], m[2]
		nums, gap, ok := numbers(m[3:6])
		primitive := !strings.HasPrefix(op, "^") && !strings.HasPrefix(op, "~")
		if !ok || (primitive && (gap || badPrefix(prefix, nums))) {
			return nil, false
		}
		out = append(out, expand(op, prefix, nums, m[6])...)
	}
	return out, true
}

// numbers returns the numbers of a partial version up to its first missing or
// wildcard part, whether a number follows that part, and false for a number
// too large for npm.
func numbers(parts []string) (nums []uint64, gap, ok bool) {
	wild := false
	for _, p := range parts {
		switch p {
		case "", "x", "X", "*":
			wild = true
		default:
			n, err := strconv.ParseUint(p, 10, 53)
			if err != nil {
				return nil, false, false
			}
			if wild {
				gap = true
				continue
			}
			nums = append(nums, n)
		}
	}
	return nums, gap, true
}

// badPrefix reports whether prefix cannot stand before the version of nums:
// a full version takes only a v.
func badPrefix(prefix string, nums []uint64) bool {
	return len(nums) == 3 && prefix != "" && prefix != "v"
}

// expand returns the comparators that op in front of a version stands for,
// where nums are the version's leading numbers and pre its pre-release, which
// only a full version keeps.
func expand(op, prefix string, nums []uint64, pre string) []comparator {
	n := len(nums)
	if n == 0 {
		if op == ">" || op == "<" {
			return []comparator{{"<", "v0.0.0-0"}}
		}
		return nil
	}
	var v [3]uint64
	copy(v[:], nums)
	format := func(v [3]uint64) string {
		return "v" + strconv.FormatUint(v[0], 10) + "." + strconv.FormatUint(v[1], 10) + "." + strconv.FormatUint(v[2], 10)
	}
	// bump returns the first version past every one that shares v's numbers up
	// to index i.
	bump := func(i int) string {
		w := v
		w[i]++
		clear(w[i+1:])
		return format(w)
	}
	lower := format(v)
	if n == 3 && pre != "" {
		lower += "-" + pre
	}
	var out []comparator
	switch {
	case op == "^":
		i := slices.IndexFunc(nums, func(x uint64) bool { return x != 0 })
		if i < 0 {
			i = n - 1
		}
		out = []comparator{{">=", lower}, {"<", bump(i) + "-0"}}
	case strings.HasPrefix(op, "~"):
		out = []comparator{{">=", lower}, {"<", bump(min(n, 2)-1) + "-0"}}
	case n == 3:
		if op == "" {
			op = "="
		}
		out = []comparator{{op, lower}}
	case op == "" || op == "=":
		out = []comparator{{">=", lower}, {"<", bump(n-1) + "-0"}}
	case op == ">":
		out = []comparator{{">=", bump(n - 1)}}
	case op == ">=":
		out = []comparator{{">=", lower}}
	case op == "<":
		out = []comparator{{"<", lower + "-0"}}
	default: // <=
		out = []comparator{{"<", bump(n-1) + "-0"}}
	}
	// npm reads >=0.0.0 as *, but not >=v0.0.0 as written.
	if op == ">=" && prefix == "v" && n == 3 {
		return out
	}
	return slices.DeleteFunc(out, func(c comparator) bool { return c == comparator{">=", "v0.0.0"} })
}

// admits reports whether the range holds version, a full version with or
// without a leading v, by npm's default rules: a pre-release is held only by a
// set in which a comparator with the same major, minor and patch has a
// pre-release itself. A range with an alternative that bounds nothing, such as
// *, therefore holds every release and no pre-release, whatever its other
// alternatives say. A workspace that lets * link any sibling, pre-releases
// included, is the caller's rule to apply. A string that is not a version is
// not held.
func (r semverRange) admits(version string) bool {
	v := "v" + strings.TrimPrefix(version, "v")
	// Canonical completes a partial version such as v1.2.
	if !semver.IsValid(v) || semver.Canonical(v)+semver.Build(v) != v {
		return false
	}
	pre := semver.Prerelease(v) != ""
	if slices.ContainsFunc(r, func(set []comparator) bool { return len(set) == 0 }) {
		return !pre
	}
	return slices.ContainsFunc(r, func(set []comparator) bool {
		named := !pre
		for _, c := range set {
			if !c.holds(v) {
				return false
			}
			named = named || semver.Prerelease(c.version) != "" && numbersOf(c.version) == numbersOf(v)
		}
		return named
	})
}

// holds reports whether v is within the bound, by precedence alone.
func (c comparator) holds(v string) bool {
	d := semver.Compare(v, c.version)
	switch c.op {
	case ">":
		return d > 0
	case ">=":
		return d >= 0
	case "<":
		return d < 0
	case "<=":
		return d <= 0
	default: // =
		return d == 0
	}
}

// numbersOf returns the major, minor and patch of a full version.
func numbersOf(v string) string {
	return strings.TrimSuffix(semver.Canonical(v), semver.Prerelease(v))
}
