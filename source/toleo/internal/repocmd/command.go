package repocmd

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"go.vipengele.org/cli/spec"

	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/git"
	"github.com/pedromvgomes/toleo/internal/github"
	"github.com/pedromvgomes/toleo/internal/output"
	"github.com/pedromvgomes/toleo/internal/pipeline"
	"github.com/pedromvgomes/toleo/internal/platform"
	"github.com/pedromvgomes/toleo/internal/platform/githubactions"
	"github.com/pedromvgomes/toleo/internal/prompt"
	"github.com/pedromvgomes/toleo/internal/workspace"
)

const (
	// Name is the name of the command group.
	Name = "repo"
	// CheckName is the command of the JSON envelope of "toleo repo check".
	CheckName = "repo check"
	// SyncName is the command of the JSON envelope of "toleo repo sync".
	SyncName = "repo sync"
	// CodeConfig is the error code of a configuration that is missing or invalid.
	CodeConfig = "config"
	// CodeDrift is the error code of a check that finds a file to write.
	CodeDrift = "drift"
	// CodeWorkspace is the error code of a workspace whose manifests cannot be loaded or whose
	// modules the pipeline cannot name. It is never drift: the rendering needs the workspace.
	CodeWorkspace = "workspace"
	// CodeRepository is the error code of a repository that neither the CI platform nor the
	// origin remote names.
	CodeRepository = "repository"
	// CodeConfirm is the error code of a sync whose overwrite of a drifted managed file nobody
	// confirmed: no terminal to ask on and no --yes.
	CodeConfirm = "confirm"
)

// The changes sync makes to a file.
const (
	// ChangeCreate writes a file that does not exist.
	ChangeCreate = "create"
	// ChangeUpdate rewrites a managed file that drifted.
	ChangeUpdate = "update"
)

// Remote is the remote whose URL names the repository when the CI platform does not.
const Remote = "origin"

// YesFlag confirms overwriting a drifted managed file.
var YesFlag = spec.BoolFlag("yes", "overwrite drifted managed files without asking")

// FS is the repository the commands work on, rooted at its root: read as an [fs.FS] and written
// through WriteFile.
type FS interface {
	fs.FS
	// WriteFile replaces the content of the slash-separated file name with data, creating the
	// file and its parent directories when they do not exist.
	WriteFile(name string, data []byte) error
}

// DirFS returns the [FS] of the directory root on the local disk.
func DirFS(root string) FS {
	return dirFS{FS: os.DirFS(root), root: root}
}

type dirFS struct {
	fs.FS
	root string
}

// WriteFile writes the file under the root, readable by everyone, as a committed workflow is.
func (d dirFS) WriteFile(name string, data []byte) error {
	path := filepath.Join(d.root, filepath.FromSlash(name))
	// #nosec G301 -- .github/workflows is committed and read by GitHub.
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	// #nosec G306 -- a workflow is committed and read by GitHub and other tools.
	return os.WriteFile(path, data, 0o644)
}

// Deps are the seams of the commands. A zero field takes the production default, bar SigningKey.
type Deps struct {
	// SigningKey is the minisign public key, as its base64 key line, the install action verifies
	// release archives against: the key every toleo binary trusts.
	SigningKey string
	// Renderer renders the pipeline. Nil means [githubactions.Renderer].
	Renderer platform.Renderer
	// Platform is the CI platform the command runs in. Nil means GitHub Actions, read through
	// the environment of the invocation.
	Platform platform.Platform
	// Run runs git, which names the repository by its origin remote. Nil means the git binary.
	Run git.Runner
	// FS opens the repository at dir. Nil means [DirFS].
	FS func(dir string) FS
	// Prompter returns the Prompter that confirms an overwrite. Nil means [prompt.New].
	Prompter func(isTTY bool, answers prompt.ScriptedAnswers) prompt.Prompter
}

// workDir returns the directory the invocation runs in.
func workDir(inv *spec.Invocation) string {
	if inv.Env.WorkDir == "" {
		return "."
	}
	return inv.Env.WorkDir
}

