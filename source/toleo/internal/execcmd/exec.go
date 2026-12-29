// Package execcmd implements "toleo exec", which runs one command in every
// selected workspace module in release order: level by level, and within a
// level by directory, sequentially or with --parallel concurrently. A level
// with a failing module is the last level that runs.
package execcmd

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"go.vipengele.org/cli/spec"

	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/git"
	"github.com/pedromvgomes/toleo/internal/history"
	"github.com/pedromvgomes/toleo/internal/output"
	"github.com/pedromvgomes/toleo/internal/plan"
	"github.com/pedromvgomes/toleo/internal/planfile"
	"github.com/pedromvgomes/toleo/internal/version"
	"github.com/pedromvgomes/toleo/internal/workspace"
)

const (
	// Name is the command's name, and the command of its JSON envelope.
	Name = "exec"
	// CodeUsage is the error code of a command line exec cannot act on: no
	// command to run, more than one selection flag, or a negative --jobs.
	CodeUsage = "usage"
	// CodeConfig is the error code of a configuration that is missing or
	// invalid.
	CodeConfig = "config"
	// CodeWorkspace is the error code of a workspace that cannot be ordered:
	// an unreadable go.mod, a bump_on entry that is not a dependency, or a
	// dependency cycle.
	CodeWorkspace = "workspace"
	// CodeModule is the error code of a --module that names no workspace
	// module.
	CodeModule = "module"
	// CodePlan is the error code of a release plan --planned cannot use: a
	// missing or unreadable .toleo/release.yaml, or a release of a directory
	// that is not a workspace module.
	CodePlan = "plan"
	// CodeGit is the error code of a history git cannot report for --changed.
	CodeGit = "git"
	// CodeFailed is the error code of a run in which a module's command failed.
	CodeFailed = "failed"
)

// The flags of "exec".
var (
	// PlannedFlag selects the modules .toleo/release.yaml releases.
	PlannedFlag = spec.BoolFlag("planned", "run only in the modules "+planfile.FileName+" releases")
	// ChangedFlag selects the modules that change or cascade at HEAD.
	ChangedFlag = spec.BoolFlag("changed", "run only in the modules that changed or cascade since their latest release")
	// ModuleFlag selects modules by directory.
	ModuleFlag = spec.StringFlag("module", "run only in these modules: directories, separated by commas")
	// ParallelFlag runs the modules of one level concurrently.
	ParallelFlag = spec.BoolFlag("parallel", "run the modules of one level concurrently")
	// JobsFlag bounds the modules --parallel runs at once.
	JobsFlag = spec.IntFlag("jobs", "the most modules --parallel runs at once; 0 means GOMAXPROCS")
)

// Result is the data of "toleo exec" in its JSON envelope.
type Result struct {
	// Results are the modules that ran, ordered by level, then by directory.
	// It is empty, never null, when none ran, as under --dry-run.
	Results []ModuleResult `json:"results"`
	// OK is true when every module that ran exited 0.
	OK bool `json:"ok"`
	// skipped counts the selected modules that did not run because a module
	// failed.
	skipped int
}

// ModuleResult is how one module's command ended.
type ModuleResult struct {
	// Path is the module's directory relative to the repository root.
	Path string `json:"path"`
	// Level is the module's dependency level.
	Level int `json:"level"`
	// ExitCode is the command's exit status, or -1 when it could not be
	// started or did not exit by itself.
	ExitCode int `json:"exit_code"`
	// DurationMS is how long the command ran, in milliseconds.
	DurationMS int64 `json:"duration_ms"`
}

// Cmd is one command to run in one module.
type Cmd struct {
	// Dir is the module's directory, the command's working directory.
	Dir string
	// Argv is the command and its arguments.
	Argv []string
	// Stdout and Stderr receive the command's output streams.
	Stdout, Stderr io.Writer
}

// Runner runs c to completion and returns its exit status. An error means the
// command could not be run to an exit status, as when it cannot be started;
// the status returned with it is not used.
type Runner func(ctx context.Context, c Cmd) (int, error)

