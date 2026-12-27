package repocmd

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"strconv"

	"github.com/pedromvgomes/toleo/internal/config"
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
	// StatusOutdated is a scaffold that exists and names a scaffold contract that is not accepted,
	// or none. Its owner brings it up to date by hand: sync never writes it.
	StatusOutdated Status = "outdated"
)

// Result is one file compared with disk.
type Result struct {
	Path   string
	Status Status
	Mode   platform.Mode
	// Want is the rendered content.
	Want []byte
	// Contract is the scaffold contract version the rendering names, and Have the one the file on
	// disk names, zero when HaveNamed is false. They are set only for a scaffold that exists.
	Contract  int
	Have      int
	HaveNamed bool
}

// NeedsWrite reports whether sync writes the file.
func (r Result) NeedsWrite() bool { return r.Status == StatusMissing || r.Status == StatusDrifted }

// Problem says what is wrong with the file and what puts it right, and is empty for a file that
// is [StatusOK].
func (r Result) Problem() string {
	switch r.Status {
	case StatusDrifted:
		return fmt.Sprintf("%s differs from what %s renders: run `toleo repo sync`", r.Path, config.FileName)
	case StatusMissing:
		return fmt.Sprintf("%s is missing: run `toleo repo sync`", r.Path)
	case StatusOutdated:
		have := "none"
		if r.HaveNamed {
			have = strconv.Itoa(r.Have)
		}
		return fmt.Sprintf("scaffold %s names scaffold contract %s but toleo accepts contracts %d to %d: update it by hand to contract %d and set its %s line, since sync never rewrites a scaffold",
			r.Path, have, platform.MinScaffoldContract, r.Contract, r.Contract, platform.ContractLine())
	}
	return ""
}

// Diff compares files with what fsys holds. A scaffold that exists is [StatusOK] whatever its
// content, since it holds the repository's own stage, bar the one line that names the contract it
// follows: when its rendering names a contract and the file names none, or one older than
// [platform.MinScaffoldContract] or newer than the rendering's, it is [StatusOutdated].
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
		case f.Mode == platform.ModeScaffold:
			want, named := platform.ReadContract(f.Content)
			have, haveNamed := platform.ReadContract(got)
			if named && (!haveNamed || have < platform.MinScaffoldContract || have > want) {
				r.Status = StatusOutdated
				r.Contract, r.Have, r.HaveNamed = want, have, haveNamed
			}
		}
		results = append(results, r)
	}
	return results, nil
}
