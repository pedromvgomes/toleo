// Package initcmd implements "modyard init", which prepares a repository for
// modyard: it writes a .modyard.yaml listing every Go module when the
// repository has none, the go.work that joins the configured modules, and the
// .gitignore lines that keep go.work and go.work.sum out of git.
//
// Once the configuration exists and .gitignore carries its lines, init writes
// no tracked file: go.work is ignored by git and regenerated on every run.
package initcmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"go/version"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"go.vipengele.org/cli/spec"
	"go.yaml.in/yaml/v3"
	"golang.org/x/mod/modfile"

	"github.com/vipengele/modyard/internal/config"
	"github.com/vipengele/modyard/internal/output"
	"github.com/vipengele/modyard/internal/workspace"
)

const (
	// Name is the command's name, and the command of its JSON envelope.
	Name = "init"
	// WorkFileName is the workspace file init writes at the repository root.
	WorkFileName = "go.work"
	// GitignoreName is the ignore file init keeps the workspace files out of
	// git with.
	GitignoreName = ".gitignore"
	// ToolkitName is the agentic toolkit manifest init reads for its hint and
	// never writes.
	ToolkitName = ".agentic-toolkit.yaml"
	// StackEntry is the agentic toolkit stack that teaches agents to release
	// with modyard.
	StackEntry = "github.com/vipengele/modyard.git/agentic/stacks/modyard.yaml"
	// CodeNoModules is the error code of a repository without a go.mod to
	// configure.
	CodeNoModules = "no-modules"
)

// The modes of a run, as [Result.Mode] reports them.
const (
	// ModeApply writes every file that is out of date.
	ModeApply = "apply"
	// ModeDryRun writes nothing and prints what it would write.
	ModeDryRun = "dry-run"
	// ModeCheck writes nothing and fails when any file is out of date.
	ModeCheck = "check"
)

// The changes an [Action] makes to its file.
const (
	// ChangeCreate writes a file that does not exist.
	ChangeCreate = "create"
	// ChangeUpdate rewrites a file whose content differs.
	ChangeUpdate = "update"
)

// CheckFlag is the --check flag: report the files that are out of date and
// fail when there is any, writing none.
var CheckFlag = spec.BoolFlag("check", "exit non-zero when a file is out of date, writing none")

// gitignoreLines are the entries .gitignore needs, anchored to the root as
// go.work and go.work.sum are.
var gitignoreLines = []string{"/" + WorkFileName, "/" + WorkFileName + ".sum"}

// configHeader opens a generated .modyard.yaml.
const configHeader = `# modyard configuration: the Go modules of this repository that modyard
# versions, releases and tags. Each module takes the defaults unless its entry
# says otherwise. Written by "modyard init", which never rewrites it.
`

// workHeader opens every go.work init writes.
const workHeader = `// Written by "modyard init" from .modyard.yaml. Run it again rather than
// editing this file: every run rewrites it.`

// Result is the data of "modyard init" in its JSON envelope.
type Result struct {
	// Mode is [ModeApply], [ModeDryRun] or [ModeCheck].
	Mode string `json:"mode"`
	// Actions are the files that change, in the order init writes them: the
	// writes made in [ModeApply] and the writes needed otherwise. It is empty,
	// never null, when every file is up to date.
	Actions []Action `json:"actions"`
	// Hint is advice about the agentic toolkit manifest, empty when there is
	// none to give.
	Hint string `json:"hint,omitempty"`
}

// Action is one file init writes.
type Action struct {
	// File is the file's path relative to the repository root.
	File string `json:"file"`
	// Change is [ChangeCreate] or [ChangeUpdate].
	Change string `json:"change"`
}

// FS is the repository init works on, rooted at the repository root: read as
// an [fs.FS] and written through WriteFile.
type FS interface {
	fs.FS
	// WriteFile replaces the content of the slash-separated file name with
	// data, creating the file when it does not exist.
	WriteFile(name string, data []byte) error
}