// Exec is the [Runner] of a real process: c.Argv run in c.Dir with the
// environment of toleo itself.
func Exec(ctx context.Context, c Cmd) (int, error) {
	// A name with a path separator is taken as it is, relative to c.Dir; only
	// a bare name is looked up on PATH.
	path := c.Argv[0]
	if !strings.ContainsRune(path, filepath.Separator) && !strings.Contains(path, "/") {
		var err error
		if path, err = exec.LookPath(path); err != nil {
			return -1, err
		}
	}
	cmd := new(exec.Cmd)
	cmd.Path = path
	cmd.Args = c.Argv
	cmd.Dir = c.Dir
	cmd.Stdout = c.Stdout
	cmd.Stderr = c.Stderr
	if err := cmd.Start(); err != nil {
		return -1, err
	}
	// Cancelling ctx kills the process, which then ends without an exit status
	// of its own.
	stop := context.AfterFunc(ctx, func() { _ = cmd.Process.Kill() })
	err := cmd.Wait()
	stop()
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode(), nil
	}
	if err != nil {
		return -1, err
	}
	return 0, nil
}

// Deps are the seams of the command.
type Deps struct {
	// Git returns the git of the repository in dir. Nil means the git binary.
	Git func(dir string) git.Git
	// Runner runs each module's command. Nil means [Exec].
	Runner Runner
}

