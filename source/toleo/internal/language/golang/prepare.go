package golang

import (
	"io/fs"

	"golang.org/x/mod/module"

	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/gosum"
	"github.com/pedromvgomes/toleo/internal/guard"
	"github.com/pedromvgomes/toleo/internal/language"
	"github.com/pedromvgomes/toleo/internal/modrewrite"
	"github.com/pedromvgomes/toleo/internal/workspace"
)

// Prepare starts the preparation of one release of the Go modules among
// req.Units. A module whose distribution Go does not support is left out.
func (Stages) Prepare(req language.PrepareRequest) (language.Session, error) {
	return &session{
		fsys:    req.FS,
		cfg:     req.Config,
		units:   supported(req.Units),
		run:     req.Run,
		getenv:  req.Getenv,
		tempDir: req.TempDir,
		files:   req.Files,
		entries: map[string]gosum.Entry{},
	}, nil
}

// session is one release of Go modules. It holds the go.sum hashes of the
// levels sealed so far.
type session struct {
	fsys  fs.FS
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

	ws       *workspace.Workspace
	entries  map[string]gosum.Entry
	required []module.Version
}

// Pin sets every require of a releasing module in the go.mod files of the
// releasing modules to its planned version, then tidies each releasing module
// the go command resolves (see [session.tidy]). A module distributed as assets
// has no go.sum lines, so a require of it keeps its version, and a releasing
// module that requires one cannot be tidied.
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
	return s.tidy(staged, ws, out)
}
