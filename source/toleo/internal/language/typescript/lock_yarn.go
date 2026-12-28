package typescript

import (
	"bytes"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

// descriptorMoves maps each descriptor "<name>@<old>" a release replaced to
// the specifier move that replaced it.
func descriptorMoves(renames []rename) map[string]rename {
	moved := map[string]rename{}
	for _, r := range renames {
		moved[r.name+"@"+r.old] = r
	}
	return moved
}

// yarn1Plain matches a descriptor yarn v1 writes without quotes: it starts
// with a letter and holds no character that needs them.
var yarn1Plain = regexp.MustCompile(`^[a-zA-Z][^:\s\\",\[\]]*$`)

// yarn1Key writes a descriptor as a key of yarn.lock v1.
func yarn1Key(descriptor string) string {
	if yarn1Plain.MatchString(descriptor) && !strings.HasPrefix(descriptor, "true") && !strings.HasPrefix(descriptor, "false") {
		return descriptor
	}
	return `"` + descriptor + `"`
}

// sealYarn1 edits a yarn.lock of format v1. The workspace links a package to
// its siblings and writes no entry for them, so the only entries to move are
// the ones that exist because a sibling resolved from the registry: the
// descriptors "<name>@<specifier>" in the key of an entry, where a release
// replaced the specifier.
func sealYarn1(lock []byte, in sealInput) ([]byte, error) {
	moved := descriptorMoves(in.renames)
	lines := bytes.SplitAfter(lock, []byte("\n"))
	for i, line := range lines {
		head, ok := strings.CutSuffix(strings.TrimSuffix(string(line), "\n"), ":")
		if !ok || strings.HasPrefix(head, " ") || strings.HasPrefix(head, "#") {
			continue
		}
		keys := strings.Split(head, ", ")
		changed := false
		for j, k := range keys {
			if r, ok := moved[strings.Trim(k, `"`)]; ok {
				keys[j], changed = yarn1Key(r.name+"@"+r.new), true
			}
		}
		if changed {
			lines[i] = []byte(strings.Join(keys, ", ") + ":\n")
		}
	}
	return bytes.Join(lines, nil), nil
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
// writes in some places of a lockfile and leaves out of others.
func berryDescriptor(d string) string {
	return strings.Replace(d, "@npm:", "@", 1)
}

// sealBerry edits a yarn.lock of berry. The entry of a workspace package is
// the one whose resolution is "<name>@workspace:<dir>", and it holds the
// specifiers of its requirements: berry writes a semver range there as
// "npm:<range>" among the dependencies, and as it is among the peer
// dependencies. The entry records "0.0.0-use.local" whatever version the
// manifest names, so it does not move with a release.
//
// The key of an entry lists the descriptors that resolve to it, sorted. A
// descriptor a release moves a requirement to joins the key of the sibling's
// workspace entry, and the one it moves from stays for as long as another
// entry depends on it. An entry left without a descriptor goes.
func sealBerry(lock []byte, in sealInput) ([]byte, error) {
	d, err := parseYAML(lock)
	if err != nil {
		return nil, err
	}
	keys, vals := entries(d.top)
	var edits []edit
	moved := map[string]rename{}
	used := map[string]bool{}
	siblings := make([]string, len(keys))
	for i := range keys {
		dir, workspace := "", false
		if resolution := get(vals[i], "resolution"); resolution != nil {
			var name string
			if name, dir, workspace = strings.Cut(resolution.Value, "@workspace:"); workspace {
				siblings[i] = name
			}
		}
		for _, section := range berrySections {
			names, specs := entries(get(vals[i], section))
			for j, name := range names {
				value := specs[j].Value
				n := slices.IndexFunc(in.renames, func(r rename) bool {
					return workspace && r.dir == dir && r.name == name.Value && r.old == strings.TrimPrefix(value, "npm:")
				})
				if n >= 0 {
					r := in.renames[n]
					if section == "dependencies" {
						moved[berryDescriptor(name.Value+"@"+value)] = r
					}
					value = strings.TrimSuffix(value, r.old) + r.new
					edits = append(edits, berryReplace(d, specs[j], value))
				}
				if section == "dependencies" {
					used[berryDescriptor(name.Value+"@"+value)] = true
				}
			}
		}
	}
	added := map[string][]string{}
	for _, key := range keys {
		for _, t := range strings.Split(key.Value, ", ") {
			if r, ok := moved[berryDescriptor(t)]; ok {
				added[r.name] = append(added[r.name], strings.TrimSuffix(t, r.old)+r.new)
			}
		}
	}
	for i, key := range keys {
		old := strings.Split(key.Value, ", ")
		tokens := slices.DeleteFunc(slices.Clone(old), func(t string) bool {
			_, ok := moved[berryDescriptor(t)]
			return ok && !used[berryDescriptor(t)]
		})
		tokens = append(tokens, added[siblings[i]]...)
		slices.Sort(tokens)
		tokens = slices.Compact(tokens)
		slices.Sort(old)
		switch {
		case len(tokens) == 0:
			edits = append(edits, edit{at: berryEntry(d, keys, i)})
		case !slices.Equal(old, tokens):
			edits = append(edits, berryReplace(d, key, strings.Join(tokens, ", ")))
		}
	}
	return apply(lock, edits), nil
}

// berryEntry is the span of the entry of the i-th key, the blank line before
// it included. A first entry is __metadata, which no release empties.
func berryEntry(d *yamlDoc, keys []*yaml.Node, i int) span {
	end := len(d.data)
	if i+1 < len(keys) {
		end = d.lines[keys[i+1].Line-1] - 1
	}
	return span{d.lines[keys[i].Line-1] - 1, end}
}