func (d Deps) fs(inv *spec.Invocation) FS {
	dir := workDir(inv)
	if d.FS == nil {
		return DirFS(dir)
	}
	return d.FS(dir)
}

func (d Deps) renderer() platform.Renderer {
	if d.Renderer == nil {
		return githubactions.Renderer{}
	}
	return d.Renderer
}

func (d Deps) platform(lookupEnv func(string) (string, bool)) platform.Platform {
	if d.Platform == nil {
		return githubactions.New(lookupEnv)
	}
	return d.Platform
}

func (d Deps) run() git.Runner {
	if d.Run == nil {
		return git.RunGit
	}
	return d.Run
}

func (d Deps) prompter(inv *spec.Invocation) prompt.Prompter {
	newPrompter := d.Prompter
	if newPrompter == nil {
		newPrompter = prompt.New
	}
	return newPrompter(inv.Env.IsTerminal(spec.Stdin), prompt.ScriptedAnswers{Yes: YesFlag.Get(inv)})
}

// FileReport is one file of a report.
type FileReport struct {
	// Path is relative to the repository root.
	Path string `json:"path"`
	// Status is the file's state before any write.
	Status Status `json:"status"`
	// Kind is [platform.ModeManaged] or [platform.ModeScaffold].
	Kind platform.Mode `json:"kind"`
}

// CheckReport is the data of "toleo repo check" in its JSON envelope.
type CheckReport struct {
	// Compliant is true when no file needs writing.
	Compliant bool `json:"compliant"`
	// Files are every rendered file, sorted by path.
	Files []FileReport `json:"files"`
}

// SyncReport is the data of "toleo repo sync" in its JSON envelope.
type SyncReport struct {
	// DryRun is true when nothing was written.
	DryRun bool `json:"dry_run"`
	// Files are every rendered file, sorted by path, with its state before the sync.
	Files []FileReport `json:"files"`
	// Changes are the files written, or in a dry run the files that would be. It is empty when
	// every file matches or the overwrite was declined.
	Changes []Change `json:"changes"`
	// Declined is true when the overwrite of a drifted managed file was asked and refused, and
	// nothing was written.
	Declined bool `json:"declined"`
}

// Change is one file sync writes.
type Change struct {
	Path string `json:"path"`
	// Change is [ChangeCreate] or [ChangeUpdate].
	Change string `json:"change"`
}

// Command returns the "repo" command group, holding "sync" and "check", run in the working
// directory of its invocation.
func Command(d Deps) *spec.Command {
	return &spec.Command{
		Name:    Name,
		Summary: "Generate the release pipeline's workflows from .toleo.yaml and its modules",
		Description: "Render the workflows of the release pipeline, a chain of build, tag, ship and\n" +
			"announce jobs for each module, from .toleo.yaml and the dependencies between the\n" +
			"modules. The workflow and the action that installs toleo are managed: toleo owns\n" +
			"their content and rewrites it when it drifts. The build, ship and validate workflows\n" +
			"are the repository's own stages: toleo creates each once and never changes it again.",
		Commands: []*spec.Command{syncCommand(d), checkCommand(d)},
	}
}

func checkCommand(d Deps) *spec.Command {
	return &spec.Command{
		Name:    "check",
		Summary: "Report the pipeline workflows that differ from .toleo.yaml",
		Description: "Render the pipeline workflows and compare them with the working tree. A managed\n" +
			"file is ok when it matches, drifted when it differs and missing when it is absent; a\n" +
			"scaffold is ok when it exists and names the scaffold contract the workflow calls it\n" +
			"by, and outdated when it names another or none. Exit non-zero when any file is not ok.",
		Flags: []spec.Flag{output.JSONFlag},
		Run: func(_ context.Context, inv *spec.Invocation) error {
			p := output.PrinterFor(inv)
			results, err := load(d, inv, d.fs(inv))
			if err != nil {
				return p.PrintError(CheckName, err)
			}
			rep := CheckReport{Compliant: true, Files: reports(results)}
			need, sync := 0, false
			var outdated []string
			for _, r := range results {
				switch {
				case r.Status == StatusOK:
					continue
				case r.NeedsWrite():
					sync = true
				default:
					outdated = append(outdated, r.Problem())
				}
				rep.Compliant = false
				need++
			}
			if err := p.Print(CheckName, rep, rep.human); err != nil {
				return err
			}
			if rep.Compliant {
				return nil
			}
			msg := fmt.Sprintf("%d of %d file(s) need changing", need, len(results))
			if sync {
				msg += ": run `toleo repo sync`"
			}
			for _, o := range outdated {
				msg += "; " + o
			}
			return &output.Error{Code: CodeDrift, Message: msg}
		},
	}
}

