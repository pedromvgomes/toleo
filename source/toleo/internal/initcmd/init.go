// Package initcmd implements "toleo init", which prepares a repository for
// toleo: it writes a .toleo.yaml listing every Go module and every package of
// the workspace its root declares when the repository has none, the go.work
// that joins the configured Go modules, and the .gitignore lines that keep
// go.work and go.work.sum out of git.
//
// Once the configuration exists and .gitignore carries its lines, init writes
// no tracked file: go.work is ignored by git and regenerated on every run. A
// go.work that git tracks is the repository's own: init neither rewrites it nor
// asks .gitignore to ignore it.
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
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"go.vipengele.org/cli/spec"
	"go.yaml.in/yaml/v3"
	"golang.org/x/mod/modfile"

	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/git"
	"github.com/pedromvgomes/toleo/internal/language/typescript"
	"github.com/pedromvgomes/toleo/internal/output"
	"github.com/pedromvgomes/toleo/internal/workspace"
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
	// with toleo.
	StackEntry = "github.com/pedromvgomes/toleo.git/agentic/stacks/toleo.yaml"
	// CodeNoModules is the error code of a repository without a go.mod or a
	// workspace package to configure.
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

// configHeader opens a generated .toleo.yaml.
const configHeader = `# toleo configuration: the modules of this repository that toleo
# versions, releases and tags. Each module takes the defaults unless its entry
# says otherwise. Written by "toleo init", which never rewrites it.
`

// workHeader opens every go.work init writes.
const workHeader = `// Written by "toleo init" from .toleo.yaml. Run it again rather than
// editing this file: every run rewrites it.`

// Result is the data of "toleo init" in its JSON envelope.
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
// invocation. It asks git, through run, whether go.work is tracked.
func Command(run git.Runner) *spec.Command {
	return &spec.Command{
		Name:    Name,
		Summary: "Write .toleo.yaml, go.work and the .gitignore lines they need",
		Description: "Write a .toleo.yaml listing every Go module and every package of the root's npm,\n" +
			"pnpm or yarn workspace when the repository has none, a go.work using every\n" +
			"configured Go module at the highest go version among them, and\n" +
			"the /go.work and /go.work.sum lines of .gitignore. An existing .toleo.yaml is\n" +
			"never changed, and a file already up to date is not rewritten.\n\n" +
			"With --release, write none of them and instead set up the environment in which a\n" +
			"release builds its modules as consumers will: GOWORK=off, and the planned versions\n" +
			"of .toleo/release.yaml served by a local module proxy. The environment is appended\n" +
			"to the file GITHUB_ENV names, or printed as export lines when it is unset.",
		Flags: []spec.Flag{
			output.JSONFlag, output.DryRunFlag, CheckFlag, ReleaseFlag,
		},
		FlagGroups: []spec.FlagGroup{
			{Kind: spec.MutuallyExclusive, Flags: []string{output.DryRunFlag.Name(), CheckFlag.Name()}},
			{Kind: spec.MutuallyExclusive, Flags: []string{ReleaseFlag.Name(), CheckFlag.Name()}},
		},
		Run: func(ctx context.Context, inv *spec.Invocation) error {
			if ReleaseFlag.Get(inv) {
				return runRelease(inv, osReleaseDeps())
			}
			tracked, err := goWorkTracked(inv.Env.WorkDir, run)
			if err != nil {
				return output.PrinterFor(inv).PrintError(Name, err)
			}
			return runCommand(inv, DirFS(inv.Env.WorkDir), tracked)
		},
	}
}

// goWorkTracked reports whether the repository at root tracks go.work at HEAD.
// A directory that is not a git repository, and a repository whose HEAD does
// not exist yet, track nothing, and neither does a machine without git, but
// only outside a git checkout: inside one, a missing git binary is an error,
// since it cannot be told whether go.work is tracked. Any other failure of git
// is returned, since guessing "untracked" would overwrite a tracked go.work.
func goWorkTracked(root string, run git.Runner) (bool, error) {
	if root == "" {
		root = "."
	}
	files, err := git.NewWithRunner(root, run).ListTree("HEAD", ".")
	if err != nil {
		msg := err.Error()
		if errors.Is(err, exec.ErrNotFound) {
			if insideGitCheckout(root) {
				return false, fmt.Errorf("git is needed to tell whether %s is tracked: %w", WorkFileName, err)
			}
			return false, nil
		}
		if strings.Contains(msg, "not a git repository") || strings.Contains(msg, "Not a valid object name HEAD") {
			return false, nil
		}
		return false, fmt.Errorf("ask git whether %s is tracked: %w", WorkFileName, err)
	}
	return slices.Contains(files, WorkFileName), nil
}

