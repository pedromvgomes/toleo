package typescript

import (
	"bytes"
	"regexp"
	"strings"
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

// berryNoVersion is the version a workspace entry records when its manifest has
// none.
const berryNoVersion = "0.0.0-use.local"

// berrySections are the sections of a workspace entry of yarn berry that list
// requirements.
var berrySections = []string{"dependencies", "peerDependencies"}

// sealBerry edits a yarn.lock of berry. The entry of a workspace package is
// keyed by the descriptor "<name>@workspace:<dir>", and holds the package's
// version and the specifiers of its requirements. A descriptor
// "<name>@<specifier>" or "<name>@npm:<specifier>" in any key, which names
// the workspace package among the descriptors that resolve to it, follows the
// specifier a release replaced.
func sealBerry(lock []byte, in sealInput) ([]byte, error) {
	d, err := parseYAML(lock)
	if err != nil {
		return nil, err
	}
	moved := descriptorMoves(in.renames)
	versions := map[string]string{}
	dirs := map[string]string{}
	for _, u := range in.units {
		versions[u.name+"@workspace:"+u.dir] = u.version
		dirs[u.name+"@workspace:"+u.dir] = u.dir
	}
	keys, vals := entries(d.top)
	var edits []edit
	for i, key := range keys {
		tokens := strings.Split(key.Value, ", ")
		changed := false
		dir := ""
		for j, t := range tokens {
			if r, ok := moved[strings.Replace(t, "@npm:", "@", 1)]; ok {
				tokens[j], changed = r.name+"@"+r.new, true
				if strings.Contains(t, "@npm:") {
					tokens[j] = r.name + "@npm:" + r.new
				}
			}
			if v, ok := versions[t]; ok {
				dir = dirs[t]
				if cur := get(vals[i], "version"); cur != nil && cur.Value != berryNoVersion && cur.Value != v {
					edits = append(edits, d.replace(cur, v))
				}
			}
		}
		if changed {
			edits = append(edits, d.replace(key, strings.Join(tokens, ", ")))
		}
		for _, r := range in.renames {
			if r.dir != dir || dir == "" {
				continue
			}
			for _, section := range berrySections {
				if spec := get(get(vals[i], section), r.name); spec != nil && spec.Value == r.old {
					edits = append(edits, d.replace(spec, r.new))
				}
			}
		}
	}
	return apply(lock, edits), nil
}
