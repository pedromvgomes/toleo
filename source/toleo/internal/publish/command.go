package publish

import (
	"cmp"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing/fstest"
	"time"

	"go.vipengele.org/cli/spec"

	"github.com/pedromvgomes/toleo/internal/forge"
	"github.com/pedromvgomes/toleo/internal/git"
	"github.com/pedromvgomes/toleo/internal/language"
	"github.com/pedromvgomes/toleo/internal/output"
	"github.com/pedromvgomes/toleo/internal/platform"
	"github.com/pedromvgomes/toleo/internal/platform/githubactions"
	"github.com/pedromvgomes/toleo/internal/release"
)

// Name is the command's name, and the command of its JSON envelope.
const Name = "publish"

// The flags of "publish".
var (
	// BranchFlag names the branch the release commit must be on.
	BranchFlag = spec.StringFlag("branch", "the branch the release commit must be on", spec.Default(DefaultBranch))
	// VerifyFlag verifies the versions the run released.
	VerifyFlag = spec.BoolFlag("verify", "verify that every version this run released is on its registry and matches its release")
	// VerifyOnlyFlag verifies the versions of --tags and publishes nothing.
	VerifyOnlyFlag = spec.BoolFlag("verify-only", "publish nothing and verify the versions of --tags")
	// TagsFlag names the tags --verify-only verifies or --finalize publishes.
	TagsFlag = spec.StringFlag("tags", "the tags --verify-only verifies or --finalize publishes, separated by commas")
	// TimeoutFlag bounds how long verifying waits for the versions to resolve,
	// how long each download may run, and how long each --build build may run.
	TimeoutFlag = spec.StringFlag("timeout", "how long verifying waits for the versions to resolve; no single download, registry request or --build build runs longer", spec.Default(DefaultTimeout.String()))
	// BuildFlag builds the released dependents when verifying.
	BuildFlag = spec.BoolFlag("build", "when verifying, also build every released dependent with a clean module cache; needs HEAD checked out at the release commit of every tag")
	// ModuleFlag narrows --assets and --finalize to one module.
	ModuleFlag = spec.StringFlag("module", "with --assets or --finalize, publish only the planned release of the module in this directory, once the planned releases it requires are tagged")
	// PlanFlag reports what publishing has left to do and changes nothing.
	PlanFlag = spec.BoolFlag("plan", "change nothing and list the planned tags that are pending, and those tagged whose release is a draft or missing")
	// AssetsFlag names the directory of the files to attach to draft releases.
	AssetsFlag = spec.StringFlag("assets", "tag the pending versions and attach the files of <dir>/<tag>/ to each pending or unfinished tag's draft release, publishing none")
	// FinalizeFlag publishes the draft or missing releases of tagged versions.
	FinalizeFlag = spec.BoolFlag("finalize", "publish the release of every tag whose release is a draft or missing, or of --tags, then move the floating tags")
	// CleanupFlag removes the go.work replaces of released versions through a merged pull request.
	CleanupFlag = spec.BoolFlag("cleanup", "remove the versioned go.work replaces of every planned version whose tag exists, through a pull request from "+CleanupBranch+" that is squash-merged once its diff is exactly those removals")
)

// Report is the data of "toleo publish" in its JSON envelope.
type Report struct {
	// Released are the tags this run created, in level order. It is empty,
	// never null, when none was.
	Released []ReportRelease `json:"released"`
	// Swept are the tags that existed without a GitHub Release and got one
	// this run, in level order: a draft under --assets, else a published one.
	// It is empty, never null, when none did.
	Swept []ReportRelease `json:"swept"`
	// Published are the tags whose draft GitHub Release this run published, in
	// level order. It is empty, never null, when none was.
	Published []ReportRelease `json:"published"`
	// Drafts are the draft Releases --assets created or reused, with the files
	// it attached, in level order. It is empty, never null, without --assets.
	Drafts []ReportDraft `json:"drafts"`
	// Floated are the floating major tags this run moved to the release
	// commit, or in a dry run would move. It is empty, never null, when none
	// did.
	Floated []ReportFloat `json:"floated"`
	// Verification is what --verify found, or the error that stopped it
	// after the run released. It is omitted without --verify and in a dry
	// run, which releases nothing to verify.
	Verification *Verification `json:"verification,omitempty"`
	// Cleanup is what --cleanup removed from go.work and the pull request it
	// went through. It is omitted without --cleanup.
	Cleanup *ReportCleanup `json:"cleanup,omitempty"`
	// dryRun is true when nothing was changed. The changes a dry run would
	// make are printed as it reaches them, so the human output adds nothing.
	dryRun bool
	// assets is true under --assets, whose releases are drafts.
	assets bool
}