// insideGitCheckout reports whether git metadata surrounds root: GIT_DIR is set,
// or root or one of its parents holds a .git file or directory.
func insideGitCheckout(root string) bool {
	if os.Getenv("GIT_DIR") != "" {
		return true
	}
	dir, _ := filepath.Abs(root) // an unresolvable root is searched as given
	for {
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			return true
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return false
		}
		dir = parent
	}
}

// runCommand brings fsys up to date in the mode the flags of inv select and
// prints the result. Under --check, a file out of date fails the run after the
// result is printed. workTracked is whether go.work is tracked by git.
func runCommand(inv *spec.Invocation, fsys FS, workTracked bool) error {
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
	res, err := apply(fsys, eff, workTracked)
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
// configuration when there is none, go.work, and .gitignore. A tracked go.work
// (workTracked) is left alone, and .gitignore is not asked to ignore it.
func apply(fsys FS, eff output.Effects, workTracked bool) (Result, error) {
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
	if !workTracked {
		work, err := workFile(ws)
		if err == nil && work != nil {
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
	}
	toolkit, toolkitExists, err := readOptional(fsys, ToolkitName)
	if err != nil {
		return res, err
	}
	if toolkitExists && !bytes.Contains(toolkit, []byte(StackEntry)) {
		res.Hint = fmt.Sprintf("add %s to the stacks of %s to teach agents to release with toleo", StackEntry, ToolkitName)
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
// in fsys and every package of the workspace its root declares, sorted, with
// every option at its default. A directory holding both is a Go module.
func generateConfig(fsys fs.FS) ([]byte, error) {
	dirs, err := workspace.Scan(fsys, nil)
	if err != nil {
		return nil, fmt.Errorf("scan for go.mod files: %w", err)
	}
	packages, err := typescript.Discover(fsys)
	if err != nil {
		return nil, fmt.Errorf("discover workspace packages: %w", err)
	}
	type entry struct{ dir, language string }
	var entries []entry
	for _, d := range dirs {
		entries = append(entries, entry{d, config.LanguageGo})
	}
	for _, d := range packages {
		if !slices.Contains(dirs, d) {
			entries = append(entries, entry{d, config.LanguageTypeScript})
		}
	}
	if len(entries) == 0 {
		return nil, &output.Error{Code: CodeNoModules, Message: "no go.mod or workspace package found in the repository"}
	}
	slices.SortFunc(entries, func(a, b entry) int { return strings.Compare(a.dir, b.dir) })
	var b strings.Builder
	b.WriteString(configHeader)
	fmt.Fprintf(&b, "version: %d\nmodules:\n", config.SchemaVersion)
	for _, e := range entries {
		fmt.Fprintf(&b, "  - path: %s\n    language: %s\n", yamlScalar(e.dir), e.language)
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
// version among its Go modules, omitted when none declares one, and a use
// directive per Go module, sorted by directory. Modules of another language
// are not in a go.work, and nil is returned when there are no Go modules.
func workFile(ws *workspace.Workspace) ([]byte, error) {
	goVersion := ""
	var dirs []string
	for _, m := range ws.Modules {
		if m.Language() != config.LanguageGo {
			continue
		}
		dirs = append(dirs, m.Dir)
		if m.GoVersion != "" && (goVersion == "" || version.Compare("go"+m.GoVersion, "go"+goVersion) > 0) {
			goVersion = m.GoVersion
		}
	}
	if len(dirs) == 0 {
		return nil, nil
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
	out = append(out, "# Go workspace files, written by toleo init\n"...)
	for _, l := range missing {
		out = append(out, l+"\n"...)
	}
	return out
}
