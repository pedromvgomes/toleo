package typescript

// pnpmSections are the sections of a pnpm importer that list requirements.
var pnpmSections = []string{"dependencies", "devDependencies", "optionalDependencies"}

// sealPNPM edits a pnpm-lock.yaml. The entry of a workspace package is
// importers["<dir>"], with the root package at ".", and each of its
// requirements records the specifier its manifest holds. The specifier of an
// entry is moved only when it is the one the release replaced.
func sealPNPM(lock []byte, in sealInput) ([]byte, error) {
	d, err := parseYAML(lock)
	if err != nil {
		return nil, err
	}
	importers := get(d.top, "importers")
	var edits []edit
	for _, r := range in.renames {
		importer := get(importers, r.dir)
		for _, section := range pnpmSections {
			if specifier := get(get(get(importer, section), r.name), "specifier"); specifier != nil && specifier.Value == r.old {
				edits = append(edits, d.replace(specifier, r.new))
			}
		}
		if specifier := get(get(importer, "specifiers"), r.name); specifier != nil && specifier.Value == r.old {
			edits = append(edits, d.replace(specifier, r.new))
		}
	}
	return apply(lock, edits), nil
}