// ReportCleanup is what --cleanup removed and how.
type ReportCleanup struct {
	// Branch is the branch pushed, empty when nothing was removed.
	Branch string `json:"branch"`
	// PullRequest is the pull request opened or updated, omitted when nothing
	// was removed. Its number and URL are zero in a dry run that would open it.
	PullRequest *ReportPullRequest `json:"pull_request,omitempty"`
	// Removed are the replaces removed from go.work, as
	// "<module> <version> => <dir>". It is empty, never null, when there were
	// none.
	Removed []string `json:"removed"`
	// Merged is true once the pull request is merged, false in a dry run.
	Merged bool `json:"merged"`
}

// ReportPullRequest is a pull request a run opened or updated.
type ReportPullRequest struct {
	Number int    `json:"number"`
	URL    string `json:"url"`
}

// ReportDraft is one draft GitHub Release and the files attached to it.
type ReportDraft struct {
	Tag string `json:"tag"`
	// ReleaseURL is empty in a dry run that would create the draft.
	ReleaseURL string `json:"release_url"`
	// Assets are the names of the files attached, empty and never null when
	// the tag has none.
	Assets []string `json:"assets"`
}

// PlanReport is the data of "toleo publish --plan" in its JSON envelope.
type PlanReport struct {
	// Pending are the planned versions whose tag does not exist, in level
	// order. It is empty, never null, when there are none.
	Pending []PlanEntry `json:"pending"`
	// Unfinished are the planned versions whose tag exists and whose GitHub
	// Release is a draft or missing, in level order. It is empty, never null,
	// when there are none.
	Unfinished []PlanEntry `json:"unfinished"`
}

// PlanEntry is one planned version and the release commit its tag points to,
// or is to point to.
type PlanEntry struct {
	Tag     string `json:"tag"`
	Module  string `json:"module"`
	Path    string `json:"path"`
	Version string `json:"version"`
	Level   int    `json:"level"`
	Commit  string `json:"commit"`
	// Channel is "stable", or "beta" for a version with a pre-release suffix.
	Channel string `json:"channel"`
	// Latest is true for a stable version that no higher stable version of the
	// module exceeds.
	Latest bool `json:"latest"`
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
	// Forge returns the forge client of the repository at dir, which run runs git
	// in and getenv reads the environment of. Nil means [release.NewGitHub].
	Forge func(dir string, run git.Runner, getenv func(string) string) (forge.Forge, error)
	// Go runs the go command when verifying. Nil means [RunGo].
	Go GoRunner
	// Now and Sleep pace the retries of verifying. Nil means [time.Now] and
	// [time.Sleep].
	Now   func() time.Time
	Sleep func(time.Duration)
	// TempDir creates the temporary directories of verifying. Nil means
	// [TempDir].
	TempDir func() (string, error)
	// HTTP sends the requests that verify a version against a registry. Nil
	// means [http.DefaultClient]; each request is bounded by its context.
	HTTP language.HTTPClient
}

