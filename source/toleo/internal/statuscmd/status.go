// Package statuscmd implements "toleo status", which shows what every
// workspace module would release at HEAD: its current version, the next one,
// the bump and why the module releases. It reads the configuration, the
// go.mod files and the git history and writes nothing.
package statuscmd

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"strings"
	"text/tabwriter"

	"go.vipengele.org/cli/spec"

	"github.com/pedromvgomes/toleo/internal/commits"
	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/git"
	"github.com/pedromvgomes/toleo/internal/history"
	"github.com/pedromvgomes/toleo/internal/output"
	"github.com/pedromvgomes/toleo/internal/plan"
	"github.com/pedromvgomes/toleo/internal/version"
	"github.com/pedromvgomes/toleo/internal/workspace"
)

const (
	// Name is the command's name, and the command of its JSON envelope.
	Name = "status"
	// CodeConfig is the error code of a configuration that is missing or
	// invalid.
	CodeConfig = "config"
	// CodeWorkspace is the error code of a workspace that cannot be loaded:
	// an unreadable go.mod or a bump_on entry that is not a dependency.
	CodeWorkspace = "workspace"
	// CodeGit is the error code of a history git cannot report: HEAD or
	// --since that does not resolve, or a shallow clone missing a start.
	CodeGit = "git"
)

// shortSHA is the length of the commit hashes the human output prints.
const shortSHA = 7

// The flags of "status".
var (
	// SinceFlag overrides where every module's history starts.
	SinceFlag = spec.StringFlag("since", "count the commits after this revision for every module, instead of after its latest release and its last stable version")
	// VerboseFlag lists the commits of every changed module.
	VerboseFlag = spec.BoolFlag("verbose", "list the commits of every changed module", spec.Shorthand("v"))
)

// Result is the data of "toleo status" in its JSON envelope.
type Result struct {
	// Head is the SHA of the commit the status is computed at.
	Head string `json:"head"`
	// Modules are ordered by directory.
	Modules []Module `json:"modules"`
}

// Module is one module's status.
type Module struct {
	// Path is the module's directory relative to the repository root.
	Path string `json:"path"`
	// Module is the module path from the go.mod.
	Module string `json:"module"`
	// TagPrefix precedes the version in the module's tag names.
	TagPrefix string `json:"tag_prefix"`
	// Language is the language the module is declared in.
	Language string `json:"language"`
	// Distribution is how the module's releases reach their consumers.
	Distribution string `json:"distribution"`
	// Current is the module's latest released version, empty when it has none.
	Current string `json:"current"`
	// Stable is the module's last stable version, empty when it has none.
	Stable string `json:"stable"`
	// Next is the version a plain release would give the module, empty when it
	// does not release.
	Next string `json:"next"`
	// NextBeta is the version a beta release would give the module, empty when
	// it would not release in one.
	NextBeta string `json:"next_beta"`
	// Promotes is true when the module is on a beta, which a plain release
	// makes stable.
	Promotes bool `json:"promotes"`
	// Bump is "none", "patch", "minor" or "major".
	Bump string `json:"bump"`
	// MajorMigration is set when the next release crosses into a major version
	// the module path does not carry; it is null otherwise.
	MajorMigration *MajorMigration `json:"major_migration"`
	// Level is the module's dependency level, or -1 when a dependency cycle
	// leaves the workspace without levels.
	Level int `json:"level"`
	// Changed is true when the module has commits of its own.
	Changed bool `json:"changed"`
	// Cascade is true when a bump_on dependency's release forces a release.
	Cascade bool `json:"cascade"`
	// AffectedBy lists the changed modules the module reaches through
	// requires. It is empty, never null, when there are none.
	AffectedBy []string `json:"affected_by"`
	// Commits are the module's own commits, newest first. It is empty, never
	// null, when there are none.
	Commits []Commit `json:"commits"`
}

// MajorMigration is a release into a major version the module path must be
// migrated to.
type MajorMigration struct {
	// From is the major version of the module path, 1 without a suffix.
	From int `json:"from"`
	// To is the major version of the next release.
	To int `json:"to"`
}

// Commit is one commit counted for a module.
type Commit struct {
	SHA     string `json:"sha"`
	Subject string `json:"subject"`
	// Type is the conventional commit type, empty when the subject is not
	// conventional.
	Type     string `json:"type"`
	Breaking bool   `json:"breaking"`
}

// options are the flags of one run.
type options struct {
	since   string
	verbose bool
}

