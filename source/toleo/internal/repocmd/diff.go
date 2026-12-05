package repocmd

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"

	"github.com/pedromvgomes/toleo/internal/platform"
)

// Status is the state of one rendered file on disk.
type Status string

const (
	// StatusOK is a managed file that matches its rendering, or a scaffold that exists.
	StatusOK Status = "ok"
	// StatusDrifted is a managed file whose content differs from its rendering.
	StatusDrifted Status = "drifted"
	// StatusMissing is a file that does not exist.
	StatusMissing Status = "missing"
)

// Result is one file compared with disk.
type Result struct {
	Path   string
	Status Status
	Mode   platform.Mode
	// Want is the rendered content.
	Want []byte
}

// NeedsWrite reports whether sync writes the file.
func (r Result) NeedsWrite() bool { return r.Status != StatusOK }

// Diff compares files with what fsys holds. A scaffold that exists is [StatusOK] whatever its
// content: it holds the repository's own stage, which no rendering describes.
func Diff(fsys fs.FS, files []platform.File) ([]Result, error) {
	results := make([]Result, 0, len(files))
	for _, f := range files {
		r := Result{Path: f.Path, Mode: f.Mode, Want: f.Content, Status: StatusOK}
		got, err := fs.ReadFile(fsys, f.Path)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			r.Status = StatusMissing
		case err != nil:
			return nil, fmt.Errorf("read %s: %w", f.Path, err)
		case f.Mode == platform.ModeManaged && !bytes.Equal(got, f.Content):
			r.Status = StatusDrifted
		}
		results = append(results, r)
	}
	return results, nil
}