func syncCommand(d Deps) *spec.Command {
	return &spec.Command{
		Name:    "sync",
		Summary: "Write the pipeline workflows .toleo.yaml renders",
		Description: "Create every missing pipeline file and rewrite a drifted managed file.\n" +
			"A scaffold is created once and never overwritten. Overwriting a drifted managed file\n" +
			"is confirmed on the terminal, or with --yes when standard input is not one.\n" +
			"With --dry-run, print what would be written instead of writing it.",
		Flags: []spec.Flag{YesFlag, output.DryRunFlag, output.JSONFlag},
		Run: func(_ context.Context, inv *spec.Invocation) error {
			p := output.PrinterFor(inv)
			rep, err := runSync(d, inv)
			if err != nil {
				return p.PrintError(SyncName, err)
			}
			return p.Print(SyncName, rep, rep.human)
		},
	}
}

// load renders the pipeline of the configuration and the workspace in fsys and compares it with
// fsys.
func load(d Deps, inv *spec.Invocation, fsys fs.FS) ([]Result, error) {
	cfg, err := config.Load(fsys)
	if err != nil {
		return nil, &output.Error{Code: CodeConfig, Message: err.Error()}
	}
	ws, err := workspace.Load(fsys, cfg)
	if err != nil {
		return nil, &output.Error{Code: CodeWorkspace, Message: err.Error()}
	}
	return d.Drift(workDir(inv), inv.Env.LookupEnv, fsys, cfg, ws)
}

// Drift renders the pipeline of the workspace ws, loaded under cfg from the repository in dir, and
// compares it with fsys, returning every rendered file with its status. A workspace the pipeline
// cannot name and a rendering that fails are errors, never drift. lookupEnv reads the
// environment the CI platform reports the repository through.
func (d Deps) Drift(dir string, lookupEnv func(string) (string, bool), fsys fs.FS, cfg config.Config, ws *workspace.Workspace) ([]Result, error) {
	model, err := pipeline.FromWorkspace(cfg, ws)
	if err != nil {
		return nil, &output.Error{Code: CodeWorkspace, Message: err.Error()}
	}
	repository, err := d.repository(dir, lookupEnv)
	if err != nil {
		return nil, err
	}
	files, err := d.renderer().Render(model, platform.RenderInput{SigningKey: d.SigningKey, Repository: repository.String()})
	if err != nil {
		return nil, err
	}
	return Diff(fsys, files)
}

// repository returns the repository the pipeline belongs to, as owner/name: the one the CI
// platform reports, else the one the URL of the origin remote points to in dir.
func (d Deps) repository(dir string, lookupEnv func(string) (string, bool)) (github.Repo, error) {
	hint, _ := d.platform(lookupEnv).Repository()
	repo, err := github.ResolveRepo(hint, func() (string, error) {
		out, err := d.run()(dir, "remote", "get-url", Remote)
		return strings.TrimSpace(string(out)), err
	})
	switch {
	case err != nil && hint != "":
		return github.Repo{}, &output.Error{Code: CodeRepository, Message: fmt.Sprintf(
			"the CI platform reports %q as the repository, which is not owner/name (%s)", hint, githubactions.RepositoryVar)}
	case err != nil:
		return github.Repo{}, &output.Error{Code: CodeRepository, Message: fmt.Sprintf(
			"cannot tell which repository the pipeline belongs to: the CI platform reports none (%s) and the %s remote names none: %v",
			githubactions.RepositoryVar, Remote, err)}
	}
	return repo, nil
}

