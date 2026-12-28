package typescript

// sealNPM edits a package-lock.json. The entry of a workspace package is
// packages["<dir>"], with the root package at "", and it holds the package's
// version and its requirements' specifiers.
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
	for _, r := range in.renames {
		fields := entry(r.dir)
		for _, section := range dependencySections {
			if d, ok := lookup(child(lock, fields, section), r.name); ok {
				if cur, ok := stringValue(lock, d.val); ok && cur == r.old {
					edits = append(edits, edit{at: d.val, text: quote(r.new)})
				}
			}
		}
	}
	return apply(lock, edits), nil
}
