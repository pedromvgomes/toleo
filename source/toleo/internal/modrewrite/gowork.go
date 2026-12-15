package modrewrite

import (
	"fmt"
	"slices"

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

// Target is the directory the replace points at, as [AddWorkReplaces] writes it: `./<dir>`, or
// `./` for the go.work's own directory.
func (r WorkReplace) Target() string {
	if r.Dir == "." {
		return "./"
	}
	return "./" + r.Dir
}

// AddWorkReplaces returns the go.work content with a `replace <path> <version> => ./<dir>` for
// each of replaces. A replace of the same path and version is set to that directory, so adding
// twice changes nothing. A go.work that already holds the replaces is returned unchanged; one that
// gains a replace is reformatted canonically.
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

// RemoveWorkReplaces returns the go.work content without the replaces [AddWorkReplaces] writes
// for replaces: those of an entry's path and version that point at its [WorkReplace.Target] with
// no version. A replace of the same path and version that points elsewhere is kept. A go.work that lacks them is returned
// unchanged; one that loses a replace is reformatted canonically.
func RemoveWorkReplaces(work []byte, replaces []WorkReplace) ([]byte, error) {
	return editWork(work, func(f *modfile.WorkFile) {
		for _, have := range slices.Clone(f.Replace) {
			if slices.ContainsFunc(replaces, func(r WorkReplace) bool {
				return r.Path == have.Old.Path && r.Version == have.Old.Version &&
					have.New.Version == "" && have.New.Path == r.Target()
			}) {
				_ = f.DropReplace(have.Old.Path, have.Old.Version)
			}
		}
	})
}

func editWork(work []byte, edit func(*modfile.WorkFile)) ([]byte, error) {
	f, err := modfile.ParseWork("go.work", work, nil)
	if err != nil {
		return nil, fmt.Errorf("go.work: %w", err)
	}
	before := replaceSet(f)
	edit(f)
	if slices.Equal(before, replaceSet(f)) {
		return work, nil
	}
	return modfile.Format(f.Syntax), nil
}

// replaceSet lists the replaces of f as comparable strings, in file order.
func replaceSet(f *modfile.WorkFile) []string {
	set := make([]string, 0, len(f.Replace))
	for _, r := range f.Replace {
		set = append(set, r.Old.Path+" "+r.Old.Version+" => "+r.New.Path+" "+r.New.Version)
	}
	return set
}
