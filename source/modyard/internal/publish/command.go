package publish

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"go.vipengele.org/cli/spec"

	"github.com/vipengele/modyard/internal/git"
	"github.com/vipengele/modyard/internal/github"
	"github.com/vipengele/modyard/internal/output"
	"github.com/vipengele/modyard/internal/release"
)

// Name is the command's name, and the command of its JSON envelope.
const Name = "publish"

// The flags of "publish".
var (
	// BranchFlag names the branch the release commit must be on.
	BranchFlag = spec.StringFlag("branch", "the branch the release commit must be on", spec.Default(DefaultBranch))
	// VerifyFlag verifies the versions the run released.
	VerifyFlag = spec.BoolFlag("verify", "verify that every version this run released resolves and matches the go.sum lines of its release")
	// VerifyOnlyFlag verifies the versions of --tags and publishes nothing.
	VerifyOnlyFlag = spec.BoolFlag("verify-only", "publish nothing and verify the versions of --tags")
	// TagsFlag names the tags --verify-only verifies.
	TagsFlag = spec.StringFlag("tags", "the tags --verify-only verifies, separated by commas")
	// TimeoutFlag bounds how long verifying waits for the versions to resolve,
	// how long each download may run, and how long each --build build may run.
	TimeoutFlag = spec.StringFlag("timeout", "how long verifying waits for the versions to resolve; no single download or --build build runs longer", spec.Default(DefaultTimeout.String()))
	// BuildFlag builds the released dependents when verifying.
	BuildFlag = spec.BoolFlag("build", "when verifying, also build every released dependent with a clean module cache; needs HEAD checked out at the release commit of every tag")
)

