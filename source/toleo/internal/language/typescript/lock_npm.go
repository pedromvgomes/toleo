package typescript

import (
	"fmt"
	"path"
	"strings"
)

// sealNPM edits a package-lock.json. The entry of a workspace package is
// packages["<dir>"], with the root package at "", and it holds the package's
// version and its requirements' specifiers.
//
// A requirement that excluded its sibling's version resolved to a registry copy
// in a node_modules at or above "<dir>". The copy goes, with every entry below
// it, when a release moves the requirement, which then resolves to the workspace
// link at node_modules/<name>: npm ci installs a copy left there without an
// error, whatever the requirement says. The packages only the copy required stay
// in the lockfile, as npm install leaves them when it drops the copy. A copy that
// something else needs is an error, as [strandedNPM] says.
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
	versions := map[string]string{}
	for _, u := range in.units {
		versions[u.name] = u.version
		if v, ok := lookup(entry(u.dir), "version"); ok {
			if cur, ok := stringValue(lock, v.val); ok && cur != u.version {
				edits = append(edits, stringEdit(v.val, u.version))
			}
		}
	}
	index := map[string]int{}
	for i, e := range entries {
		index[e.key] = i
	}
	moved, copies := map[span]bool{}, map[string]bool{}
	for _, r := range in.renames {
		fields := entry(r.dir)
		for _, section := range dependencySections {
			if d, ok := lookup(child(lock, fields, section), r.name); ok {
				if cur, ok := stringValue(lock, d.val); ok && cur == r.old {
					edits = append(edits, edit{at: d.val, text: quote(r.new)})
					moved[d.val] = true
					for dir := r.dir; ; dir = path.Dir(dir) {
						at := path.Join(dir, "node_modules", r.name)
						if _, link := lookup(entry(at), "link"); link {
							break
						}
						if _, ok := index[at]; ok {
							copies[at] = true
						}
						if dir == "." {
							break
						}
					}
				}
			}
		}
	}
	if stranded := strandedNPM(lock, entries, index, copies, moved, versions); len(stranded) > 0 {
		return nil, fmt.Errorf("the release drops a registry copy that installed packages still need: %s; "+
			"in a change before the release, require the workspace's version where the copy is, "+
			"run npm install and npm dedupe, and update what npm ls reports as invalid", strings.Join(stranded, "; "))
	}
	// The first entry is the root package, which is no copy.
	for i := 1; i < len(entries); i++ {
		for at := range copies {
			if strings.HasPrefix(entries[i].key+"/", at+"/") {
				edits = append(edits, edit{at: span{entries[i-1].val.end, entries[i].val.end}})
			}
		}
	}
	return apply(lock, edits), nil
}

// strandedNPM describes the requirements that resolve to one of copies and
// exclude the version of the workspace package that takes its place, which npm ci
// can install for them without an error. No edit of the lockfile suits them all:
// npm resolves no tree for a peer dependency in such a conflict, and installs
// nothing nested below a local directory.
//
// It follows the requirements from the workspace's packages and the local
// directories, visiting an entry once, so a package that only a copy required is
// not held to its own requirement on the copy. The moved requirements hold the
// new version.
func strandedNPM(lock []byte, entries []member, index map[string]int, copies map[string]bool, moved map[span]bool, versions map[string]string) []string {
	var needed, out []string
	for _, e := range entries {
		if !strings.Contains(e.key, "node_modules/") {
			needed = append(needed, e.key)
		}
	}
	seen := map[string]bool{}
	for n := 0; n < len(needed); n++ {
		key := needed[n]
		if seen[key] {
			continue
		}
		seen[key] = true
		fields := members(lock, entries[index[key]].val.start)
		for _, section := range dependencySections {
			for _, d := range child(lock, fields, section) {
				at := resolveNPM(index, key, d.key)
				if at != "" && !copies[at] {
					needed = append(needed, at)
				}
				if spec, _ := stringValue(lock, d.val); copies[at] && !moved[d.val] && !holdsNPM(spec, versions[d.key]) {
					out = append(out, fmt.Sprintf("%s requires %s %q, which excludes %s, and resolves to %s", key, d.key, spec, versions[d.key], at))
				}
			}
		}
	}
	return out
}

// resolveNPM returns the key of the entry that a requirement on name of the
// package at key resolves to, by node's walk up the directories, and "" when
// there is none.
func resolveNPM(index map[string]int, key, name string) string {
	for dir := key; ; dir = path.Dir(dir) {
		at := path.Join(dir, "node_modules", name)
		if _, ok := index[at]; ok {
			return at
		}
		if dir == "." {
			return ""
		}
	}
}

// holdsNPM reports whether the requirement spec holds version. One that is not a
// range, such as an alias or a URL, holds only the copy it resolved to.
func holdsNPM(spec, version string) bool {
	r, ok := parseRange(spec)
	return linksAnything(spec, managerNPM) || ok && r.admits(version)
}
