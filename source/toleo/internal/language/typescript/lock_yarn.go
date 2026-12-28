package typescript

import (
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// sealYarn1 edits a yarn.lock of format v1. The workspace links a package to
// its siblings and writes no entry for them, so an entry of a sibling is a
// registry copy. A descriptor "<name>@<specifier>" leaves the key of the entry
// when a release replaces the specifier, unless an entry still requires it, and
// an entry left without a descriptor goes.
//
// The packages only that entry required stay in the lockfile, which
// "yarn install --frozen-lockfile" accepts and a plain install tidies. The
// workspace's own requirements are not in the file, so it does not tell which
// of them are needed.
func sealYarn1(lock []byte, in sealInput) ([]byte, error) {
	moved := map[string]bool{}
	for _, r := range in.renames {
		moved[r.name+"@"+r.old] = true
	}
	lines := strings.SplitAfter(string(lock), "\n")
	for _, line := range lines {
		// Only the requirements of an entry are indented this deep.
		if requirement, ok := strings.CutPrefix(line, "    "); ok {
			name, spec, _ := strings.Cut(strings.TrimSpace(requirement), " ")
			delete(moved, strings.Trim(name, `"`)+"@"+strings.Trim(spec, `"`))
		}
	}
	var out strings.Builder
	dropping, kept := false, false
	for _, line := range lines {
		if head, ok := strings.CutSuffix(line, ":\n"); ok && !strings.HasPrefix(head, " ") && !strings.HasPrefix(head, "#") {
			keys := slices.DeleteFunc(strings.Split(head, ", "), func(k string) bool { return moved[strings.Trim(k, `"`)] })
			dropping = len(keys) == 0
			kept = kept || !dropping
			line = strings.Join(keys, ", ") + ":\n"
		}
		if !dropping {
			out.WriteString(line)
		}
	}
	if dropping && kept {
		// Yarn ends the file with the last entry, but one without entries with
		// the blank lines below its header.
		return []byte(strings.TrimSuffix(out.String(), "\n")), nil
	}
	return []byte(out.String()), nil
}

// berrySections are the sections of a workspace entry of yarn berry that list
// requirements. Only the dependencies, which hold the development and optional
// ones too, have their descriptors in the key of the entry they resolve to.
var berrySections = []string{"dependencies", "peerDependencies"}

// berryPlain matches a scalar yarn berry writes without quotes.
var berryPlain = regexp.MustCompile("^[^-?:,\\]\\[{}#&*!|>'\"%@` \t\r\n]([ \t]*[^,\\]\\[{}:# \t\r\n])*$")

// berryScalar writes s as a scalar of a berry lockfile.
func berryScalar(s string) string {
	if berryPlain.MatchString(s) {
		return s
	}
	return quote(s)
}

// berryReplace sets the scalar n to s, its quotes chosen anew.
func berryReplace(d *yamlDoc, n *yaml.Node, s string) edit {
	at := d.inner(n)
	if n.Style&(yaml.DoubleQuotedStyle|yaml.SingleQuotedStyle) != 0 {
		at = span{at.start - 1, at.end + 1}
	}
	return edit{at: at, text: berryScalar(s)}
}

// berryDescriptor is a descriptor without the npm: protocol, which berry
// writes in some places of a lockfile and leaves out of others. The descriptor
// of a patch is the one it patches: berry applies its built-in patches to a
// plain requirement, whose descriptor then has an entry for each.
func berryDescriptor(d string) string {
	if _, patched, ok := strings.Cut(d, "@patch:"); ok {
		patched, _, _ = strings.Cut(patched, "#")
		// One that does not unescape matches no requirement, and stays.
		patched, _ = url.PathUnescape(patched)
		return berryDescriptor(patched)
	}
	return strings.Replace(d, "@npm:", "@", 1)
}

// berryName matches the package name a descriptor starts with.
var berryName = regexp.MustCompile("^@?[^@]*")

// berryEntry is an entry of a berry lockfile.
type berryEntry struct {
	key *yaml.Node
	at  span
	// workspace is the name of the workspace package the entry is of, if any.
	workspace string
	// tokens are the descriptors of the key, as the file writes them.
	tokens []string
	// requires are the [berryDescriptor]s the entry depends on. A workspace
	// package is there whether required or not, so it requires itself.
	requires []string
	edits    []edit
}

// sealBerry edits a yarn.lock of berry. The entry of a workspace package is
// the one whose resolution is "<name>@workspace:<dir>", and it holds the
// specifiers of its requirements: berry writes a semver range there as
// "npm:<range>" among the dependencies, and as it is among the peer
// dependencies. The entry records "0.0.0-use.local" whatever version the
// manifest names, so it does not move with a release.
//
// The key of an entry lists the descriptors that resolve to it, sorted, and the
// entries are sorted by key. A descriptor a release moves a requirement to joins
// the key of the sibling's workspace entry, the ones [berryOrphans] names leave
// theirs, and an entry left without a descriptor goes.
func sealBerry(lock []byte, in sealInput) ([]byte, error) {
	d, err := parseYAML(lock)
	if err != nil {
		return nil, err
	}
	keys, vals := entries(d.top)
	if len(keys) < 2 {
		return lock, nil
	}
	// The first entry is __metadata, which is no package and stays first.
	list := make([]*berryEntry, 0, len(keys)-1)
	moved := map[string]rename{}
	for i := 1; i < len(keys); i++ {
		// An entry takes the blank line before it along.
		e := &berryEntry{key: keys[i], at: span{d.lines[keys[i].Line-1] - 1, len(lock)}, tokens: strings.Split(keys[i].Value, ", ")}
		if i+1 < len(keys) {
			e.at.end = d.lines[keys[i+1].Line-1] - 1
		}
		list = append(list, e)
		dir := ""
		if resolution := get(vals[i], "resolution"); resolution != nil {
			if name, at, ok := strings.Cut(resolution.Value, "@workspace:"); ok {
				e.workspace, dir = name, at
				e.requires = append(e.requires, resolution.Value)
			}
		}
		for _, section := range berrySections {
			names, specs := entries(get(vals[i], section))
			for j, name := range names {
				value := specs[j].Value
				n := slices.IndexFunc(in.renames, func(r rename) bool {
					return e.workspace != "" && r.dir == dir && r.name == name.Value && r.old == strings.TrimPrefix(value, "npm:")
				})
				if n >= 0 {
					r := in.renames[n]
					if section == "dependencies" {
						moved[berryDescriptor(name.Value+"@"+value)] = r
					}
					value = strings.TrimSuffix(value, r.old) + r.new
					e.edits = append(e.edits, berryReplace(d, specs[j], value))
				}
				if section == "dependencies" {
					e.requires = append(e.requires, berryDescriptor(name.Value+"@"+value))
				}
			}
		}
	}
	added := map[string][]string{}
	for _, e := range list {
		for _, t := range e.tokens {
			r, ok := moved[berryDescriptor(t)]
			// The key of a patch ends in what patches the descriptor.
			if protocol, plain := strings.CutSuffix(t, r.old); ok && plain {
				added[r.name] = append(added[r.name], protocol+r.new)
			}
		}
	}
	for _, e := range list {
		e.tokens = append(e.tokens, added[e.workspace]...)
	}
	orphans := berryOrphans(list, slices.Collect(maps.Keys(moved)))
	type block struct{ key, text string }
	var blocks []block
	for _, e := range list {
		tokens := slices.DeleteFunc(e.tokens, func(t string) bool { return orphans[berryDescriptor(t)] })
		if len(tokens) == 0 {
			continue
		}
		slices.Sort(tokens)
		tokens = slices.Compact(tokens)
		key, old := e.key.Value, strings.Split(e.key.Value, ", ")
		slices.Sort(old)
		if !slices.Equal(old, tokens) {
			key = strings.Join(tokens, ", ")
			e.edits = append(e.edits, berryReplace(d, e.key, key))
		}
		for i := range e.edits {
			e.edits[i].at.start -= e.at.start
			e.edits[i].at.end -= e.at.start
		}
		blocks = append(blocks, block{key, string(apply(lock[e.at.start:e.at.end], e.edits))})
	}
	slices.SortStableFunc(blocks, func(a, b block) int { return strings.Compare(a.key, b.key) })
	out := slices.Clone(lock[:list[0].at.start])
	for _, b := range blocks {
		out = append(out, b.text...)
	}
	return out, nil
}

// berryOrphans returns the descriptors that nothing requires once the
// requirements on moved are gone: of moved and what they lead to, those that no
// other entry leads to.
//
// It judges only those, since the file does not explain every entry: a
// requirement that the root package's resolutions override keeps its own
// specifier, which then is in no key. Such a requirement counts as one on every
// descriptor of its package. One whose specifier is in a key all the same is
// taken at its word.
func berryOrphans(list []*berryEntry, moved []string) map[string]bool {
	holders, named := map[string][]*berryEntry{}, map[string][]string{}
	for _, e := range list {
		for _, t := range e.tokens {
			t = berryDescriptor(t)
			holders[t] = append(holders[t], e)
			named[berryName.FindString(t)] = append(named[berryName.FindString(t)], t)
		}
	}
	// reach returns the descriptors that from leads to, itself included. It
	// stops at a workspace package, which stays with all it requires.
	reach := func(from []string) map[string]bool {
		seen := map[string]bool{}
		for n := 0; n < len(from); n++ {
			t := from[n]
			if seen[t] {
				continue
			}
			seen[t] = true
			if holders[t] == nil {
				from = append(from, named[berryName.FindString(t)]...)
			}
			for _, e := range holders[t] {
				if e.workspace == "" {
					from = append(from, e.requires...)
				}
			}
		}
		return seen
	}
	orphans := reach(moved)
	var others []string
	for _, e := range list {
		if e.workspace != "" || slices.ContainsFunc(e.tokens, func(t string) bool { return !orphans[berryDescriptor(t)] }) {
			others = append(others, e.requires...)
		}
	}
	for t := range reach(others) {
		delete(orphans, t)
	}
	return orphans
}
