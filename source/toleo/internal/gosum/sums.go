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

// AddTo records e's two hashes in hashes under the module and version fields of the
// go.sum lines that carry them.
func (e Entry) AddTo(hashes map[module.Version]string) {
	hashes[module.Version{Path: e.Module, Version: e.Version}] = e.ZipHash
	hashes[module.Version{Path: e.Module, Version: e.Version + goModSuffix}] = e.ModHash
}

// RewriteSums returns goSum with the hash of every line that hashes names replaced by that
// one, hashes being keyed as [Entry.AddTo] records them.
//
// It inserts and removes no line, since which lines a go.sum holds is for go mod tidy to
// decide: a line for a version the module graph leaves out makes `go mod tidy -diff` fail.
// Every other line, malformed ones included, is kept byte for byte.
func RewriteSums(goSum []byte, hashes map[module.Version]string) []byte {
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