// runSync writes, through the effects of inv, every file that needs writing, once an overwrite of a
// drifted managed file is confirmed. A dry run asks nothing.
func runSync(d Deps, inv *spec.Invocation) (SyncReport, error) {
	fsys := d.fs(inv)
	results, err := load(d, inv, fsys)
	if err != nil {
		return SyncReport{}, err
	}
	eff := output.EffectsFor(inv)
	_, dry := eff.(*output.DryRun)
	rep := SyncReport{DryRun: dry, Files: reports(results), Changes: []Change{}}
	var drifted []string
	for _, r := range results {
		if r.Status == StatusDrifted {
			drifted = append(drifted, r.Path)
		}
	}
	if len(drifted) > 0 && !dry {
		ok, err := d.prompter(inv).Confirm(fmt.Sprintf("Overwrite %s with what %s renders?", strings.Join(drifted, ", "), config.FileName))
		if err != nil {
			return SyncReport{}, &output.Error{Code: CodeConfirm, Message: err.Error()}
		}
		if !ok {
			rep.Declined = true
			return rep, nil
		}
	}
	for _, r := range results {
		if !r.NeedsWrite() {
			continue
		}
		change := ChangeCreate
		if r.Status == StatusDrifted {
			change = ChangeUpdate
		}
		err := eff.Do(change+" "+r.Path, func() error {
			if err := fsys.WriteFile(r.Path, r.Want); err != nil {
				return fmt.Errorf("write %s: %w", r.Path, err)
			}
			return nil
		})
		if err != nil {
			return SyncReport{}, err
		}
		rep.Changes = append(rep.Changes, Change{Path: r.Path, Change: change})
	}
	return rep, nil
}

// reports returns the file reports of results.
func reports(results []Result) []FileReport {
	out := make([]FileReport, len(results))
	for i, r := range results {
		out[i] = FileReport{Path: r.Path, Status: r.Status, Kind: r.Mode}
	}
	return out
}

// human prints the summary and every file with its status.
func (r CheckReport) human(w io.Writer) error {
	var b strings.Builder
	need := 0
	for _, f := range r.Files {
		if f.Status != StatusOK {
			need++
		}
	}
	if need == 0 {
		fmt.Fprintf(&b, "All %d file(s) match.\n", len(r.Files))
	} else {
		fmt.Fprintf(&b, "%d of %d file(s) need changing:\n", need, len(r.Files))
	}
	for _, f := range r.Files {
		fmt.Fprintf(&b, "  %-8s %s (%s)\n", f.Status, f.Path, f.Kind)
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// outdated reports whether a scaffold of the report names another contract than the rendering.
func (r SyncReport) outdated() bool {
	for _, f := range r.Files {
		if f.Status == StatusOutdated {
			return true
		}
	}
	return false
}

// human prints the files written. A dry run has printed each write as it was planned.
func (r SyncReport) human(w io.Writer) error {
	var b strings.Builder
	switch {
	case r.Declined:
		b.WriteString("Nothing written: the overwrite was declined.\n")
	case len(r.Changes) == 0 && !r.outdated():
		fmt.Fprintf(&b, "All %d file(s) match.\n", len(r.Files))
	case !r.DryRun:
		for _, c := range r.Changes {
			// "create" and "update" both take "d" for their past tense.
			fmt.Fprintf(&b, "%sd %s\n", c.Change, c.Path)
		}
	}
	for _, f := range r.Files {
		if f.Status == StatusOutdated {
			fmt.Fprintf(&b, "%s is outdated: sync never rewrites a scaffold, so update it by hand to the current scaffold contract\n", f.Path)
		}
	}
	_, err := io.WriteString(w, b.String())
	return err
}
