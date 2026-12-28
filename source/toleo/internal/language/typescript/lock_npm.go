package typescript

import (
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
// in the lockfile, as npm install leaves them when it drops the copy. Another
// package that resolved to the copy gets the workspace link too, as it does from
// npm install; [unmetByNPM] tells when it excludes the version.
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
	copies := map[string]bool{}
	for _, r := range in.renames {
		fields := entry(r.dir)
		for _, section := range dependencySections {
			if d, ok := lookup(child(lock, fields, section), r.name); ok {
				if cur, ok := stringValue(lock, d.val); ok && cur == r.old {
					edits = append(edits, edit{at: d.val, text: quote(r.new)})
					for dir := r.dir; ; dir = path.Dir(dir) {
						at := path.Join(dir, "node_modules", r.name)
						if _, link := lookup(entry(at), "link"); link {
							break
						}
						if _, ok := lookup(entries, at); ok {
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

// unmetNPM is a requirement of the package at key of a package-lock.json that
// excludes the workspace package in dir, which it resolves to. spec is empty for
// a specifier that is no version range, since a URL can hold credentials.
type unmetNPM struct{ key, dir, spec string }

// unmetByNPM lists the requirements that after leaves on a workspace package
// they exclude and that held what they resolved to in before, the same
// package-lock.json as the release found it. npm ci installs such a tree without
// an error, and refuses it only for a requirement of a local directory.
//
// It follows the requirements from the workspace's packages and the other local
// directories, visiting an entry once, so an entry that nothing requires is not
// judged.
func unmetByNPM(before, after []byte) []unmetNPM {
	old, now := readNPM(before), readNPM(after)
	var out []unmetNPM
	var needed []string
	for key := range now.entries {
		if !strings.Contains(key, "node_modules/") {
			needed = append(needed, key)
		}
	}
	seen := map[string]bool{}
	for n := 0; n < len(needed); n++ {
		key := needed[n]
		if seen[key] {
			continue
		}
		seen[key] = true
		for _, section := range dependencySections {
			for _, d := range child(now.lock, now.entries[key], section) {
				at := now.resolve(key, d.key)
				if at == "" {
					continue
				}
				needed = append(needed, at)
				spec, _ := stringValue(now.lock, d.val)
				dir, version := now.installed(at)
				wasDir, was := old.installed(old.resolve(key, d.key))
				if dir == "" || holdsNPM(spec, dir, version) || !holdsNPM(spec, wasDir, was) {
					continue
				}
				if _, ok := parseRange(spec); !ok {
					spec = ""
				}
				out = append(out, unmetNPM{key: key, dir: dir, spec: spec})
			}
		}
	}
	return out
}

// npmLock is a package-lock.json with the fields of its entries by key.
type npmLock struct {
	lock    []byte
	entries map[string][]member
}

// readNPM reads a package-lock.json that [parse] accepts.
func readNPM(lock []byte) npmLock {
	out := npmLock{lock: lock, entries: map[string][]member{}}
	for _, e := range child(lock, members(lock, 0), "packages") {
		out.entries[e.key] = members(lock, e.val.start)
	}
	return out
}

// resolve returns the key of the entry that a requirement on name of the
// package at key resolves to, and "" when there is none. It walks up the
// directories as npm does, which ends at the root package, and for a key outside
// it, such as "../x" or "/x", at the last directory the key names.
func (l npmLock) resolve(key, name string) string {
	for dir := key; ; dir = path.Dir(dir) {
		at := path.Join(dir, "node_modules", name)
		if _, ok := l.entries[at]; ok {
			return at
		}
		if path.Dir(dir) == dir || path.Base(dir) == ".." {
			return ""
		}
	}
}

// installed returns the version of the package at key, and the directory it is
// linked from, empty for a package that is no link.
func (l npmLock) installed(key string) (dir, version string) {
	str := func(key, field string) string {
		e, ok := lookup(l.entries[key], field)
		if !ok {
			return ""
		}
		s, _ := stringValue(l.lock, e.val)
		return s
	}
	if _, link := lookup(l.entries[key], "link"); link {
		dir = str(key, "resolved")
		key = dir
	}
	return dir, str(key, "version")
}

// holdsNPM reports whether the requirement spec holds a package of version,
// linked from dir unless that is empty. A specifier that is no range, such as an
// alias, a tag or a URL, holds the copy npm installed for it and no link.
func holdsNPM(spec, dir, version string) bool {
	r, ok := parseRange(spec)
	return linksAnything(spec, managerNPM) || ok && r.admits(version) || !ok && dir == ""
}
