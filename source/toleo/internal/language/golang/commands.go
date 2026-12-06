package golang

import (
	"context"
	"fmt"
	"io"
	"path/filepath"

	"go.vipengele.org/cli/spec"

	"github.com/pedromvgomes/toleo/internal/git"
	"github.com/pedromvgomes/toleo/internal/output"
)

// ExportName is the command of the JSON envelope of "toleo go mirror export".
const ExportName = "go mirror export"

var (
	// ModuleFlag names the directory of the module to export.
	ModuleFlag = spec.StringFlag("module", "the directory of the Go module to export, relative to the repository root")
	// CommitFlag names the release commit.
	CommitFlag = spec.StringFlag("commit", "the release commit to export from, instead of the last commit that touched the plan; it must be one")
	// OutFlag names the directory the module's files are written to.
	OutFlag = spec.StringFlag("out", "the empty directory to write the module's files to, created when it does not exist")
)

// Commands returns the commands only Go modules have: the "go" group, which
// the app mounts at the root, holding the "mirror" group and its "export".
func Commands() []*spec.Command {
	return commands(git.RunGit)
}

// commands returns the "go" group, whose commands run git through run.
func commands(run git.Runner) []*spec.Command {
	return []*spec.Command{{
		Name:    "go",
		Summary: "Commands of Go modules",
		Description: "Commands only Go modules have. A release itself runs through the commands every\n" +
			"language shares; these serve the steps around it that only Go needs.",
		Commands: []*spec.Command{{
			Name:    "mirror",
			Summary: "Serve a Go module through a mirror repository",
			Description: "A Go module whose import path points at a mirror, a repository holding the module\n" +
				"at its root, is resolved from that mirror. The mirror must hold, at each version,\n" +
				"exactly the files whose hashes toleo recorded for the release.",
			Commands: []*spec.Command{exportCommand(run)},
		}},
	}}
}

func exportCommand(run git.Runner) *spec.Command {
	return &spec.Command{
		Name:    "export",
		Summary: "Write the files of a module's planned release for its mirror",
		Description: "Write into --out the files of the module zip toleo hashed for the module's release\n" +
			"in .toleo/release.yaml: the module directory at the release commit, the last commit\n" +
			"that touched the plan (or --commit), under the go command's zip rules, plus the repository root's\n" +
			"LICENSE when the directory has none. Files are read through git archive, never from\n" +
			"the working tree, and their modes are not carried. Refuse when the directory's tree\n" +
			"at the release commit is not the one the plan recorded, or when .gitattributes makes\n" +
			"the archived go.mod differ from the one git stores. A module the plan does not\n" +
			"release writes nothing, unless --commit names the release commit, which then must\n" +
			"be one and release it. With --dry-run, write nothing and report the hashes.",
		Flags: []spec.Flag{ModuleFlag, OutFlag, CommitFlag, output.DryRunFlag, output.JSONFlag},
		Run: func(_ context.Context, inv *spec.Invocation) error {
			p := output.PrinterFor(inv)
			dir := workDir(inv)
			out := OutFlag.Get(inv)
			if out != "" && !filepath.IsAbs(out) {
				out = filepath.Join(dir, out)
			}
			eff := output.EffectsFor(inv)
			rep, err := export(git.NewWithRunner(dir, run), run, exportOptions{
				Dir: dir, Module: ModuleFlag.Get(inv), Out: out, Commit: CommitFlag.Get(inv), Effects: eff,
			})
			if err != nil {
				return p.PrintError(ExportName, err)
			}
			rep.Out = OutFlag.Get(inv)
			return p.Print(ExportName, rep, rep.human)
		},
	}
}

// workDir returns the directory the invocation runs in.
func workDir(inv *spec.Invocation) string {
	if inv.Env.WorkDir == "" {
		return "."
	}
	return inv.Env.WorkDir
}

// human prints what was written, or would be, and the go.sum lines of the
// exported version.
func (e Export) human(w io.Writer) error {
	var err error
	switch {
	case !e.Released:
		_, err = fmt.Fprintf(w, "The release plan does not release %s; nothing written.\n", e.Path)
	default:
		verb := "Wrote"
		if e.DryRun {
			verb = "Would write"
		}
		_, err = fmt.Fprintf(w, "%s %s@%s to %s\n  %s %s %s\n  %s %s/go.mod %s\n", verb, e.Module, e.Version, e.Out,
			e.Module, e.Version, e.Sum, e.Module, e.Version, e.GoModSum)
	}
	return err
}
