package typescript

import (
	"cmp"
	"path"
	"slices"
	"strings"
)

// sealNPM edits a package-lock.json. The entry of a workspace package is
// packages["<dir>"], with the root package at "", and it holds the package's
// version and its requirements' specifiers.
//
// A requirement that excluded its sibling's version resolved to a registry copy
// at packages["<dir>/node_modules/<name>"]. The copy goes, with every entry
// below it, when a release moves the requirement, which then resolves to the
// workspace link at node_modules/<name>: npm ci installs a copy left there
// without an error, whatever the requirement says. An installed package that
// resolved to the copy too and excludes the workspace's version gets the copy
// below itself, as [nested] works out. The packages only the copy required stay
// as extraneous entries, as in the lockfile npm install writes when it drops
// the copy.
func sealNPM(lock []byte, in sealInput) ([]byte, error) {
	top, err := parse(lock)
	if err != nil {
		return nil, err
	}
	entries := child(lock, top, "packages")
	entry := func(dir string) []member {
		if dir == "." {
			dir = ""
		}
		return child(lock, entries, dir)
	}
	var edits []edit
	for _, u := range in.units {
		if v, ok := lookup(entry(u.dir), "version"); ok {
			if cur, ok := stringValue(lock, v.val); ok && cur != u.version {
				edits = append(edits, stringEdit(v.val, u.version))
			}
		}
	}
	var copies []string
	for _, r := range in.renames {
		fields := entry(r.dir)
		for _, section := range dependencySections {
			if d, ok := lookup(child(lock, fields, section), r.name); ok {
				if cur, ok := stringValue(lock, d.val); ok && cur == r.old {
					edits = append(edits, edit{at: d.val, text: quote(r.new)})
					at := path.Join(r.dir, "node_modules", r.name)
					if _, link := lookup(child(lock, entries, at), "link"); !link {
						copies = append(copies, at)
					}
				}
			}
		}
	}
	if len(copies) == 0 {
		return apply(lock, edits), nil
	}
	// The first entry is the root package, which is no copy.
	dropped := func(i int) bool {
		return i > 0 && slices.ContainsFunc(copies, func(c string) bool {
			return strings.HasPrefix(entries[i].key+"/", c+"/")
		})
	}
	added := nested(lock, entries, dropped, in.units)
	// Each added entry goes before the first one npm sorts after it.
	for i := 1; i <= len(entries); i++ {
		var text string
		for len(added) > 0 && (i == len(entries) || compareNPM(added[0].key, entries[i].key) < 0) {
			a := added[0]
			raw := string(lock[entries[a.from-1].val.end:entries[a.from].val.end])
			text += strings.Replace(raw, quote(entries[a.from].key), quote(a.key), 1)
			added = added[1:]
		}
		at := span{entries[i-1].val.end, entries[i-1].val.end}
		if i < len(entries) && dropped(i) {
			at.end = entries[i].val.end
		}
		if text != "" || at.start < at.end {
			edits = append(edits, edit{at: at, text: text})
		}
	}
	return apply(lock, edits), nil
}

// placement is an entry of an edited package-lock.json: its key, and the index
// of the entry it holds in the lockfile as it was.
type placement struct {
	key  string
	from int
}

// nested returns the entries to add, in npm's order, so that no installed
// package reaches a version it excludes once the dropped entries are gone. A
// requirement that resolves to another entry than it did, one whose version it
// excludes, gets the entry it had, with every entry below that one, in the
// node_modules of the package that requires it. An added entry is a package like
// any other: its own requirements are held to the same rule from its new place.
//
// The requirements of the workspace's packages are the release's to move, so
// only entries in a node_modules are looked at.
func nested(lock []byte, entries []member, dropped func(int) bool, units []sealUnit) []placement {
	before, after := map[string]int{}, map[string]int{}
	var all []placement
	for i, e := range entries {
		before[e.key] = i
		if !dropped(i) {
			after[e.key] = i
			all = append(all, placement{e.key, i})
		}
	}
	kept := len(all)
	// An entry comes before those below it, which resolve to what it is given.
	for n := 0; n < len(all); n++ {
		p := all[n]
		if !strings.Contains(p.key, "node_modules/") {
			continue
		}
		fields := members(lock, entries[p.from].val.start)
		for _, section := range dependencySections {
			for _, d := range child(lock, fields, section) {
				was, now := resolveNPM(before, entries[p.from].key, d.key), resolveNPM(after, p.key, d.key)
				spec, _ := stringValue(lock, d.val)
				if was < 1 || now == was || now >= 0 && holdsNPM(spec, versionNPM(lock, entries, now, units)) {
					continue
				}
				for i, e := range entries {
					if below, ok := strings.CutPrefix(e.key+"/", entries[was].key+"/"); ok {
						key := path.Join(p.key, "node_modules", d.key, below)
						after[key] = i
						all = append(all, placement{key, i})
					}
				}
			}
		}
	}
	added := all[kept:]
	slices.SortFunc(added, func(a, b placement) int { return compareNPM(a.key, b.key) })
	return added
}

// resolveNPM returns the entry that a requirement on name of the package at key
// resolves to, by node's walk up the directories, and -1 when there is none.
func resolveNPM(entries map[string]int, key, name string) int {
	for dir := key; ; dir = path.Dir(dir) {
		if i, ok := entries[path.Join(dir, "node_modules", name)]; ok {
			return i
		}
		if dir == "." {
			return -1
		}
	}
}

// versionNPM returns the version of the i-th entry, which for a link to a
// releasing package is the planned one. A link to any other package has none.
func versionNPM(lock []byte, entries []member, i int, units []sealUnit) string {
	fields := members(lock, entries[i].val.start)
	value := func(key string) string {
		v, _ := lookup(fields, key)
		s, _ := stringValue(lock, v.val)
		return s
	}
	if u := slices.IndexFunc(units, func(u sealUnit) bool { return u.dir == value("resolved") }); u >= 0 {
		return units[u].version
	}
	return value("version")
}

// holdsNPM reports whether the requirement spec of an installed package holds
// version. One that is not a range, such as an alias or a URL, holds only the
// entry it resolved to.
func holdsNPM(spec, version string) bool {
	r, ok := parseRange(spec)
	return linksAnything(spec, managerNPM) || ok && r.admits(version)
}

// orderNPM lists the ASCII characters of a path as npm sorts them, by the
// English collation. It holds no others, which sort first here.
const orderNPM = "_-,;:!?.'()@*/&#%+=~$0123456789abcdefghijklmnopqrstuvwxyz"

// compareNPM compares two keys of a package-lock.json as npm sorts them.
func compareNPM(a, b string) int {
	rank := func(x, y byte) int {
		return cmp.Compare(strings.IndexByte(orderNPM, x), strings.IndexByte(orderNPM, y))
	}
	return slices.CompareFunc([]byte(strings.ToLower(a)), []byte(strings.ToLower(b)), rank)
}