// Command returns the "exec" command, run in the working directory of its
// invocation.
func Command(d Deps) *spec.Command {
	newGit := d.Git
	if newGit == nil {
		newGit = func(dir string) git.Git { return git.New(dir) }
	}
	runner := d.Runner
	if runner == nil {
		runner = Exec
	}
	return &spec.Command{
		Name:    Name,
		Summary: "Run a command in every module, in dependency order",
		Description: "Run the command after -- in each selected module's directory: every module by\n" +
			"default, or those of --planned, --changed or --module. Modules run level by\n" +
			"level, and within a level by directory; --parallel runs a level's modules\n" +
			"concurrently, at most --jobs at once. Every output line is prefixed with the\n" +
			"module's directory. A failing command stops the run, after the other modules of\n" +
			"its level under --parallel, and exec exits non-zero.",
		Args:  spec.AnyArgs(),
		Flags: []spec.Flag{output.JSONFlag, output.DryRunFlag, PlannedFlag, ChangedFlag, ModuleFlag, ParallelFlag, JobsFlag},
		Run: func(ctx context.Context, inv *spec.Invocation) error {
			p := output.PrinterFor(inv)
			dir := workDir(inv)
			opts, err := parseOptions(inv)
			var levels []level
			if err == nil {
				levels, err = selectModules(os.DirFS(dir), func() git.Git { return newGit(dir) }, opts)
			}
			if err != nil {
				return p.PrintError(Name, err)
			}
			// Under --json stdout holds the envelope alone, so the commands'
			// output goes to stderr.
			stdout := inv.Env.Stdout
			if p.JSON() {
				stdout = inv.Env.Stderr
			}
			x := &executor{
				runner:   runner,
				root:     dir,
				argv:     inv.Args,
				parallel: opts.parallel,
				jobs:     opts.jobs,
				stdout:   stdout,
				stderr:   inv.Env.Stderr,
			}
			res, err := x.run(ctx, output.EffectsFor(inv), levels)
			if err != nil {
				return p.PrintError(Name, err)
			}
			if err := p.Print(Name, res, res.human); err != nil {
				return err
			}
			if !res.OK {
				return &output.Error{Code: CodeFailed, Message: "exec failed in " + strings.Join(res.failed(), ", ")}
			}
			return nil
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

// options are the flags of one run.
type options struct {
	planned  bool
	changed  bool
	modules  []string
	parallel bool
	jobs     int
}

// parseOptions reads the flags of inv. More than one way of selecting
// modules, a negative --jobs or no command to run is an error.
func parseOptions(inv *spec.Invocation) (options, error) {
	o := options{
		planned:  PlannedFlag.Get(inv),
		changed:  ChangedFlag.Get(inv),
		parallel: ParallelFlag.Get(inv),
		jobs:     JobsFlag.Get(inv),
	}
	for _, m := range strings.Split(ModuleFlag.Get(inv), ",") {
		if m = strings.TrimSpace(m); m != "" {
			o.modules = append(o.modules, m)
		}
	}
	selections := 0
	for _, set := range []bool{o.planned, o.changed, len(o.modules) > 0} {
		if set {
			selections++
		}
	}
	switch {
	case len(inv.Args) == 0:
		return options{}, &output.Error{Code: CodeUsage, Message: "no command to run: give it after --"}
	case selections > 1:
		return options{}, &output.Error{Code: CodeUsage, Message: "--planned, --changed and --module are mutually exclusive"}
	case o.jobs < 0:
		return options{}, &output.Error{Code: CodeUsage, Message: fmt.Sprintf("--jobs %d: must not be negative", o.jobs)}
	case o.jobs == 0:
		o.jobs = runtime.GOMAXPROCS(0)
	}
	return o, nil
}

// level is the selected modules of one dependency level, by directory.
type level struct {
	n       int
	modules []*workspace.Module
}

// selectModules loads the workspace of fsys and returns the modules o selects,
// grouped by level. A level none of whose modules is selected is empty.
// newGit is called only for --changed.
func selectModules(fsys fs.FS, newGit func() git.Git, o options) ([]level, error) {
	cfg, err := config.Load(fsys)
	if err != nil {
		return nil, &output.Error{Code: CodeConfig, Message: err.Error()}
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
		return nil, &output.Error{Code: CodeWorkspace, Message: err.Error()}
	}
	keep, err := chosen(fsys, ws, cfg, newGit, o)
	if err != nil {
		return nil, err
	}
	var out []level
	for n, mods := range levels {
		lv := level{n: n}
		for _, m := range mods {
			if keep == nil || keep[m.Dir] {
				lv.modules = append(lv.modules, m)
			}
		}
		out = append(out, lv)
	}
	return out, nil
}

// chosen returns the directories o selects, or nil when it selects every
// module.
func chosen(fsys fs.FS, ws *workspace.Workspace, cfg config.Config, newGit func() git.Git, o options) (map[string]bool, error) {
	keep := map[string]bool{}
	switch {
	case len(o.modules) > 0:
		for _, dir := range o.modules {
			if ws.Module(dir) == nil {
				return nil, &output.Error{Code: CodeModule, Message: fmt.Sprintf("--module %s: not a workspace module", dir)}
			}
			keep[dir] = true
		}
	case o.planned:
		f, err := planfile.Read(fsys)
		if err != nil {
			return nil, &output.Error{Code: CodePlan, Message: err.Error()}
		}
		for _, r := range f.Releases {
			if ws.Module(r.Path) == nil {
				return nil, &output.Error{Code: CodePlan, Message: fmt.Sprintf("%s releases %s, which is not a workspace module", planfile.FileName, r.Path)}
			}
			keep[r.Path] = true
		}
	case o.changed:
		g := newGit()
		head, err := g.ResolveRev("HEAD")
		var hist history.History
		if err == nil {
			hist, err = history.Collect(g, *ws, head)
		}
		if err != nil {
			return nil, &output.Error{Code: CodeGit, Message: err.Error()}
		}
		// The beta plan promotes nothing: a promotion cascades to dependents where nothing changed.
		for _, pm := range plan.ComputeForced(*ws, cfg, hist, version.Beta, nil).Modules {
			if pm.Changed || pm.Cascade {
				keep[pm.Dir] = true
			}
		}
	default:
		return nil, nil
	}
	return keep, nil
}

// executor runs one command over the selected levels.
type executor struct {
	runner   Runner
	root     string
	argv     []string
	parallel bool
	jobs     int
	stdout   io.Writer
	stderr   io.Writer
	// mu serialises the lines every module writes to stdout and stderr.
	mu sync.Mutex
}

// run runs the command in every module of levels through e, level by level.
// Run sequentially, it stops at the first module that fails; run in parallel,
// it finishes every module of the level in which one fails and stops there.
// Under a dry run e runs nothing and only the order is reported.
func (x *executor) run(ctx context.Context, e output.Effects, levels []level) (Result, error) {
	res := Result{Results: []ModuleResult{}, OK: true}
	selected := 0
	for _, lv := range levels {
		selected += len(lv.modules)
	}
	for _, lv := range levels {
		ran := make([]*ModuleResult, len(lv.modules))
		var wg sync.WaitGroup
		sem := make(chan struct{}, x.jobs)
		for j, m := range lv.modules {
			if !x.parallel && j > 0 && ran[j-1] != nil && ran[j-1].ExitCode != 0 {
				break
			}
			desc := fmt.Sprintf("run %s in %s (level %d)", quote(x.argv), m.Dir, lv.n)
			// Only a dry run fails Do, and a dry run starts nothing to wait for.
			err := e.Do(desc, func() error {
				if !x.parallel {
					ran[j] = x.runModule(ctx, m.Dir, lv.n)
					return nil
				}
				sem <- struct{}{}
				wg.Go(func() {
					defer func() { <-sem }()
					ran[j] = x.runModule(ctx, m.Dir, lv.n)
				})
				return nil
			})
			if err != nil {
				return Result{}, err
			}
		}
		wg.Wait()
		for _, r := range ran {
			if r == nil {
				continue
			}
			res.Results = append(res.Results, *r)
			if r.ExitCode != 0 {
				res.OK = false
			}
		}
		if !res.OK {
			res.skipped = selected - len(res.Results)
			break
		}
	}
	return res, nil
}

// runModule runs the command in the module in dir, at level n, its output
// lines prefixed with the directory.
func (x *executor) runModule(ctx context.Context, dir string, n int) *ModuleResult {
	prefix := "[" + dir + "] "
	stdout := &lineWriter{mu: &x.mu, w: x.stdout, prefix: prefix}
	stderr := &lineWriter{mu: &x.mu, w: x.stderr, prefix: prefix}
	start := time.Now()
	code, err := x.runner(ctx, Cmd{
		Dir:    filepath.Join(x.root, filepath.FromSlash(dir)),
		Argv:   x.argv,
		Stdout: stdout,
		Stderr: stderr,
	})
	elapsed := time.Since(start)
	if err != nil {
		code = -1
		_, _ = fmt.Fprintf(stderr, "%v\n", err)
	}
	stdout.flush()
	stderr.flush()
	return &ModuleResult{Path: dir, Level: n, ExitCode: code, DurationMS: elapsed.Milliseconds()}
}

// failed returns the directories of the modules whose command failed.
func (r Result) failed() []string {
	var dirs []string
	for _, m := range r.Results {
		if m.ExitCode != 0 {
			dirs = append(dirs, m.Path)
		}
	}
	return dirs
}

// human prints one line per module that ran and, after a failure, how many
// selected modules did not run.
func (r Result) human(w io.Writer) error {
	var b strings.Builder
	for _, m := range r.Results {
		fmt.Fprintf(&b, "%s: level %d, exit %d, %dms\n", m.Path, m.Level, m.ExitCode, m.DurationMS)
	}
	if r.skipped > 0 {
		fmt.Fprintf(&b, "skipped %d module(s) after the failure\n", r.skipped)
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// quote joins argv for display, quoting the arguments that are empty or hold
// whitespace or quotes.
func quote(argv []string) string {
	out := make([]string, len(argv))
	for i, a := range argv {
		if a == "" || strings.ContainsAny(a, " \t\n\"'") {
			a = strconv.Quote(a)
		}
		out[i] = a
	}
	return strings.Join(out, " ")
}

// lineWriter writes each complete line given to it to w, prefixed, holding
// mu for the line so lines of concurrent modules never interleave. A line
// w fails to take is dropped: the module's exit status alone decides its
// result.
type lineWriter struct {
	mu     *sync.Mutex
	w      io.Writer
	prefix string
	buf    []byte
}

// Write buffers p and writes out every line it completes.
func (l *lineWriter) Write(p []byte) (int, error) {
	l.buf = append(l.buf, p...)
	for {
		i := bytes.IndexByte(l.buf, '\n')
		if i < 0 {
			return len(p), nil
		}
		l.emit(l.buf[:i+1])
		l.buf = l.buf[i+1:]
	}
}

// flush writes out a last line that lacks its newline, ending it with one.
func (l *lineWriter) flush() {
	if len(l.buf) > 0 {
		l.emit(append(l.buf, '\n'))
		l.buf = nil
	}
}

func (l *lineWriter) emit(line []byte) {
	l.mu.Lock()
	defer l.mu.Unlock()
	_, _ = io.WriteString(l.w, l.prefix+string(line))
}
