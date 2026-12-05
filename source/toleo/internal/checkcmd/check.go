// Package checkcmd implements "toleo check", the CI gate: it runs every
// registered [Check] against the repository and exits non-zero when one
// reports an error. The workspace checks always run; checks that need the
// release branch run on the branch the configuration's release.branch names,
// or on any branch with --release. Another package adds a check with
// [Register].
package checkcmd

import (
	"context"
	"fmt"
	"go/version"
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"

	"go.vipengele.org/cli/spec"

	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/git"
	"github.com/pedromvgomes/toleo/internal/output"
	"github.com/pedromvgomes/toleo/internal/workspace"
)

const (
	// Name is the command's name, and the command of its JSON envelope.
	Name = "check"
	// CodeConfig is the error code of a configuration that is missing or
	// invalid.
	CodeConfig = "config"
	// CodeWorkspace is the error code of a workspace that cannot be loaded.
	CodeWorkspace = "workspace"
	// CodeGit is the error code of a repository state git cannot report.
	CodeGit = "git"
	// CodeCheck is the error code of a check that could not run.
	CodeCheck = "check"
	// CodeFailed is the error code of a run that found errors.
	CodeFailed = "failed"
)

// Severity ranks a [Finding]. Only an error fails the run.
type Severity string

// The severities, from the one that fails the run to the one that informs.
const (
	Error   Severity = "error"
	Warning Severity = "warning"
	Info    Severity = "info"
)

// The stable ids of the workspace checks.
const (
	IDUnlistedModule       = "unlisted-module"
	IDBumpOnEdge           = "bump-on-edge"
	IDGoDirectiveLower     = "go-directive-lower"
	IDGoDirectiveDivergent = "go-directive-divergent"
)

// The flags of "check".
var (
	// StrictFlag turns every warning into an error.
	StrictFlag = spec.BoolFlag("strict", "treat warnings as errors")
	// ReleaseFlag runs the checks of the release branch on any branch.
	ReleaseFlag = spec.BoolFlag("release", "also run the checks of a release branch, whatever branch is checked out")
)

// Finding is one problem a check reports.
type Finding struct {
	// ID is the id of the check that reported it.
	ID       string   `json:"id"`
	Severity Severity `json:"severity"`
	// Module is the directory of the module the finding is about, empty when
	// it is about the workspace.
	Module  string `json:"module"`
	Message string `json:"message"`
}

// Context is what a check inspects.
type Context struct {
	// Dir is the directory FS is rooted at.
	Dir string
	// LookupEnv reads the environment of the invocation.
	LookupEnv func(key string) (string, bool)
	// FS is the repository's working tree.
	FS fs.FS
	// Config is the loaded configuration.
	Config config.Config
	// Workspace is the loaded workspace, not yet validated.
	Workspace *workspace.Workspace
	// Git reaches the repository's history.
	Git git.Git
	// Branch is the checked-out branch, empty when git reports none, as on a
	// detached HEAD.
	Branch string
	// Release is true when the release-branch checks run: Branch is the
	// configured release.branch, or the run was given --release.
	Release bool
	// Strict is true when warnings fail the run; the runner promotes them, so a
	// check reports its findings at their natural severity.
	Strict bool
}

// Check is one named rule. Its findings carry its ID, which the runner fills
// in when a finding leaves it empty.
type Check struct {
	// ID is stable and names the check in the output.
	ID string
	// Release restricts the check to runs where [Context.Release] is true.
	Release bool
	// Run returns the findings, or an error when it cannot decide.
	Run func(c *Context) ([]Finding, error)
}

// registered holds every check added with Register: the release checks checkcmd
// registers from init in release.go, plus any other packages add.
var registered []Check

// Register adds c to the checks every run executes, after the built-in ones
// and in the order registered. A check registered under the ID of one already
// registered replaces it in place, so registering the same check twice runs it
// once.
func Register(c Check) {
	for i, r := range registered {
		if r.ID == c.ID {
			registered[i] = c
			return
		}
	}
	registered = append(registered, c)
}

// all returns the built-in checks followed by the registered ones.
func all() []Check {
	return append(workspaceChecks(), registered...)
}

// Result is the data of "toleo check" in its JSON envelope.
type Result struct {
	// Checks are the findings, in the order the checks ran. It is empty, never
	// null, when there are none.
	Checks []Finding `json:"checks"`
	// OK is true when no finding is an error.
	OK bool `json:"ok"`
}

// Deps are the seams of the command.
type Deps struct {
	// Git returns the git of the repository in dir. Nil means the git binary.
	Git func(dir string) git.Git
}