// DirFS returns the [FS] of the directory root on the local disk. An empty
// root is the working directory of the process.
func DirFS(root string) FS {
	if root == "" {
		root = "."
	}
	return dirFS{FS: os.DirFS(root), root: root}
}

type dirFS struct {
	fs.FS
	root string
}

// WriteFile writes the file under the root. An existing file keeps its mode; a
// new file is readable and writable by its owner only.
func (d dirFS) WriteFile(name string, data []byte) error {
	path := filepath.Join(d.root, filepath.FromSlash(name))
	mode := os.FileMode(0o600)
	if info, err := os.Stat(path); err == nil {
		mode = info.Mode().Perm()
	}
	return os.WriteFile(path, data, mode)
}

// Command returns the "init" command, run in the working directory of its
// invocation.
func Command() *spec.Command {
	return &spec.Command{
		Name:    Name,
		Summary: "Write .modyard.yaml, go.work and the .gitignore lines they need, or create the GitHub App with --app",
		Description: "Write a .modyard.yaml listing every Go module of the repository when it has none,\n" +
			"a go.work using every configured module at the highest go version among them, and\n" +
			"the /go.work and /go.work.sum lines of .gitignore. An existing .modyard.yaml is\n" +
			"never changed, and a file already up to date is not rewritten.\n\n" +
			"With --release, write none of them and instead set up the environment in which a\n" +
			"release builds its modules as consumers will: GOWORK=off, and the planned versions\n" +
			"of .modyard/release.yaml served by a local module proxy. The environment is appended\n" +
			"to the file GITHUB_ENV names, or printed as export lines when it is unset.\n\n" +
			"With --app, write none of them and instead create the GitHub App modyard releases\n" +
			"with: modyard opens GitHub in the browser to create the App, then to install it on\n" +
			"the repository, and stores the App id and private key as repository secrets. The\n" +
			"private key stays in memory and reaches GitHub sealed. --dry-run prints the App\n" +
			"manifest and the steps, and contacts nothing.",
		Flags: []spec.Flag{
			output.JSONFlag, output.DryRunFlag, CheckFlag, ReleaseFlag, ProxyDirFlag,
			AppFlag, OrgFlag, TimeoutFlag, AppIDSecretFlag, PrivateKeySecretFlag,
		},
		FlagGroups: []spec.FlagGroup{
			{Kind: spec.MutuallyExclusive, Flags: []string{output.DryRunFlag.Name(), CheckFlag.Name()}},
			{Kind: spec.MutuallyExclusive, Flags: []string{ReleaseFlag.Name(), CheckFlag.Name()}},
			{Kind: spec.MutuallyExclusive, Flags: []string{AppFlag.Name(), CheckFlag.Name()}},
			{Kind: spec.MutuallyExclusive, Flags: []string{AppFlag.Name(), ReleaseFlag.Name()}},
			{Kind: spec.MutuallyExclusive, Flags: []string{AppFlag.Name(), ProxyDirFlag.Name()}},
		},
		Run: func(ctx context.Context, inv *spec.Invocation) error {
			if AppFlag.Get(inv) || appFlagsSet(inv) {
				return runApp(ctx, inv, osAppDeps())
			}
			if ReleaseFlag.Get(inv) || ProxyDirFlag.IsSet(inv) {
				return runRelease(inv, osReleaseDeps())
			}
			return run(inv, DirFS(inv.Env.WorkDir))
		},
	}
}

// run brings fsys up to date in the mode the flags of inv select and prints
// the result. Under --check, a file out of date fails the run after the result
// is printed.
func run(inv *spec.Invocation, fsys FS) error {
	p := output.PrinterFor(inv)
	mode, eff := ModeApply, output.EffectsFor(inv)
	switch {
	case CheckFlag.Get(inv):
		w := inv.Env.Stdout
		if p.JSON() {
			w = inv.Env.Stderr
		}
		mode, eff = ModeCheck, output.NewDryRun(w)
	case output.DryRunFlag.Get(inv):
		mode = ModeDryRun
	}
	res, err := apply(fsys, eff)
	if err != nil {
		return p.PrintError(Name, err)
	}
	res.Mode = mode
	if err := p.Print(Name, res, res.human); err != nil {
		return err
	}
	if mode != ModeCheck || len(res.Actions) == 0 {
		return nil
	}
	files := make([]string, len(res.Actions))
	for i, a := range res.Actions {
		files[i] = a.File
	}
	err = fmt.Errorf("out of date: %s", strings.Join(files, ", "))
	if p.JSON() {
		// The envelope already lists the files; the exit code is the failure.
		return spec.Reported(err)
	}
	return err
}

