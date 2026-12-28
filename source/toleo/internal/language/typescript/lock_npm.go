package typescript

import (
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
// without an error, whatever the requirement says. The packages only the copy
// required stay as extraneous entries, as in the lockfile npm install writes when
// it drops the copy.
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
	// The first entry is the root package, which is no copy.
	for i := 1; i < len(entries); i++ {
		if slices.ContainsFunc(copies, func(c string) bool {
			return entries[i].key == c || strings.HasPrefix(entries[i].key, c+"/")
		}) {
			edits = append(edits, edit{at: span{entries[i-1].val.end, entries[i].val.end}})
		}
	}
	return apply(lock, edits), nil
}