// Command returns the "check" command, run in the working directory of its
// invocation.
func Command(d Deps) *spec.Command {
	return &spec.Command{
		Name:    Name,
		Summary: "Check the repository against toleo's rules",
		Description: "Run the checks of the workspace, and on the release branch or with --release\n" +
			"those of a release branch.\n" +
			"Exit non-zero when a check reports an error; --strict makes warnings errors.",
		Flags: []spec.Flag{output.JSONFlag, StrictFlag, ReleaseFlag},
		Run: func(_ context.Context, inv *spec.Invocation) error {
			p := output.PrinterFor(inv)
			dir := workDir(inv)
			newGit := d.Git
			if newGit == nil {
				newGit = func(dir string) git.Git { return git.New(dir) }
			}
			res, err := run(dir, inv.Env.LookupEnv, os.DirFS(dir), newGit(dir), ReleaseFlag.Get(inv), StrictFlag.Get(inv))
			if err != nil {
				return p.PrintError(Name, err)
			}
			if err := p.Print(Name, res, res.human); err != nil {
				return err
			}
			if !res.OK {
				return &output.Error{Code: CodeFailed, Message: "check found errors"}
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

// run loads the repository and runs every check that applies.
func run(dir string, lookupEnv func(string) (string, bool), fsys fs.FS, g git.Git, release, strict bool) (Result, error) {
	cfg, err := config.Load(fsys)
	if err != nil {
		return Result{}, &output.Error{Code: CodeConfig, Message: err.Error()}
	}
	ws, err := workspace.Load(fsys, cfg)
	if err != nil {
		return Result{}, &output.Error{Code: CodeWorkspace, Message: err.Error()}
	}
	// Without --release a branch git cannot report is simply not the release
	// branch, so a detached HEAD in CI still runs the workspace checks.
	branch, err := g.CurrentBranch()
	if err != nil && release {
		return Result{}, &output.Error{Code: CodeGit, Message: err.Error()}
	}
	onBranch := err == nil && branch == cfg.Release.Branch
	c := &Context{Dir: dir, LookupEnv: lookupEnv, FS: fsys, Config: cfg, Workspace: ws, Git: g, Branch: branch, Release: release || onBranch, Strict: strict}
	res := Result{Checks: []Finding{}, OK: true}
	for _, chk := range all() {
		if chk.Release && !c.Release {
			continue
		}
		found, err := chk.Run(c)
		if err != nil {
			return Result{}, &output.Error{Code: CodeCheck, Message: fmt.Sprintf("%s: %v", chk.ID, err)}
		}
		for _, f := range found {
			if f.ID == "" {
				f.ID = chk.ID
			}
			if strict && f.Severity == Warning {
				f.Severity = Error
			}
			if f.Severity == Error {
				res.OK = false
			}
			res.Checks = append(res.Checks, f)
		}
	}
	return res, nil
}

// human prints the findings grouped by severity, errors first, or "ok" when
// there are none.
func (r Result) human(w io.Writer) error {
	if len(r.Checks) == 0 {
		_, err := io.WriteString(w, "ok\n")
		return err
	}
	var b strings.Builder
	for _, sev := range []Severity{Error, Warning, Info} {
		first := true
		for _, f := range r.Checks {
			if f.Severity != sev {
				continue
			}
			if first {
				fmt.Fprintf(&b, "%s:\n", sev)
				first = false
			}
			where := ""
			if f.Module != "" {
				where = f.Module + ": "
			}
			fmt.Fprintf(&b, "  [%s] %s%s\n", f.ID, where, f.Message)
		}
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// workspaceChecks are the built-in checks of the workspace.
func workspaceChecks() []Check {
	return []Check{
		{ID: IDUnlistedModule, Run: unlistedModule},
		{ID: IDBumpOnEdge, Run: bumpOnEdge},
		{ID: IDGoDirectiveLower, Run: goDirectiveLower},
		{ID: IDGoDirectiveDivergent, Run: goDirectiveDivergent},
	}
}

// unlistedModule reports every go.mod the scan finds in a directory that is
// neither a listed module nor excluded.
func unlistedModule(c *Context) ([]Finding, error) {
	dirs, err := workspace.Scan(c.FS, c.Config.Exclude)
	if err != nil {
		return nil, err
	}
	var out []Finding
	for _, dir := range dirs {
		if c.Workspace.Module(dir) == nil {
			out = append(out, Finding{
				Severity: Error,
				Module:   dir,
				Message:  "has a go.mod but is neither listed under modules nor under exclude",
			})
		}
	}
	return out, nil
}

// bumpOnEdge reports every bump_on entry that is not a direct workspace
// dependency of its module.
func bumpOnEdge(c *Context) ([]Finding, error) {
	var out []Finding
	for _, m := range c.Workspace.Modules {
		valid := map[string]bool{}
		for _, dep := range c.Workspace.BumpOn(m) {
			valid[dep.Dir] = true
		}
		for _, dir := range m.Config.BumpOn.Modules {
			if !valid[dir] {
				out = append(out, Finding{
					Severity: Error,
					Module:   m.Dir,
					Message:  fmt.Sprintf("bump_on %s is not a direct dependency of the module", dir),
				})
			}
		}
	}
	return out, nil
}

// goVersion returns the go directive of m as a version [version.Compare]
// understands, empty when it has none or it is not valid.
func goVersion(m *workspace.Module) string {
	v := "go" + m.GoVersion
	if !version.IsValid(v) {
		return ""
	}
	return v
}

// goDirectiveLower reports every module whose go directive is lower than
// that of a workspace dependency: the dependency's go.mod would demand a newer
// toolchain than the module declares.
func goDirectiveLower(c *Context) ([]Finding, error) {
	var out []Finding
	for _, e := range c.Workspace.Edges {
		have, need := goVersion(e.Dependent), goVersion(e.Dependency)
		if have == "" || need == "" || version.Compare(have, need) >= 0 {
			continue
		}
		out = append(out, Finding{
			Severity: Error,
			Module:   e.Dependent.Dir,
			Message: fmt.Sprintf("go %s is lower than go %s of its dependency %s",
				e.Dependent.GoVersion, e.Dependency.GoVersion, e.Dependency.Dir),
		})
	}
	return out, nil
}

// goDirectiveDivergent warns once when the modules do not all declare the same
// go directive.
func goDirectiveDivergent(c *Context) ([]Finding, error) {
	var versions []string
	for _, m := range c.Workspace.Modules {
		if v := goVersion(m); v != "" && !slices.Contains(versions, m.GoVersion) {
			versions = append(versions, m.GoVersion)
		}
	}
	if len(versions) < 2 {
		return nil, nil
	}
	slices.SortFunc(versions, func(a, b string) int { return version.Compare("go"+a, "go"+b) })
	return []Finding{{
		Severity: Warning,
		Message:  "modules declare different go directives: " + strings.Join(versions, ", "),
	}}, nil
}