// human prints the files written in [ModeApply]; the other modes have printed
// each write as it was planned. The hint follows.
func (r Result) human(w io.Writer) error {
	var b strings.Builder
	if len(r.Actions) == 0 {
		b.WriteString("everything is up to date\n")
	}
	if r.Mode == ModeApply {
		for _, a := range r.Actions {
			// "create" and "update" both take "d" for their past tense.
			fmt.Fprintf(&b, "%sd %s\n", a.Change, a.File)
		}
	}
	if r.Hint != "" {
		fmt.Fprintf(&b, "hint: %s\n", r.Hint)
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// apply writes, through eff, every file of fsys that is out of date: the
// configuration when there is none, go.work, and .gitignore.
func apply(fsys FS, eff output.Effects) (Result, error) {
	res := Result{Actions: []Action{}}
	cfg, err := config.Load(fsys)
	if config.IsNotFound(err) {
		var data []byte
		if data, err = generateConfig(fsys); err != nil {
			return res, err
		}
		if cfg, err = config.Parse(data); err != nil {
			return res, err
		}
		err = res.put(fsys, eff, config.FileName, nil, false, data)
	}
	if err != nil {
		return res, err
	}
	ws, err := workspace.Load(fsys, cfg)
	if err != nil {
		return res, err
	}
	work, err := workFile(ws)
	if err == nil {
		err = res.putIfChanged(fsys, eff, WorkFileName, work)
	}
	if err != nil {
		return res, err
	}
	ignore, ignoreExists, err := readOptional(fsys, GitignoreName)
	if err != nil {
		return res, err
	}
	if err := res.put(fsys, eff, GitignoreName, ignore, ignoreExists, withGitignoreLines(ignore)); err != nil {
		return res, err
	}
	toolkit, toolkitExists, err := readOptional(fsys, ToolkitName)
	if err != nil {
		return res, err
	}
	if toolkitExists && !bytes.Contains(toolkit, []byte(StackEntry)) {
		res.Hint = fmt.Sprintf("add %s to the stacks of %s to teach agents to release with modyard", StackEntry, ToolkitName)
	}
	return res, nil
}

// readOptional returns the content of name and whether it exists. A missing
// file is no error.
func readOptional(fsys fs.FS, name string) ([]byte, bool, error) {
	data, err := fs.ReadFile(fsys, name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, fmt.Errorf("read %s: %w", name, err)
	}
	return data, true, nil
}

// putIfChanged writes data to name unless the file already holds it.
func (r *Result) putIfChanged(fsys FS, eff output.Effects, name string, data []byte) error {
	old, exists, err := readOptional(fsys, name)
	if err != nil {
		return err
	}
	return r.put(fsys, eff, name, old, exists, data)
}

// put writes data to name through eff and records the action, unless the file
// exists holding old and old is data already.
func (r *Result) put(fsys FS, eff output.Effects, name string, old []byte, exists bool, data []byte) error {
	change := ChangeCreate
	if exists {
		if bytes.Equal(old, data) {
			return nil
		}
		change = ChangeUpdate
	}
	r.Actions = append(r.Actions, Action{File: name, Change: change})
	return eff.Do(change+" "+name, func() error {
		if err := fsys.WriteFile(name, data); err != nil {
			return fmt.Errorf("write %s: %w", name, err)
		}
		return nil
	})
}

// generateConfig returns a configuration listing the directory of every go.mod
// in fsys, sorted, with every option at its default.
func generateConfig(fsys fs.FS) ([]byte, error) {
	dirs, err := workspace.Scan(fsys, nil)
	if err != nil {
		return nil, fmt.Errorf("scan for go.mod files: %w", err)
	}
	if len(dirs) == 0 {
		return nil, &output.Error{Code: CodeNoModules, Message: "no go.mod found in the repository"}
	}
	var b strings.Builder
	b.WriteString(configHeader)
	fmt.Fprintf(&b, "version: %d\nmodules:\n", config.SchemaVersion)
	for _, d := range dirs {
		fmt.Fprintf(&b, "  - path: %s\n", yamlScalar(d))
	}
	return []byte(b.String()), nil
}

// yamlScalar returns s as a YAML scalar on one line: plain when YAML reads it
// back as the same string, quoted when it would read as another type, and
// double-quoted with escapes when YAML would spread it over several lines.
func yamlScalar(s string) string {
	// A string always marshals.
	out, _ := yaml.Marshal(s)
	if text := strings.TrimSuffix(string(out), "\n"); !strings.Contains(text, "\n") {
		return text
	}
	// A JSON string is a YAML double-quoted scalar, and a string always
	// marshals.
	q, _ := json.Marshal(s)
	return string(q)
}

// workFile returns the go.work of ws: a go directive at the highest go
// version among the modules, omitted when none declares one, and a use
// directive per module, sorted by directory.
func workFile(ws *workspace.Workspace) ([]byte, error) {
	goVersion := ""
	dirs := make([]string, len(ws.Modules))
	for i, m := range ws.Modules {
		dirs[i] = m.Dir
		if m.GoVersion != "" && (goVersion == "" || version.Compare("go"+m.GoVersion, "go"+goVersion) > 0) {
			goVersion = m.GoVersion
		}
	}
	return formatWorkFile(goVersion, dirs)
}

// formatWorkFile formats a go.work with the go directive goVersion, when it
// is not empty, and a use directive per directory in dirs, sorted.
func formatWorkFile(goVersion string, dirs []string) ([]byte, error) {
	wf := &modfile.WorkFile{Syntax: &modfile.FileSyntax{
		Stmt: []modfile.Expr{&modfile.CommentBlock{Comments: modfile.Comments{Before: comments(workHeader)}}},
	}}
	if goVersion != "" {
		if err := wf.AddGoStmt(goVersion); err != nil {
			return nil, fmt.Errorf("%s: %w", WorkFileName, err)
		}
	}
	sorted := append([]string(nil), dirs...)
	slices.Sort(sorted)
	for _, d := range sorted {
		wf.AddNewUse(usePath(d), "")
	}
	return modfile.Format(wf.Syntax), nil
}

// comments returns the lines of text as modfile comments.
func comments(text string) []modfile.Comment {
	lines := strings.Split(text, "\n")
	out := make([]modfile.Comment, len(lines))
	for i, l := range lines {
		out[i] = modfile.Comment{Token: l}
	}
	return out
}

// usePath is the use directive's path of the module in dir: "." for the root
// and "./dir" for every other module, so the go command reads it as a
// directory.
func usePath(dir string) string {
	if dir == "." {
		return dir
	}
	return "./" + dir
}

// withGitignoreLines returns the content of a .gitignore holding old with
// every line of gitignoreLines it lacks appended, under a comment and after a
// blank line. An unanchored go.work or go.work.sum already ignores the root
// file and counts as present. Existing content is kept as it is.
func withGitignoreLines(old []byte) []byte {
	present := map[string]bool{}
	for _, l := range strings.Split(string(old), "\n") {
		l = strings.TrimSpace(l)
		present[l] = true
		present["/"+l] = true
	}
	var missing []string
	for _, l := range gitignoreLines {
		if !present[l] {
			missing = append(missing, l)
		}
	}
	if len(missing) == 0 {
		return old
	}
	out := append([]byte(nil), old...)
	if len(out) > 0 {
		if out[len(out)-1] != '\n' {
			out = append(out, '\n')
		}
		out = append(out, '\n')
	}
	out = append(out, "# Go workspace files, written by modyard init\n"...)
	for _, l := range missing {
		out = append(out, l+"\n"...)
	}
	return out
}
