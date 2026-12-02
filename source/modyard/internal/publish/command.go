package publish

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	"go.vipengele.org/cli/spec"

	"github.com/vipengele/modyard/internal/git"
	"github.com/vipengele/modyard/internal/github"
	"github.com/vipengele/modyard/internal/output"
	"github.com/vipengele/modyard/internal/release"
)

// Name is the command's name, and the command of its JSON envelope.
const Name = "publish"

// BranchFlag names the branch the release commit must be on.
var BranchFlag = spec.StringFlag("branch", "the branch the release commit must be on", spec.Default(DefaultBranch))

// Report is the data of "modyard publish" in its JSON envelope.
type Report struct {
	// Released are the tags this run created, in level order. It is empty,
	// never null, when none was.
	Released []ReportRelease `json:"released"`
	// Swept are the tags that existed without a GitHub Release and got one
	// this run, in level order. It is empty, never null, when none did.
	Swept []ReportRelease `json:"swept"`
	// dryRun is true when nothing was changed. The changes a dry run would
	// make are printed as it reaches them, so the human output adds nothing.
	dryRun bool
}

// ReportRelease is one tag and the GitHub Release created for it.
type ReportRelease struct {
	Path    string `json:"path"`
	Module  string `json:"module"`
	Version string `json:"version"`
	Tag     string `json:"tag"`
	Level   int    `json:"level"`
	// ReleaseURL is empty in a dry run.
	ReleaseURL string `json:"release_url"`
}

// CommandDeps are the seams of the command.
type CommandDeps struct {
	// Run runs git. Nil means the git binary.
	Run git.Runner
	// GitHub returns the client of the repository at dir, which run runs git
	// in and getenv reads the environment of. Nil means [release.NewGitHub].
	GitHub func(dir string, run git.Runner, getenv func(string) string) (github.Client, error)
}

// Command returns the "publish" command, run in the working directory of its
// invocation.
func Command(d CommandDeps) *spec.Command {
	if d.Run == nil {
		d.Run = git.RunGit
	}
	if d.GitHub == nil {
		d.GitHub = release.NewGitHub
	}
	return &spec.Command{
		Name:    Name,
		Summary: "Tag the merged release plan and create its GitHub Releases",
		Description: "Tag every version the release plan at HEAD calls for on the commit that merged\n" +
			"the plan, which --branch must reach, in dependency order, and push the tags to\n" +
			"origin in one atomic push. Then create the GitHub Release of every planned tag\n" +
			"that has none, with the version's section of the module's CHANGELOG.md as its\n" +
			"notes, as the user GH_TOKEN, GITHUB_TOKEN or `gh auth token` authenticates.\n" +
			"A module whose tree moved since it was planned, or whose go.mod breaks a\n" +
			"guardrail, refuses the whole release and nothing is tagged. A tag that cannot\n" +
			"be created or pushed deletes the tags the run created, so nothing reaches\n" +
			"origin. A failure after the push leaves tags without Releases, which the next\n" +
			"run creates.\n" +
			"With --dry-run, print the tags and releases instead of creating them.",
		Flags: []spec.Flag{BranchFlag, output.DryRunFlag, output.JSONFlag},
		Run: func(_ context.Context, inv *spec.Invocation) error {
			p := output.PrinterFor(inv)
			rep, err := run(d, inv)
			if err != nil {
				return p.PrintError(Name, err)
			}
			return p.Print(Name, rep, rep.human)
		},
	}
}

// run publishes the release plan of the repository in the working directory
// of inv.
func run(d CommandDeps, inv *spec.Invocation) (Report, error) {
	dir := "."
	if inv.Env.WorkDir != "" {
		dir = inv.Env.WorkDir
	}
	getenv := func(key string) string {
		v, _ := inv.Env.LookupEnv(key)
		return v
	}
	g := git.NewWithRunner(dir, d.Run)
	res, err := Determine(Deps{FS: os.DirFS(dir), Git: g}, Options{Branch: BranchFlag.Get(inv)})
	if err != nil {
		return Report{}, err
	}
	fx := output.EffectsFor(inv)
	out, err := Publish(PublishDeps{
		Git:     g,
		GitHub:  func() (github.Client, error) { return d.GitHub(dir, d.Run, getenv) },
		Effects: fx,
	}, res, PublishOptions{RunURL: runURL(getenv)})
	if err != nil {
		return Report{}, err
	}
	_, dry := fx.(*output.DryRun)
	return Report{Released: reportOf(out.Released), Swept: reportOf(out.Swept), dryRun: dry}, nil
}

// runURL is the URL of the GitHub Actions workflow run modyard runs in, or ""
// outside one.
func runURL(getenv func(string) string) string {
	server, repo, id := getenv("GITHUB_SERVER_URL"), getenv("GITHUB_REPOSITORY"), getenv("GITHUB_RUN_ID")
	if server == "" || repo == "" || id == "" {
		return ""
	}
	return strings.TrimSuffix(server, "/") + "/" + repo + "/actions/runs/" + id
}

// reportOf returns the report rows of ps, empty and never null when there are
// none.
func reportOf(ps []Published) []ReportRelease {
	out := []ReportRelease{}
	for _, p := range ps {
		out = append(out, ReportRelease{Path: p.Path, Module: p.Module, Version: p.Version, Tag: p.Tag, Level: p.Level, ReleaseURL: p.ReleaseURL})
	}
	return out
}

// human prints every tag created and every Release created for an existing
// tag, or "nothing to release" when there was neither. A dry run has already
// printed what it would do, so it adds nothing more.
func (r Report) human(w io.Writer) error {
	var b strings.Builder
	switch {
	case len(r.Released) == 0 && len(r.Swept) == 0:
		b.WriteString("nothing to release\n")
	case r.dryRun:
	default:
		for _, rel := range r.Released {
			fmt.Fprintf(&b, "released %s %s as %s: %s\n", rel.Path, rel.Version, rel.Tag, rel.ReleaseURL)
		}
		for _, rel := range r.Swept {
			fmt.Fprintf(&b, "created the missing release of %s: %s\n", rel.Tag, rel.ReleaseURL)
		}
	}
	_, err := io.WriteString(w, b.String())
	return err
}