// Command returns the "status" command, run in the working directory of its
// invocation.
func Command() *spec.Command {
	return &spec.Command{
		Name:    Name,
		Summary: "Show what every module would release",
		Description: "Show every module's latest version, the version it would release as and why:\n" +
			"changed (commits of its own), cascade (a bump_on dependency releases),\n" +
			"affected (a dependency changed but the module does not release) or clean.\n" +
			"A module on a beta also shows the version a plain release promotes it to,\n" +
			"and --json gives its last stable version and its next beta.",
		Flags: []spec.Flag{output.JSONFlag, SinceFlag, VerboseFlag},
		Run: func(_ context.Context, inv *spec.Invocation) error {
			p := output.PrinterFor(inv)
			dir := workDir(inv)
			opts := options{since: SinceFlag.Get(inv), verbose: VerboseFlag.Get(inv)}
			res, err := build(os.DirFS(dir), git.New(dir), opts.since)
			if err != nil {
				return p.PrintError(Name, err)
			}
			return p.Print(Name, res, func(w io.Writer) error { return res.human(w, opts.verbose) })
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

// build loads the workspace of fsys, collects its history at HEAD from g and
// describes the plan. A non-empty since replaces every module's start.
func build(fsys fs.FS, g git.Git, since string) (Result, error) {
	cfg, err := config.Load(fsys)
	if err != nil {
		return Result{}, &output.Error{Code: CodeConfig, Message: err.Error()}
	}
	ws, err := workspace.Load(fsys, cfg)
	if err == nil {
		err = ws.Validate()
	}
	if err != nil {
		return Result{}, &output.Error{Code: CodeWorkspace, Message: err.Error()}
	}
	head, err := g.ResolveRev("HEAD")
	var hist history.History
	if err == nil {
		hist, err = history.Collect(g, *ws, head)
	}
	if err == nil && since != "" {
		err = restart(g, hist, since)
	}
	if err != nil {
		return Result{}, &output.Error{Code: CodeGit, Message: err.Error()}
	}
	return describe(ws, plan.Compute(*ws, cfg, hist), plan.ComputeForced(*ws, cfg, hist, version.Beta, nil)), nil
}

// restart replaces the commits of every module of hist, those since its latest release and
// those since its last stable one, with those after since, which leave
// out what a release wrote outside its modules as those of [history.Collect] do.
func restart(g git.Git, hist history.History, since string) error {
	for i, hm := range hist.Modules {
		var paths []string
		if hm.Dir != "." {
			paths = []string{hm.Dir}
		}
		cs, err := g.Log(since, hist.Head, paths)
		if err != nil {
			return err
		}
		hist.Modules[i].Commits, hist.Modules[i].SinceStable = cs, slices.Clone(cs)
	}
	return history.LeaveOutReleaseWrites(g, &hist)
}

// describe returns the [Result] of p, the plan of a plain release, and beta, that of a
// beta release of the same workspace and history.
func describe(ws *workspace.Workspace, p, beta plan.Plan) Result {
	byDir := map[string]*workspace.Module{}
	for _, m := range ws.Modules {
		byDir[m.Dir] = m
	}
	res := Result{Head: p.Head, Modules: []Module{}}
	for i, pm := range p.Modules {
		m := byDir[pm.Dir]
		out := Module{
			Path:         pm.Dir,
			Module:       m.Name,
			TagPrefix:    m.Config.TagPrefix,
			Language:     m.Config.Language,
			Distribution: m.Config.Distribution,
			Current:      pm.Current,
			Stable:       pm.Stable,
			Next:         pm.Next,
			NextBeta:     beta.Modules[i].Next,
			Promotes:     pm.Promotes,
			Bump:         pm.Bump.String(),
			Level:        pm.Level,
			Changed:      pm.Changed,
			Cascade:      pm.Cascade,
			AffectedBy:   append([]string{}, pm.AffectedBy...),
			Commits:      []Commit{},
		}
		if mm := pm.MajorMigration; mm != nil {
			out.MajorMigration = &MajorMigration{From: mm.From, To: mm.To}
		}
		for _, c := range pm.Commits {
			msg := commits.Parse(c.Subject, c.Body)
			out.Commits = append(out.Commits, Commit{SHA: c.SHA, Subject: c.Subject, Type: msg.Type, Breaking: msg.Breaking})
		}
		res.Modules = append(res.Modules, out)
	}
	return res
}

// state says why a module releases, or that it does not: changed, cascade or
// affected, the last two naming the changed modules behind it, or clean. A module
// on a beta says what it promotes to, after the reason when there is one, and a
// major migration is appended.
func (m Module) state() string {
	s := m.reason()
	if m.Promotes {
		beta := "beta, promotes to " + m.Next
		if s == "clean" {
			s = beta
		} else {
			s += ", " + beta
		}
	}
	if mm := m.MajorMigration; mm != nil {
		s += fmt.Sprintf(", major migration v%d -> v%d", mm.From, mm.To)
	}
	return s
}

func (m Module) reason() string {
	switch {
	case m.Changed:
		return "changed"
	case m.Cascade && len(m.AffectedBy) == 0:
		// The dependency behind it releases only to be promoted.
		return "cascade"
	case m.Cascade:
		return "cascade (" + strings.Join(m.AffectedBy, ", ") + ")"
	case len(m.AffectedBy) > 0:
		return "affected (" + strings.Join(m.AffectedBy, ", ") + ")"
	}
	return "clean"
}

// human prints a table of the modules and, with verbose, the commit subjects
// of every changed module.
func (r Result) human(w io.Writer, verbose bool) error {
	var b strings.Builder
	tw := tabwriter.NewWriter(&b, 0, 0, 2, ' ', 0)
	// A strings.Builder never fails a write, so the tabwriter has no error to report.
	row := func(format string, args ...any) { _, _ = fmt.Fprintf(tw, format, args...) }
	row("MODULE\tCURRENT\tNEXT\tBUMP\tLEVEL\tSTATE\n")
	for _, m := range r.Modules {
		row("%s\t%s\t%s\t%s\t%d\t%s\n", m.Path, dash(m.Current), dash(m.Next), m.Bump, m.Level, m.state())
	}
	_ = tw.Flush()
	if verbose {
		for _, m := range r.Modules {
			if !m.Changed {
				continue
			}
			fmt.Fprintf(&b, "\n%s\n", m.Path)
			for _, c := range m.Commits {
				fmt.Fprintf(&b, "  %s %s\n", c.SHA[:min(shortSHA, len(c.SHA))], c.Subject)
			}
		}
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// dash stands for an empty version.
func dash(v string) string {
	if v == "" {
		return "-"
	}
	return v
}
