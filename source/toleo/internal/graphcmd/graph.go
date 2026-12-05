// Package graphcmd implements "toleo graph", which shows the workspace: its
// modules, their module paths, the edges between them and the dependency level
// each module releases at. It reads the configuration and every go.mod and
// writes nothing.
package graphcmd

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"strings"

	"go.vipengele.org/cli/spec"

	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/output"
	"github.com/pedromvgomes/toleo/internal/workspace"
)

const (
	// Name is the command's name, and the command of its JSON envelope.
	Name = "graph"
	// CodeConfig is the error code of a configuration that is missing or
	// invalid.
	CodeConfig = "config"
	// CodeWorkspace is the error code of a workspace that cannot be ordered:
	// an unreadable go.mod, a bump_on entry that is not a dependency, or a
	// dependency cycle.
	CodeWorkspace = "workspace"
)

// Result is the data of "toleo graph" in its JSON envelope.
type Result struct {
	// Modules are ordered by level, then by directory.
	Modules []Module `json:"modules"`
	// Levels lists the directories of the modules at each level, in order.
	Levels [][]string `json:"levels"`
}

// Module is one workspace module.
type Module struct {
	// Path is the module's directory relative to the repository root.
	Path string `json:"path"`
	// Module is the module path from the go.mod.
	Module string `json:"module"`
	// Go is the go directive's value, omitted when go.mod has none.
	Go string `json:"go,omitempty"`
	// Toolchain is the tool the module's stages need, omitted when they need
	// none.
	Toolchain *Toolchain `json:"toolchain,omitempty"`
	// TagPrefix precedes the version in the module's tag names.
	TagPrefix string `json:"tag_prefix"`
	// Language is the language the module is declared in.
	Language string `json:"language"`
	// Distribution is how the module's releases reach their consumers.
	Distribution string `json:"distribution"`
	// Level is the module's dependency level; level 0 depends on no other
	// workspace module.
	Level int `json:"level"`
	// Requires are the module's direct workspace dependencies, ordered by
	// directory. It is empty, never null, when there are none.
	Requires []Require `json:"requires"`
}

// Toolchain is a tool a module's stages need.
type Toolchain struct {
	// Name identifies the tool, such as "go".
	Name string `json:"name"`
	// Version is the version of the tool the module asks for.
	Version string `json:"version"`
}

// Require is one direct dependency of a workspace module.
type Require struct {
	// Path is the dependency's directory relative to the repository root.
	Path string `json:"path"`
	// Version is the version the require directive names.
	Version string `json:"version"`
	// BumpOn is true when a release of the dependency forces a patch release
	// of the requiring module.
	BumpOn bool `json:"bump_on"`
}

// Command returns the "graph" command, run in the working directory of its
// invocation.
func Command() *spec.Command {
	return &spec.Command{
		Name:    Name,
		Summary: "Show the workspace modules, their dependencies and levels",
		Description: "Show every module of .toleo.yaml with its module path, the workspace modules it\n" +
			"requires and its dependency level. A dependency marked bump_on forces a patch\n" +
			"release of the module when it releases.",
		Flags: []spec.Flag{output.JSONFlag},
		Run: func(_ context.Context, inv *spec.Invocation) error {
			p := output.PrinterFor(inv)
			res, err := build(os.DirFS(workDir(inv)))
			if err != nil {
				return p.PrintError(Name, err)
			}
			return p.Print(Name, res, res.human)
		},
	}
}

// workDir is the directory of the invocation, the working directory of the
// process when the environment names none.
func workDir(inv *spec.Invocation) string {
	if inv.Env.WorkDir == "" {
		return "."
	}
	return inv.Env.WorkDir
}

// build loads the workspace of fsys and describes it.
func build(fsys fs.FS) (Result, error) {
	cfg, err := config.Load(fsys)
	if err != nil {
		return Result{}, &output.Error{Code: CodeConfig, Message: err.Error()}
	}
	ws, err := workspace.Load(fsys, cfg)
	if err == nil {
		err = ws.Validate()
	}
	var levels [][]*workspace.Module
	if err == nil {
		levels, err = ws.Levels()
	}
	if err != nil {
		return Result{}, &output.Error{Code: CodeWorkspace, Message: err.Error()}
	}
	return describe(ws, levels), nil
}

// describe returns the [Result] of ws, whose modules sit in levels.
func describe(ws *workspace.Workspace, levels [][]*workspace.Module) Result {
	res := Result{Modules: []Module{}, Levels: make([][]string, len(levels))}
	for n, level := range levels {
		res.Levels[n] = make([]string, len(level))
		for i, m := range level {
			res.Levels[n][i] = m.Dir
			res.Modules = append(res.Modules, describeModule(ws, m, n))
		}
	}
	return res
}

func describeModule(ws *workspace.Workspace, m *workspace.Module, level int) Module {
	bump := map[*workspace.Module]bool{}
	for _, b := range ws.BumpOn(m) {
		bump[b] = true
	}
	out := Module{
		Path:         m.Dir,
		Module:       m.Name,
		Go:           m.GoVersion,
		TagPrefix:    m.Config.TagPrefix,
		Language:     m.Config.Language,
		Distribution: m.Config.Distribution,
		Level:        level,
		Requires:     []Require{},
	}
	if t := m.Toolchain; t != nil {
		out.Toolchain = &Toolchain{Name: t.Name, Version: t.Version}
	}
	// The first require directive of a path names the version, and every
	// workspace dependency has one.
	versions := map[string]string{}
	for _, r := range m.Requires {
		if _, ok := versions[r.Path]; !ok {
			versions[r.Path] = r.Version
		}
	}
	for _, dep := range ws.Dependencies(m) {
		out.Requires = append(out.Requires, Require{Path: dep.Dir, Version: versions[dep.Name], BumpOn: bump[dep]})
	}
	return out
}

// human prints one block per level: its modules, each followed by the
// workspace modules it requires, a bump_on dependency marked.
func (r Result) human(w io.Writer) error {
	var b strings.Builder
	byDir := map[string]Module{}
	for _, m := range r.Modules {
		byDir[m.Path] = m
	}
	for n, level := range r.Levels {
		if n > 0 {
			b.WriteString("\n")
		}
		fmt.Fprintf(&b, "level %d\n", n)
		for _, dir := range level {
			m := byDir[dir]
			fmt.Fprintf(&b, "  %s (%s)\n", m.Path, m.Module)
			for _, q := range m.Requires {
				mark := ""
				if q.BumpOn {
					mark = " [bump_on]"
				}
				fmt.Fprintf(&b, "    requires %s %s%s\n", q.Path, q.Version, mark)
			}
		}
	}
	_, err := io.WriteString(w, b.String())
	return err
}