// Report is the data of "modyard publish" in its JSON envelope.
type Report struct {
	// Released are the tags this run created, in level order. It is empty,
	// never null, when none was.
	Released []ReportRelease `json:"released"`
	// Swept are the tags that existed without a GitHub Release and got one
	// this run, in level order. It is empty, never null, when none did.
	Swept []ReportRelease `json:"swept"`
	// Floated are the floating major tags this run moved to the release
	// commit, or in a dry run would move. It is empty, never null, when none
	// did.
	Floated []ReportFloat `json:"floated"`
	// Verification is what --verify found, or the error that stopped it
	// after the run released. It is omitted without --verify and in a dry
	// run, which releases nothing to verify.
	Verification *Verification `json:"verification,omitempty"`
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

// ReportFloat is one floating major tag and the release commit it points to.
type ReportFloat struct {
	Tag    string `json:"tag"`
	Commit string `json:"commit"`
}

// CommandDeps are the seams of the command.
type CommandDeps struct {
	// Run runs git. Nil means the git binary.
	Run git.Runner
	// GitHub returns the client of the repository at dir, which run runs git
	// in and getenv reads the environment of. Nil means [release.NewGitHub].
	GitHub func(dir string, run git.Runner, getenv func(string) string) (github.Client, error)
	// Go runs the go command when verifying. Nil means [RunGo].
	Go GoRunner
	// Now and Sleep pace the retries of verifying. Nil means [time.Now] and
	// [time.Sleep].
	Now   func() time.Time
	Sleep func(time.Duration)
	// TempDir creates the temporary directories of verifying. Nil means
	// [TempDir].
	TempDir func() (string, error)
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
	if d.Go == nil {
		d.Go = RunGo
	}
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.Sleep == nil {
		d.Sleep = time.Sleep
	}
	if d.TempDir == nil {
		d.TempDir = TempDir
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
			"A module that sets float_major then has its floating major tag, <prefix>vN, or\n" +
			"vN for an empty prefix, moved to the release commit and force-pushed alone, when\n" +
			"the version it releases is v1.0.0 or later and not a pre-release. A failure moving\n" +
			"it leaves the version tags pushed, and the next run does not retry it.\n" +
			"With --dry-run, print the tags, releases and floating tags instead of creating them.\n" +
			"With --verify, then prove that every version the run released is what consumers\n" +
			"get: it resolves from its origin, retried until --timeout, with go.sum hashes equal\n" +
			"to those its release commit records in its workspace dependents. --build also\n" +
			"builds every released dependent with a clean module cache; it builds the working\n" +
			"tree, so it refuses a tag whose commit is not HEAD, and stops each build still\n" +
			"running after --timeout. A verification that fails still prints what the run\n" +
			"released before the failure. A dry run releases nothing, so it verifies\n" +
			"nothing. --verify-only publishes nothing and verifies the versions --tags names.",
		Flags: []spec.Flag{BranchFlag, VerifyFlag, VerifyOnlyFlag, TagsFlag, TimeoutFlag, BuildFlag, output.DryRunFlag, output.JSONFlag},
		Run: func(ctx context.Context, inv *spec.Invocation) error {
			p := output.PrinterFor(inv)
			vo, err := verifyOptionsOf(inv)
			if err != nil {
				return p.PrintError(Name, err)
			}
			if vo.only {
				v, err := verifyOnly(ctx, d, inv, vo)
				if err != nil {
					return p.PrintError(Name, err)
				}
				if err := p.Print(Name, v, v.human); err != nil {
					return err
				}
				return v.Err()
			}
			rep, err := run(ctx, d, inv, vo)
			if err != nil {
				return p.PrintError(Name, err)
			}
			if err := p.Print(Name, rep, rep.human); err != nil {
				return err
			}
			return rep.Verification.Err()
		},
	}
}

// verifyOptions are the verification flags of one run.
type verifyOptions struct {
	// verify and only are --verify and --verify-only.
	verify, only bool
	tags         []string
	opts         VerifyOptions
}

// verifyOptionsOf reads the verification flags of inv. --verify with
// --verify-only, --tags without --verify-only, --verify-only without --tags,
// --build without verifying and a --timeout that is not a positive duration
// are usage errors.
func verifyOptionsOf(inv *spec.Invocation) (verifyOptions, error) {
	o := verifyOptions{verify: VerifyFlag.Get(inv), only: VerifyOnlyFlag.Get(inv)}
	for _, t := range strings.Split(TagsFlag.Get(inv), ",") {
		if t = strings.TrimSpace(t); t != "" {
			o.tags = append(o.tags, t)
		}
	}
	timeout, err := time.ParseDuration(TimeoutFlag.Get(inv))
	var problem string
	switch {
	case o.verify && o.only:
		problem = "--verify and --verify-only exclude each other"
	case len(o.tags) > 0 && !o.only:
		problem = "--tags needs --verify-only"
	case o.only && len(o.tags) == 0:
		problem = "--verify-only needs --tags"
	case BuildFlag.Get(inv) && !o.verify && !o.only:
		problem = "--build needs --verify or --verify-only"
	case err != nil || timeout <= 0:
		problem = fmt.Sprintf("--timeout %q is not a positive duration such as 5m", TimeoutFlag.Get(inv))
	}
	if problem != "" {
		return verifyOptions{}, &output.Error{Code: CodeUsage, Message: problem}
	}
	o.opts = VerifyOptions{Timeout: timeout, Build: BuildFlag.Get(inv), Dir: workDir(inv)}
	return o, nil
}

// verifyDeps are the seams of d that [Verify] reaches through, with g as its
// git.
func verifyDeps(d CommandDeps, g git.Git) VerifyDeps {
	return VerifyDeps{Git: g, Go: d.Go, Now: d.Now, Sleep: d.Sleep, TempDir: d.TempDir}
}

// verifyOnly verifies the tags of vo in the repository in the working
// directory of inv. Verifying changes nothing, so a dry run verifies too.
func verifyOnly(ctx context.Context, d CommandDeps, inv *spec.Invocation, vo verifyOptions) (*Verification, error) {
	g := git.NewWithRunner(workDir(inv), d.Run)
	targets, err := targetsOf(g, vo.tags)
	if err != nil {
		return nil, err
	}
	v, err := Verify(ctx, verifyDeps(d, g), targets, vo.opts)
	if err != nil {
		return nil, err
	}
	return &v, nil
}

// workDir is the directory of the invocation, the working directory of the
// process when the environment names none.
func workDir(inv *spec.Invocation) string {
	if inv.Env.WorkDir == "" {
		return "."
	}
	return inv.Env.WorkDir
}

// run publishes the release plan of the repository in the working directory
// of inv and, under --verify and outside a dry run, verifies what it
// released. A verification that fails once tags are pushed leaves the
// report of what was released, with the failure in its Verification, so the
// release is printed before the failure is returned.
func run(ctx context.Context, d CommandDeps, inv *spec.Invocation, vo verifyOptions) (Report, error) {
	dir := workDir(inv)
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
	_, dry := fx.(*output.DryRun)
	if vo.verify && vo.opts.Build && !dry {
		pending := res.Pending()
		pre := make([]Target, len(pending))
		for i, r := range pending {
			pre[i] = Target{Release: r, Commit: res.Commit}
		}
		if err := RequireHead(g, pre); err != nil {
			return Report{}, err
		}
	}
	out, err := Publish(PublishDeps{
		Git:     g,
		GitHub:  func() (github.Client, error) { return d.GitHub(dir, d.Run, getenv) },
		Effects: fx,
	}, res, PublishOptions{RunURL: runURL(getenv)})
	if err != nil {
		return Report{}, err
	}
	rep := Report{Released: reportOf(out.Released), Swept: reportOf(out.Swept), Floated: floatsOf(out.Floated), dryRun: dry}
	if !vo.verify || dry {
		return rep, nil
	}
	targets := make([]Target, len(out.Released))
	for i, p := range out.Released {
		targets[i] = Target{Release: p.Release, Commit: res.Commit, Workspace: res.Workspace}
	}
	v, err := Verify(ctx, verifyDeps(d, g), targets, vo.opts)
	if err != nil {
		v = failedVerification(err)
	}
	rep.Verification = &v
	return rep, nil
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

// floatsOf returns the report rows of fs, empty and never null when there are
// none.
func floatsOf(fs []Floated) []ReportFloat {
	out := []ReportFloat{}
	for _, f := range fs {
		out = append(out, ReportFloat{Tag: f.Tag, Commit: f.Commit})
	}
	return out
}

// human prints every tag created and every Release created for an existing
// tag and every floating tag moved, or "nothing to release" when there was
// none, then one line for every version verified. A dry run has already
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
		for _, f := range r.Floated {
			fmt.Fprintf(&b, "moved the floating tag %s to %s\n", f.Tag, f.Commit)
		}
	}
	if r.Verification != nil {
		r.Verification.lines(&b)
	}
	_, err := io.WriteString(w, b.String())
	return err
}
