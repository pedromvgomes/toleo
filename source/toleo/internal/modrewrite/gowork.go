package modrewrite

import (
	"fmt"

	"golang.org/x/mod/modfile"
)

// WorkReplace is a versioned replace of a releasing module by its directory, which lets a
// workspace build resolve a planned version no tag carries yet.
type WorkReplace struct {
	// Path is the module path, a /vN suffix included.
	Path string
	// Version is the planned version.
	Version string
	// Dir is the module's directory, slash-separated and relative to the go.work.
	Dir string
}

// AddWorkReplaces returns the go.work content with a `replace <path> <version> => ./<dir>` for
// each of replaces. A replace of the same path and version is set to that directory, so adding
// twice changes nothing; every other byte is left as it is.
func AddWorkReplaces(work []byte, replaces []WorkReplace) ([]byte, error) {
	return editWork(work, func(f *modfile.WorkFile) {
		for _, r := range replaces {
			dir := "./" + r.Dir
			if r.Dir == "." {
				dir = "./"
			}
			// AddReplace and DropReplace of a WorkFile return nil whatever they are given.
			_ = f.AddReplace(r.Path, r.Version, dir, "")
		}
	})
}

// RemoveWorkReplaces returns the go.work content without the replaces of the path and version
// of each of replaces, the ones [AddWorkReplaces] writes.
func RemoveWorkReplaces(work []byte, replaces []WorkReplace) ([]byte, error) {
	return editWork(work, func(f *modfile.WorkFile) {
		for _, r := range replaces {
			_ = f.DropReplace(r.Path, r.Version)
		}
	})
}

func editWork(work []byte, edit func(*modfile.WorkFile)) ([]byte, error) {
	f, err := modfile.ParseWork("go.work", work, nil)
	if err != nil {
		return nil, fmt.Errorf("go.work: %w", err)
	}
	edit(f)
	return modfile.Format(f.Syntax), nil
}