// Command returns the "publish" command, run in the working directory of its
// invocation.
func Command(d CommandDeps) *spec.Command {
	if d.Run == nil {
		d.Run = git.RunGit
	}
	if d.Forge == nil {
		d.Forge = release.NewGitHub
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
	if d.HTTP == nil {
		d.HTTP = http.DefaultClient
	}
	return &spec.Command{
		Name:    Name,
		Summary: "Tag the merged release plan and create its GitHub Releases",
		Description: "Tag every version the release plan at HEAD calls for on the commit that merged\n" +
			"the plan, which --branch must reach, in dependency order, and push the tags to\n" +
			"origin in one atomic push. Then create the GitHub Release of every planned tag\n" +
			"that has none, and publish every draft one, with the version's section of the\n" +
			"module's CHANGELOG.md as its notes, as the user GH_TOKEN, GITHUB_TOKEN or\n" +
			"`gh auth token` authenticates.\n" +
			"A module whose tree moved since it was planned, or whose go.mod breaks a\n" +
			"guardrail, refuses the whole release and nothing is tagged. A tag that cannot\n" +
			"be created or pushed deletes the tags the run created, so nothing reaches\n" +
			"origin. A failure after the push leaves tags without published Releases, which\n" +
			"the next run finishes.\n" +
			"While " + githubactions.ShipPath + " at HEAD names a scaffold contract\n" +
			"below 3, or none, a pending pre-release, or stable version of an older line, is\n" +
			"refused, by --plan and --assets too. Those two also refuse such a version whose\n" +
			"tag exists and whose Release is a draft or missing.\n" +
			"A module that sets float_major then has its floating major tag, <prefix>vN, or\n" +
			"vN for an empty prefix, moved to the release commit and force-pushed alone, when\n" +
			"the version it releases is v1.0.0 or later and not a pre-release. A failure moving\n" +
			"it leaves the version tags pushed, and the next run does not retry it.\n" +
			"With --dry-run, print the tags, releases and floating tags instead of creating them.\n" +
			"With --verify, then prove that every version the run released is what consumers\n" +
			"get: a Go module resolves from its origin, retried until --timeout, with go.sum\n" +
			"hashes equal to those its release commit records in its workspace dependents. A\n" +
			"TypeScript package is looked up on its registry and must record no gitHead or the\n" +
			"release commit; NPM_TOKEN is sent as a bearer token to the registry NPM_REGISTRY\n" +
			"names, else npmjs.org, over https or to a loopback host only. --build also\n" +
			"builds every released dependent with a clean module cache; it builds the working\n" +
			"tree, so it refuses a tag whose commit is not HEAD, and stops each build still\n" +
			"running after --timeout. A verification that fails still prints what the run\n" +
			"released before the failure. A dry run releases nothing, so it verifies\n" +
			"nothing. --verify-only publishes nothing and verifies the versions --tags names.\n" +
			"A release can also be published in phases, so its artifacts are built before the\n" +
			"tag exists and attached before the Release is public. --plan changes nothing and\n" +
			"lists the pending versions, whose tag does not exist, and the unfinished ones,\n" +
			"whose tag exists and whose Release is a draft or missing, each with its release\n" +
			"commit. --assets <dir> tags and pushes the pending versions, then gives every\n" +
			"pending and unfinished tag a draft Release and attaches the files of\n" +
			"<dir>/<tag>/, replacing an asset of the same name; it publishes nothing. A\n" +
			"directory for any other tag is refused. --finalize publishes the release of every\n" +
			"unfinished tag, or of the tags --tags names, then moves their floating tags and,\n" +
			"with --verify, verifies them. Running it again does nothing.\n" +
			"--module <dir> narrows --assets or --finalize to the planned release of the module\n" +
			"in that directory, so a pipeline can publish one module at a time; a module the\n" +
			"plan does not release has nothing to do, and one with a planned requirement that\n" +
			"has no tag yet is refused, with --dry-run too.\n" +
			"--cleanup removes from the go.work that the tip of --branch on origin tracks the\n" +
			"versioned replaces of the planned versions whose tags exist, keeping those of\n" +
			"versions not yet tagged. It commits the removal on " + CleanupBranch + ", force-pushes it,\n" +
			"opens or updates the one pull request from it, and squash-merges it only when\n" +
			"its diff is exactly those removals and its head is the pushed commit; otherwise\n" +
			"the pull request is left open and the run fails naming why. An untracked go.work,\n" +
			"or one with nothing to remove, changes nothing.",
		Flags: []spec.Flag{BranchFlag, PlanFlag, AssetsFlag, FinalizeFlag, CleanupFlag, ModuleFlag, VerifyFlag, VerifyOnlyFlag, TagsFlag, TimeoutFlag, BuildFlag, output.DryRunFlag, output.JSONFlag},
		Run: func(ctx context.Context, inv *spec.Invocation) error {
			p := output.PrinterFor(inv)
			o, err := optionsOf(inv)
			if err != nil {
				return p.PrintError(Name, err)
			}
			switch {
			case o.plan:
				rep, err := planOf(d, inv)
				if err != nil {
					return p.PrintError(Name, err)
				}
				return p.Print(Name, rep, rep.human)
			case o.cleanup:
				rep, err := cleanupOf(d, inv)
				if err != nil {
					return p.PrintError(Name, err)
				}
				return p.Print(Name, rep, rep.human)
			case o.only:
				v, err := verifyOnly(ctx, d, inv, o)
				if err != nil {
					return p.PrintError(Name, err)
				}
				if err := p.Print(Name, v, v.human); err != nil {
					return err
				}
				return v.Err()
			}
			rep, err := run(ctx, d, inv, o)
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

// options are the flags of one run that choose what it does.
type options struct {
	// verify and only are --verify and --verify-only.
	verify, only bool
	// plan, finalize and cleanup are --plan, --finalize and --cleanup.
	plan, finalize, cleanup bool
	// assets is the directory --assets names, "" without it.
	assets string
	// module is the directory --module names, "" without it.
	module string
	tags   []string
	opts   VerifyOptions
}

// optionsOf reads the flags of inv. More than one of --plan, --assets,
// --finalize, --cleanup and --verify-only, --verify with --verify-only, --plan,
// --cleanup or --assets, --tags without --verify-only or --finalize, --verify-only without
// --tags, --module without --assets or --finalize or with --tags, --build without verifying and a --timeout that is not a positive
// duration are usage errors.
func optionsOf(inv *spec.Invocation) (options, error) {
	o := options{
		verify: VerifyFlag.Get(inv), only: VerifyOnlyFlag.Get(inv),
		plan: PlanFlag.Get(inv), finalize: FinalizeFlag.Get(inv), cleanup: CleanupFlag.Get(inv), assets: AssetsFlag.Get(inv), module: ModuleFlag.Get(inv),
	}
	for _, t := range strings.Split(TagsFlag.Get(inv), ",") {
		if t = strings.TrimSpace(t); t != "" {
			o.tags = append(o.tags, t)
		}
	}
	var modes []string
	for _, m := range []struct {
		name string
		set  bool
	}{{"--plan", o.plan}, {"--assets", o.assets != ""}, {"--finalize", o.finalize}, {"--cleanup", o.cleanup}, {"--verify-only", o.only}} {
		if m.set {
			modes = append(modes, m.name)
		}
	}
	timeout, err := time.ParseDuration(TimeoutFlag.Get(inv))
	var problem string
	switch {
	case len(modes) > 1:
		problem = strings.Join(modes, " and ") + " exclude each other"
	case o.verify && len(modes) == 1 && !o.finalize:
		problem = "--verify and " + modes[0] + " exclude each other"
	case len(o.tags) > 0 && !o.only && !o.finalize:
		problem = "--tags needs --verify-only or --finalize"
	case o.module != "" && !o.finalize && o.assets == "":
		problem = "--module needs --assets or --finalize"
	case o.module != "" && len(o.tags) > 0:
		problem = "--module and --tags exclude each other"
	case o.only && len(o.tags) == 0:
		problem = "--verify-only needs --tags"
	case BuildFlag.Get(inv) && !o.verify && !o.only:
		problem = "--build needs --verify or --verify-only"
	case err != nil || timeout <= 0:
		problem = fmt.Sprintf("--timeout %q is not a positive duration such as 5m", TimeoutFlag.Get(inv))
	}
	if problem != "" {
		return options{}, &output.Error{Code: CodeUsage, Message: problem}
	}
	o.opts = VerifyOptions{Timeout: timeout, Build: BuildFlag.Get(inv), Dir: workDir(inv)}
	return o, nil
}

// verifyDeps are the seams of d that [Verify] reaches through, with g as its
// git and getenv as its environment.
func verifyDeps(d CommandDeps, g git.Git, getenv func(string) string) VerifyDeps {
	return VerifyDeps{Git: g, RunGit: d.Run, Run: d.Go, Now: d.Now, Sleep: d.Sleep, TempDir: d.TempDir, HTTP: d.HTTP, Getenv: getenv}
}

// envOf reads the environment of inv.
func envOf(inv *spec.Invocation) func(string) string {
	return func(key string) string {
		v, _ := inv.Env.LookupEnv(key)
		return v
	}
}

// verifyOnly verifies the tags of o in the repository in the working
// directory of inv. Verifying changes nothing, so a dry run verifies too.
func verifyOnly(ctx context.Context, d CommandDeps, inv *spec.Invocation, o options) (*Verification, error) {
	g := git.NewWithRunner(workDir(inv), d.Run)
	targets, err := targetsOf(g, o.tags)
	if err != nil {
		return nil, err
	}
	v, err := Verify(ctx, verifyDeps(d, g, envOf(inv)), targets, o.opts)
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

// session is what every publishing run of one invocation shares: its git,
// its release plan and its GitHub client, built at most once.
type session struct {
	dir      string
	getenv   func(string) string
	platform platform.Platform
	git      git.Git
	res      Result
	client   func() (forge.Forge, error)
}

// open determines the release plan of the repository in the working directory
// of inv.
func open(d CommandDeps, inv *spec.Invocation) (session, error) {
	s := session{dir: workDir(inv)}
	s.getenv = envOf(inv)
	s.platform = githubactions.New(inv.Env.LookupEnv)
	s.git = git.NewWithRunner(s.dir, d.Run)
	s.client = sync.OnceValues(func() (forge.Forge, error) { return d.Forge(s.dir, d.Run, s.getenv) })
	res, err := Determine(Deps{FS: os.DirFS(s.dir), Git: s.git}, Options{Branch: BranchFlag.Get(inv)})
	if err != nil {
		return session{}, err
	}
	s.res = res
	return s, nil
}

// planOf reports what publishing the release plan in the working directory of
// inv has left to do. It changes nothing and does not need HEAD to be the
// release commit.
func planOf(d CommandDeps, inv *spec.Invocation) (PlanReport, error) {
	s, err := open(d, inv)
	if err != nil {
		return PlanReport{}, err
	}
	if err := checkShip(s.git, s.res.Pending()); err != nil {
		return PlanReport{}, err
	}
	st, err := Plan(s.client, s.res)
	if err != nil {
		return PlanReport{}, err
	}
	if err := checkShip(s.git, st.Unfinished); err != nil {
		return PlanReport{}, err
	}
	entries := func(rels []Release) []PlanEntry {
		out := []PlanEntry{}
		for _, r := range rels {
			out = append(out, PlanEntry{Tag: r.Tag, Module: r.Module, Path: r.Path, Version: r.Version, Level: r.Level, Commit: s.res.Commit, Channel: r.Channel, Latest: r.Latest})
		}
		return out
	}
	return PlanReport{Pending: entries(st.Pending), Unfinished: entries(st.Unfinished)}, nil
}

// cleanupOf removes the go.work replaces of the released versions of the
// release plan in the working directory of inv, merging into --branch.
func cleanupOf(d CommandDeps, inv *spec.Invocation) (Report, error) {
	s, err := open(d, inv)
	if err != nil {
		return Report{}, err
	}
	fx := output.EffectsFor(inv)
	_, dry := fx.(*output.DryRun)
	c, err := Cleanup(CleanupDeps{Git: s.git, Forge: s.client, Effects: fx, Dir: s.dir}, s.res, CleanupOptions{Base: BranchFlag.Get(inv)})
	if err != nil {
		return Report{}, err
	}
	rc := &ReportCleanup{Branch: c.Branch, Removed: c.Removed, Merged: c.Merged}
	if c.PullRequest != nil {
		rc.PullRequest = &ReportPullRequest{Number: c.PullRequest.Number, URL: c.PullRequest.URL}
	}
	return Report{Released: []ReportRelease{}, Swept: []ReportRelease{}, Published: []ReportRelease{},
		Drafts: []ReportDraft{}, Floated: []ReportFloat{}, Cleanup: rc, dryRun: dry}, nil
}

// assetDir is the directory --assets names, relative to the working directory
// of inv. A directory that does not exist is a usage error when st has a tag
// to attach files to, and an empty directory otherwise.
func assetDir(inv *spec.Invocation, name string, st Stages) (AssetDir, error) {
	if !filepath.IsAbs(name) {
		name = filepath.Join(workDir(inv), name)
	}
	info, err := os.Stat(name)
	switch {
	case err == nil && info.IsDir():
		return AssetDir{FS: os.DirFS(name), Name: name}, nil
	case len(st.Pending)+len(st.Unfinished) > 0:
		return AssetDir{}, &output.Error{Code: CodeUsage, Message: fmt.Sprintf("--assets %s is not a directory", name)}
	}
	return AssetDir{FS: fstest.MapFS{}, Name: name}, nil
}

// run publishes the release plan of the repository in the working directory
// of inv, in the phase o names, and, under --verify and outside a dry run,
// verifies what it published. A verification that fails once tags are pushed
// leaves the report of what was released, with the failure in its
// Verification, so the release is printed before the failure is returned.
func run(ctx context.Context, d CommandDeps, inv *spec.Invocation, o options) (Report, error) {
	s, err := open(d, inv)
	if err != nil {
		return Report{}, err
	}
	fx := output.EffectsFor(inv)
	_, dry := fx.(*output.DryRun)
	pd := PublishDeps{Git: s.git, Forge: s.client, Effects: fx}
	po := PublishOptions{}
	po.RunURL, _ = s.platform.RunURL()
	needHead := func(rels []Release) error {
		if !o.verify || !o.opts.Build || dry {
			return nil
		}
		pre := make([]Target, len(rels))
		for i, r := range rels {
			pre[i] = Target{Release: r, Commit: s.res.Commit}
		}
		return RequireHead(s.git, pre)
	}

	if o.module != "" {
		if s.res, err = s.res.forModule(o.module); err != nil {
			return Report{}, err
		}
	}
	// --finalize tags nothing and feeds no ship stage, so only the other phases
	// need the ship workflow. The pending versions are checked before any GitHub
	// lookup, which would otherwise hide the refusal behind its own failure.
	if !o.finalize {
		if err := checkShip(s.git, s.res.Pending()); err != nil {
			return Report{}, err
		}
	}
	var out Outcome
	var verified []Published
	switch {
	case o.assets != "":
		st, err := Plan(s.client, s.res)
		if err != nil {
			return Report{}, err
		}
		// The ship stage takes the unfinished versions too.
		if err := checkShip(s.git, st.Unfinished); err != nil {
			return Report{}, err
		}
		dir, err := assetDir(inv, o.assets, st)
		if err != nil {
			return Report{}, err
		}
		if out, err = Assets(pd, s.res, st, dir, po); err != nil {
			return Report{}, err
		}
	case o.finalize:
		st, err := Plan(s.client, s.res)
		if err == nil {
			st, err = st.only(s.res, o.tags)
		}
		if err == nil {
			err = needHead(st.Unfinished)
		}
		if err != nil {
			return Report{}, err
		}
		if out, err = Finalize(pd, s.res, st, po); err != nil {
			return Report{}, err
		}
		verified = slices.Concat(out.Swept, out.Published)
		slices.SortStableFunc(verified, func(a, b Published) int {
			return cmp.Or(cmp.Compare(a.Level, b.Level), cmp.Compare(a.Path, b.Path))
		})
	default:
		if err := needHead(s.res.Pending()); err != nil {
			return Report{}, err
		}
		if out, err = Publish(pd, s.res, po); err != nil {
			return Report{}, err
		}
		verified = out.Released
	}
	rep := Report{
		Released: reportOf(out.Released), Swept: reportOf(out.Swept), Published: reportOf(out.Published),
		Drafts: draftsOf(out.Drafts), Floated: floatsOf(out.Floated), dryRun: dry, assets: o.assets != "",
	}
	if !o.verify || dry {
		return rep, nil
	}
	targets := make([]Target, len(verified))
	for i, p := range verified {
		targets[i] = Target{Release: p.Release, Commit: s.res.Commit, Workspace: s.res.Workspace, Config: s.res.Config}
	}
	v, err := Verify(ctx, verifyDeps(d, s.git, s.getenv), targets, o.opts)
	if err != nil {
		v = failedVerification(err)
	}
	rep.Verification = &v
	return rep, nil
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

// draftsOf returns the report rows of ds, empty and never null when there are
// none.
func draftsOf(ds []Draft) []ReportDraft {
	out := []ReportDraft{}
	for _, d := range ds {
		out = append(out, ReportDraft(d))
	}
	return out
}

// floatsOf returns the report rows of fs, empty and never null when there are
// none.
func floatsOf(fs []Floated) []ReportFloat {
	out := []ReportFloat{}
	for _, f := range fs {
		out = append(out, ReportFloat(f))
	}
	return out
}

// human prints every tag created, every Release created or published and
// every floating tag moved, or under --assets every tag created and every
// draft with its files, or under --cleanup what it removed, or "nothing to
// release" when the run did none of that, then one line for every version verified. A dry run has already
// printed what it would do, so it adds nothing more.
func (r Report) human(w io.Writer) error {
	var b strings.Builder
	switch {
	case r.Cleanup != nil:
		r.Cleanup.lines(&b, r.dryRun)
	case len(r.Released)+len(r.Swept)+len(r.Published)+len(r.Drafts) == 0:
		b.WriteString("nothing to release\n")
	case r.dryRun:
	case r.assets:
		for _, rel := range r.Released {
			fmt.Fprintf(&b, "tagged %s %s as %s\n", rel.Path, rel.Version, rel.Tag)
		}
		for _, d := range r.Drafts {
			fmt.Fprintf(&b, "draft release of %s: %s", d.Tag, d.ReleaseURL)
			if len(d.Assets) > 0 {
				fmt.Fprintf(&b, " with %s", strings.Join(d.Assets, ", "))
			}
			b.WriteString("\n")
		}
	default:
		for _, rel := range r.Released {
			fmt.Fprintf(&b, "released %s %s as %s: %s\n", rel.Path, rel.Version, rel.Tag, rel.ReleaseURL)
		}
		for _, rel := range r.Swept {
			fmt.Fprintf(&b, "created the missing release of %s: %s\n", rel.Tag, rel.ReleaseURL)
		}
		for _, rel := range r.Published {
			fmt.Fprintf(&b, "published the draft release of %s: %s\n", rel.Tag, rel.ReleaseURL)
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

// lines prints "no go.work replaces to remove" when c removed nothing, and
// otherwise, outside a dry run, which has already printed what it would do,
// each replace removed and the pull request merged.
func (c ReportCleanup) lines(b *strings.Builder, dryRun bool) {
	switch {
	case len(c.Removed) == 0:
		b.WriteString("no go.work replaces to remove\n")
	case dryRun:
	default:
		for _, r := range c.Removed {
			fmt.Fprintf(b, "removed the go.work replace %s\n", r)
		}
		fmt.Fprintf(b, "merged pull request #%d: %s\n", c.PullRequest.Number, c.PullRequest.URL)
	}
}

// human prints one line per pending and per unfinished version, or "nothing
// to release" when there is none.
func (r PlanReport) human(w io.Writer) error {
	var b strings.Builder
	if len(r.Pending)+len(r.Unfinished) == 0 {
		b.WriteString("nothing to release\n")
	}
	for _, e := range r.Pending {
		fmt.Fprintf(&b, "pending %s: %s %s at %s\n", e.Tag, e.Path, e.Version, e.Commit)
	}
	for _, e := range r.Unfinished {
		fmt.Fprintf(&b, "unfinished %s: %s %s at %s\n", e.Tag, e.Path, e.Version, e.Commit)
	}
	_, err := io.WriteString(w, b.String())
	return err
}
