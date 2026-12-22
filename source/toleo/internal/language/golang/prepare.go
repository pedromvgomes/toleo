package golang

import (
	"bytes"
	"errors"
	"io/fs"

	"golang.org/x/mod/module"

	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/guard"
	"github.com/pedromvgomes/toleo/internal/language"
	"github.com/pedromvgomes/toleo/internal/modrewrite"
	"github.com/pedromvgomes/toleo/internal/workspace"
)

// Prepare starts the preparation of one release of the Go modules among
// req.Units. A module whose distribution Go does not support is left out.
func (Stages) Prepare(req language.PrepareRequest) (language.Session, error) {
	return &session{
		cfg:     req.Config,
		units:   supported(req.Units),
		run:     req.Run,
		getenv:  req.Getenv,
		tempDir: req.TempDir,
		files:   req.Files,
		tracked: req.Tracked,
		sums:    map[string][]byte{},
		hashes:  map[module.Version]string{},
	}, nil
}

// session is one release of Go modules. It holds the go.sum files tidy left and
// the go.sum hashes of the levels sealed so far.
type session struct {
	cfg   config.Config
	units []language.Unit
	// run runs the go command, getenv reads its environment and tempDir is
	// where its temporary directories are made, the system's when empty.
	run     language.CmdRunner
	getenv  func(string) string
	tempDir string
	// files lists the files of a directory the release commit holds, nil when
	// every file of the tree does.
	files func(dir string) ([]string, error)
	// tracked reports whether a file is tracked at the release base, nil when none is.
	tracked func(path string) bool

	// sums holds, by unit directory, the go.sum tidy left, for the units whose
	// go.sum has a line of a planned version: only those lines are rewritten.
	sums   map[string][]byte
	hashes map[module.Version]string
}

// Pin sets every require of a releasing module in the go.mod files of the
// releasing modules to its planned version, then tidies each releasing module,
// one distributed as assets included (see [session.tidy]). A module distributed
// as assets has no go.sum lines, so a require of it keeps its version, and a
// releasing module that requires one cannot be tidied.
func (s *session) Pin(staged fs.FS) ([]language.Change, error) {
	if len(s.units) == 0 {
		return nil, nil
	}
	ws, err := workspace.Load(staged, s.cfg)
	if err != nil {
		return nil, err
	}
	planned := map[string]string{}
	for _, u := range s.units {
		planned[u.Name] = u.Version
	}
	rewrites, err := modrewrite.Rewrite(staged, ws, planned, guard.Unpinned(*ws))
	if err != nil {
		return nil, err
	}
	out := make([]language.Change, len(rewrites))
	for i, c := range rewrites {
		out[i] = language.Change(c)
	}
	out, err = s.tidy(staged, ws, out)
	if err != nil {
		return nil, err
	}
	return s.workReplaces(staged, out)
}

// goWork is the workspace file at the repository root.
const goWork = "go.work"

// workReplaces appends the change that adds a versioned replace of each releasing module the go
// command resolves to a tracked go.work, so a workspace build resolves the planned versions no tag
// carries yet. A go.work that is untracked, absent or already holds them changes nothing.
func (s *session) workReplaces(staged fs.FS, changes []language.Change) ([]language.Change, error) {
	if s.tracked == nil || !s.tracked(goWork) {
		return changes, nil
	}
	before, err := fs.ReadFile(staged, goWork)
	if errors.Is(err, fs.ErrNotExist) {
		return changes, nil
	}
	if err != nil {
		return nil, err
	}
	var replaces []modrewrite.WorkReplace
	for _, u := range resolvable(s.units) {
		replaces = append(replaces, modrewrite.WorkReplace{Path: u.Name, Version: u.Version, Dir: u.Dir})
	}
	after, err := modrewrite.AddWorkReplaces(before, replaces)
	if err != nil {
		return nil, err
	}
	if bytes.Equal(before, after) {
		return changes, nil
	}
	return append(changes, language.Change{File: goWork, Before: before, After: after}), nil
}
