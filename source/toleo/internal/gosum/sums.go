package gosum

import (
	"strings"

	"golang.org/x/mod/module"
)

// goModSuffix ends the version field of a go.sum line that hashes only the go.mod.
const goModSuffix = "/go.mod"

// Entry is a planned version of a workspace module and its two go.sum hashes, as Hashes
// returns them: ZipHash for the "<Version>" line and ModHash for the "<Version>/go.mod"
// line.
type Entry struct {
	Module, Version, ZipHash, ModHash string
}

// RewriteSums returns goSum with the hash of every line that names the version of an entry
// replaced by that entry's: ZipHash on a "<Module> <Version>" line and ModHash on a
// "<Module> <Version>/go.mod" line.
//
// It inserts and removes no line, since which lines a go.sum holds is for go mod tidy to
// decide: a line for a version the module graph leaves out makes `go mod tidy -diff` fail.
// Every other line, malformed ones included, is kept byte for byte.
func RewriteSums(goSum []byte, entries []Entry) []byte {
	hashes := make(map[module.Version]string, 2*len(entries))
	for _, e := range entries {
		hashes[module.Version{Path: e.Module, Version: e.Version}] = e.ZipHash
		hashes[module.Version{Path: e.Module, Version: e.Version + goModSuffix}] = e.ModHash
	}
	lines := strings.Split(string(goSum), "\n")
	for i, l := range lines {
		f := strings.Fields(l)
		if len(f) != 3 {
			continue
		}
		if h, ok := hashes[module.Version{Path: f[0], Version: f[1]}]; ok {
			lines[i] = f[0] + " " + f[1] + " " + h
		}
	}
	return []byte(strings.Join(lines, "\n"))
}
