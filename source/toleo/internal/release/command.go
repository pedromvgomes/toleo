package release

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing/fstest"
	"time"

	"go.vipengele.org/cli/spec"

	"github.com/pedromvgomes/toleo/internal/forge"
	"github.com/pedromvgomes/toleo/internal/git"
	"github.com/pedromvgomes/toleo/internal/github"
	"github.com/pedromvgomes/toleo/internal/language"
	"github.com/pedromvgomes/toleo/internal/output"
	"github.com/pedromvgomes/toleo/internal/planfile"
	"github.com/pedromvgomes/toleo/internal/platform/githubactions"
	"github.com/pedromvgomes/toleo/internal/prompt"
)

const (
	// Name is the command's name, and the command of its JSON envelope.
	Name = "release"
	// CodeUsage is the error code of a flag value that cannot be parsed.
	CodeUsage = "usage"
	// CodeGuard is the error code of a release whose go.mod files the guardrails reject.
	CodeGuard = "guard"
	// CodeTidy is the error code of a release whose Go modules go mod tidy cannot tidy: the
	// go command fails, or a releasing module requires a module distributed as assets.
	CodeTidy = "tidy"
)

// The flags of the command. --bump, --skip, --force, --migrate and --notes take a comma-separated list, because
// a flag holds one value: --bump libs/a=minor,libs/b=v1.0.0.
var (
	// BetaFlag releases in the beta channel.
	BetaFlag = spec.BoolFlag("beta", "release the next beta of each module instead of a stable version")
	// NoPRFlag selects the mode that writes the release to the working tree and opens no
	// pull request.
	NoPRFlag = spec.BoolFlag("no-pr", "write the release to the working tree without opening a pull request")
	// BaseFlag names the branch the release pull request merges into.
	BaseFlag = spec.StringFlag("base", "the branch the release pull request merges into; the default branch of origin when unset")
	// YesFlag accepts every suggestion that no other flag answers.
	YesFlag = spec.BoolFlag("yes", "accept every suggested selection, version and notes text")
	// BumpFlag sets versions: module=keyword (major, minor, patch) or module=vX.Y.Z.
	BumpFlag = spec.StringFlag("bump", "versions as module=major|minor|patch|vX.Y.Z, comma-separated")
	// SkipFlag deselects modules from the release.
	SkipFlag = spec.StringFlag("skip", "modules to leave out of the release, comma-separated")
	// ForceFlag releases modules whether or not they changed.
	ForceFlag = spec.StringFlag("force", "modules to release although they have no changes since their latest tag, comma-separated")
	// MigrateFlag accepts the major-version migration of modules whose confirmed version
	// enters a new major version of 2 or higher.
	MigrateFlag = spec.StringFlag("migrate", "modules whose module path may move to a new major version, comma-separated")
	// NotesFlag replaces the generated notes of modules with the content of files.
	NotesFlag = spec.StringFlag("notes", "release notes as module=file, comma-separated; relative files are read from the working directory")
)

// Report is the data of "toleo release" in its JSON envelope.
type Report struct {
	// Head is the SHA of the commit the release is prepared at.
	Head string `json:"head"`
	// DryRun is true when nothing was written.
	DryRun bool `json:"dry_run"`
	// Releases are ordered by level, then directory. It is empty, never null, when nothing
	// releases.
	Releases []ReportRelease `json:"releases"`
	// Skipped are the modules that do not release although they changed, cascade or are
	// promoted, ordered by directory. It is empty, never null, when there are none.
	Skipped []ReportSkip `json:"skipped"`
	// UnreleasedDependents are the direct dependents of a forced module that do not release
	// with it, so they still require the version it replaces. It is empty, never null, when
	// there are none.
	UnreleasedDependents []ReportDependent `json:"unreleased_dependents"`
	// UpdatedRanges are the requirements, of packages that are no modules of their language, that exclude a
	// released version: their ranges are updated and the packages are not released. It is
	// empty, never null, when there are none.
	UpdatedRanges []ReportDependent `json:"updated_ranges"`
	// UnmetRequirements are the requirements of installed packages that the release leaves
	// on a version they exclude, with an empty version for a specifier that is no version
	// range. It is empty, never null, when there are none.
	UnmetRequirements []ReportDependent `json:"unmet_requirements"`
	// Changes are the files written, or that would be written in a dry run.
	Changes []ReportChange `json:"changes"`
	// Base is the branch the release pull request merges into, and Branch the release
	// branch. Both are absent with --no-pr.
	Base   string `json:"base,omitempty"`
	Branch string `json:"branch,omitempty"`
	// Commit is the message of the release commit, absent when nothing is committed.
	Commit string `json:"commit,omitempty"`
	// PullRequest is the release pull request, absent with --no-pr or when nothing releases.
	PullRequest *ReportPR `json:"pull_request,omitempty"`
}

// ReportPR is the release pull request.
type ReportPR struct {
	// Action is "create" for a pull request that is opened and "update" for an open one
	// that is updated.
	Action string `json:"action"`
	// Number and URL are absent in a dry run that would open the pull request.
	Number int    `json:"number,omitempty"`
	URL    string `json:"url,omitempty"`
	Title  string `json:"title"`
	Body   string `json:"body"`
}

// ReportRelease is one module's release.
type ReportRelease struct {
	Path string `json:"path"`
	// Module is the module path the release publishes under: the new path of a migrated module.
	Module string `json:"module"`
	// MigratedFrom is the module path before a major migration, empty for any other release.
	MigratedFrom string `json:"migrated_from,omitempty"`
	Previous     string `json:"previous"`
	Version      string `json:"version"`
	Level        int    `json:"level"`
	// Tree is the git tree hash of the module directory in the release commit.
	Tree string `json:"tree"`
	// Reason is "changed", "cascade", "promotion", the reason of a module released only to make
	// its beta stable, "override", the reason of a module released only
	// because it was forced, or of a module on a beta given another pre-release without
	// changes, or "joined", the reason of a module released only because a
	// requirement of its excludes a sibling's new version.
	Reason string `json:"reason"`
	Notes  string `json:"notes"`
	// Joined are the requirements that make the module join the release. It is empty, never
	// null, when there are none.
	Joined []ReportDependent `json:"joined"`
}

// ReportDependent is a requirement of a package on a module.
type ReportDependent struct {
	// Path is the dependent's directory.
	Path string `json:"path"`
	// Requires is the directory of the required module.
	Requires string `json:"requires"`
	// Version is the required version, as [Dependent.Version].
	Version string `json:"version"`
}

// ReportSkip is a module left out of the release although it changed, cascades or is promoted.
type ReportSkip struct {
	Path   string `json:"path"`
	Reason string `json:"reason"`
}

// ReportChange is one file of the release.
type ReportChange struct {
	File string `json:"file"`
	// Diff is the unified diff of the file, set in a dry run only.
	Diff string `json:"diff,omitempty"`
}

// CommandDeps are the seams of the command.
type CommandDeps struct {
	// Run runs git. Nil means the git binary.
	Run git.Runner
	// Now is the time the release notes are dated with. Nil means [time.Now].
	Now func() time.Time
	// Forge returns the forge client of the repository at dir, which run runs git in and getenv
	// reads the environment of. Nil means [NewGitHub].
	Forge func(dir string, run git.Runner, getenv func(string) string) (forge.Forge, error)
	// Go runs the go command when a language's stages need it. Nil means every run fails.
	Go language.CmdRunner
}

// NewGitHub returns a [forge.Forge] over the GitHub REST API for the repository the CI platform
// reports, else the one the URL of the origin remote of the repository at dir points to. It
// authenticates as the person running toleo: with GH_TOKEN, else GITHUB_TOKEN, else the
// token `gh auth token` prints.
func NewGitHub(dir string, run git.Runner, getenv func(string) string) (forge.Forge, error) {
	hint, _ := githubactions.FromGetenv(getenv).Repository()
	repo, err := github.ResolveRepo(hint, func() (string, error) {
		out, err := gitIn(run, dir, "remote", "get-url", Remote)
		return strings.TrimSpace(string(out)), err
	})
	if err != nil {
		return nil, err
	}
	token, err := github.ResolveToken(getenv, github.GhAuthToken)
	if err != nil {
		return nil, err
	}
	return github.NewREST(repo, token, nil, ""), nil
}

// Command returns the "release" command, run in the working directory of its invocation.
func Command(d CommandDeps) *spec.Command {
	return &spec.Command{
		Name:    Name,
		Summary: "Open or update the release pull request",
		Description: "Select the modules to release, confirm their versions and notes, and write the\n" +
			"changelogs, the go.mod and go.sum updates and the release plan on the release\n" +
			"branch, reset from the base branch, which must be checked out, clean and up to\n" +
			"date with origin. Commit them, force-push the branch and open the release pull\n" +
			"request, or update the one already open, as the user GH_TOKEN or `gh auth token`\n" +
			"authenticates.\n" +
			"With --no-pr, write the release to the working tree instead and leave the commit\n" +
			"to the caller.\n" +
			"--beta releases the next beta of each module that changed since its latest\n" +
			"release, such as 1.2.0-beta.1, computed from the last stable version. A release\n" +
			"without it promotes every module on a beta to stable, changed or not. --beta is\n" +
			"refused with a --base other than the default branch of origin, and with --no-pr\n" +
			"while another branch is checked out.\n" +
			"A --bump keyword counts from the last stable version.\n" +
			"--force releases the modules it names as a new patch version although they have\n" +
			"no changes, which is the remedy for a released version that cannot be used.\n" +
			"A module whose range excludes a sibling's new version joins the release, whatever\n" +
			"--skip says.\n" +
			"A version entering a new major version of 2 or higher moves the module to the\n" +
			"path of that major and rewrites its dependents, once confirmed, or with --migrate.\n" +
			"A pre-release, or a stable version of an older line, is refused while\n" +
			githubactions.ShipPath + " names a scaffold contract below 3.\n" +
			"With --dry-run, print the plan, the diff of every file, the commit and the pull\n" +
			"request instead of changing anything.",
		Flags: []spec.Flag{BetaFlag, NoPRFlag, BaseFlag, YesFlag, BumpFlag, SkipFlag, ForceFlag, MigrateFlag, NotesFlag, output.DryRunFlag, output.JSONFlag},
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

// run opens the release pull request of the repository in the working directory of inv,
// or with --no-pr prepares the release in its working tree.
func run(d CommandDeps, inv *spec.Invocation) (Report, error) {
	dir := "."
	if inv.Env.WorkDir != "" {
		dir = inv.Env.WorkDir
	}
	answers, err := answersOf(inv, dir)
	if err != nil {
		return Report{}, err
	}
	force := splitList(ForceFlag.Get(inv))
	if raw := ForceFlag.Get(inv); raw != "" && len(force) == 0 {
		return Report{}, &output.Error{Code: CodeUsage, Message: fmt.Sprintf("--force %q names no module", raw)}
	}
	for _, m := range force {
		if slices.Contains(answers.Skip, m) {
			return Report{}, &output.Error{Code: CodeUsage, Message: fmt.Sprintf("%s is both forced and skipped", m)}
		}
	}
	runner := d.Run
	if runner == nil {
		runner = git.RunGit
	}
	now := d.Now
	if now == nil {
		now = time.Now
	}

	fx := output.EffectsFor(inv)
	getenv := func(key string) string {
		v, _ := inv.Env.LookupEnv(key)
		return v
	}
	w := NewWriter(dir, runner, d.Go, fx)
	w.Getenv = getenv
	w.TempDir, _ = githubactions.New(inv.Env.LookupEnv).TempDir()
	deps := Deps{
		FS:       os.DirFS(dir),
		Git:      git.NewWithRunner(dir, runner),
		Prompter: prompt.New(inv.Env.IsTerminal(spec.Stdin), answers),
		Now:      now,
		Write:    w.Write,
	}
	_, dry := fx.(*output.DryRun)
	opts := Options{Force: force, Beta: BetaFlag.Get(inv)}
	base := BaseFlag.Get(inv)
	noPR := NoPRFlag.Get(inv)
	// Without --no-pr, Open holds the checked-out branch to the base itself.
	if opts.Beta && (base != "" || noPR) {
		if err := checkBetaBase(deps.Git, base, noPR); err != nil {
			return Report{}, classify(err)
		}
	}
	if noPR {
		res, err := Prepare(deps, opts)
		if err != nil {
			return Report{}, classify(err)
		}
		return reportOf(res, w.Changes(), dry), nil
	}

	newForge := d.Forge
	if newForge == nil {
		newForge = NewGitHub
	}
	gh := func() (forge.Forge, error) { return newForge(dir, runner, getenv) }
	op, err := Open(OpenDeps{Deps: deps, Changes: w.Changes, Forge: gh, Effects: fx}, OpenOptions{Options: opts, Base: base})
	if err != nil {
		return Report{}, classify(err)
	}
	rep := reportOf(op.Result, w.Changes(), dry)
	rep.Base, rep.Branch, rep.Commit = op.Base, op.Branch, op.Message
	if pr := op.PullRequest; pr != nil {
		action := "update"
		if pr.Created {
			action = "create"
		}
		rep.PullRequest = &ReportPR{Action: action, Number: pr.Number, URL: pr.URL, Title: pr.Title, Body: pr.Body}
	}
	return rep, nil
}

// reportOf returns the report of res, whose writer wrote changes, or in a dry run would
// have.
func reportOf(res Result, changes []Change, dry bool) Report {
	rep := Report{Head: res.Head, DryRun: dry, Releases: []ReportRelease{}, Skipped: []ReportSkip{},
		UnreleasedDependents: []ReportDependent{}, UpdatedRanges: []ReportDependent{}, UnmetRequirements: []ReportDependent{}, Changes: []ReportChange{}}
	for _, s := range res.Skipped {
		rep.Skipped = append(rep.Skipped, ReportSkip(s))
	}
	if len(res.Releases) == 0 {
		return rep
	}
	rep.UnreleasedDependents = reportDependents(res.Unreleased)
	rep.UpdatedRanges = reportDependents(res.UpdatedRanges)
	rep.UnmetRequirements = reportDependents(res.UnmetRequirements)
	trees := treesOf(changes)
	for _, r := range res.Releases {
		rep.Releases = append(rep.Releases, ReportRelease{Path: r.Dir, Module: r.Module, MigratedFrom: r.MigratedFrom, Previous: r.Previous,
			Version: r.Version, Level: r.Level, Tree: trees[r.Dir], Reason: r.Reason, Notes: r.Notes, Joined: reportDependents(r.Joined)})
	}
	for _, c := range changes {
		rc := ReportChange{File: c.File}
		if dry {
			rc.Diff = unifiedDiff(c.File, c.Before, c.After)
			// A manifest or lockfile URL can hold a credential. A changelog holds the
			// release notes, which the report carries anyway, so its links stay whole.
			// Redacting the diff, not the files, keeps a changed URL a changed line.
			if path.Base(c.File) != changelogName {
				rc.Diff = output.RedactURLs(rc.Diff)
			}
		}
		rep.Changes = append(rep.Changes, rc)
	}
	return rep
}

// reportDependents returns ds as a report lists them: empty, never null, when there are none.
func reportDependents(ds []Dependent) []ReportDependent {
	out := []ReportDependent{}
	for _, d := range ds {
		out = append(out, ReportDependent{Path: d.Dir, Requires: d.Requires, Version: d.Version})
	}
	return out
}

// answersOf parses the scripted-answer flags of inv. Relative notes files are read from dir.
func answersOf(inv *spec.Invocation, dir string) (prompt.ScriptedAnswers, error) {
	a := prompt.ScriptedAnswers{Yes: YesFlag.Get(inv), Skip: splitList(SkipFlag.Get(inv)), Migrate: splitList(MigrateFlag.Get(inv))}
	var err error
	if a.Bump, err = parsePairs("--bump", BumpFlag.Get(inv)); err != nil {
		return a, err
	}
	if a.Notes, err = parsePairs("--notes", NotesFlag.Get(inv)); err != nil {
		return a, err
	}
	for m, f := range a.Notes {
		if !filepath.IsAbs(f) {
			a.Notes[m] = filepath.Join(dir, f)
		}
	}
	return a, nil
}

// splitList splits a comma-separated flag value, dropping empty items.
func splitList(s string) []string {
	var out []string
	for _, item := range strings.Split(s, ",") {
		if item = strings.TrimSpace(item); item != "" {
			out = append(out, item)
		}
	}
	return out
}

// parsePairs parses a comma-separated list of key=value items. An item needs a non-empty key
// and value.
func parsePairs(flagName, s string) (map[string]string, error) {
	var out map[string]string
	for _, item := range splitList(s) {
		k, v, ok := strings.Cut(item, "=")
		if k, v = strings.TrimSpace(k), strings.TrimSpace(v); !ok || k == "" || v == "" {
			return nil, &output.Error{Code: CodeUsage, Message: fmt.Sprintf("%s: %q is not module=value", flagName, item)}
		}
		if out == nil {
			out = map[string]string{}
		}
		out[k] = v
	}
	return out, nil
}

// classify gives an error of [Prepare] a stable code: [CodeGuard] for a rejected go.mod,
// [CodeTidy] for a module go mod tidy cannot tidy, and the step that failed otherwise.
func classify(err error) error {
	var ge *GuardError
	if errors.As(err, &ge) {
		return &output.Error{Code: CodeGuard, Message: err.Error()}
	}
	var oe *output.Error
	if errors.As(err, &oe) && oe.Code == CodeTidy {
		return &output.Error{Code: CodeTidy, Message: err.Error()}
	}
	var re *Error
	if errors.As(err, &re) {
		return &output.Error{Code: re.Step, Message: err.Error()}
	}
	return err
}

// treesOf returns the tree hash of every released directory, read from the plan file among
// changes. The plan file is the Writer's own output and always parses; a file that did not
// would leave the trees empty.
func treesOf(changes []Change) map[string]string {
	fsys := fstest.MapFS{}
	for _, c := range changes {
		if c.File == planfile.FileName {
			fsys[c.File] = &fstest.MapFile{Data: c.After}
		}
	}
	f, _ := planfile.Read(fsys)
	trees := map[string]string{}
	for _, r := range f.Releases {
		trees[r.Path] = r.Tree
	}
	return trees
}

// human prints the releases with why each joined module joins, the skipped modules, the
// ranges updated without a release, the requirements left unmet, and in a dry run the diff
// of every file.
// When a pull request is opened or updated it prints its URL, and in a dry run the commit
// message and the pull request's title and body instead.
func (r Report) human(w io.Writer) error {
	var b strings.Builder
	switch {
	case len(r.Releases) == 0 && len(r.Skipped) == 0:
		b.WriteString("nothing to release\n")
	case len(r.Releases) == 0:
		b.WriteString("no module released: every module that would release was skipped\n")
	}
	released := map[string]string{}
	for _, rel := range r.Releases {
		released[rel.Path] = rel.Version
	}
	for _, rel := range r.Releases {
		prev := rel.Previous
		if prev == "" {
			prev = "none"
		}
		fmt.Fprintf(&b, "release %s: %s -> %s (%s)\n", rel.Path, prev, rel.Version, rel.Reason)
		for _, j := range rel.Joined {
			fmt.Fprintf(&b, "joined %s: %s\n", rel.Path, joinSentence(j.Path, j.Requires, j.Version, released[j.Requires]))
		}
	}
	for _, s := range r.Skipped {
		fmt.Fprintf(&b, "skipped %s: %s\n", s.Path, s.Reason)
	}
	for _, u := range r.UnreleasedDependents {
		fmt.Fprintf(&b, "not released: %s still requires %s %s\n", u.Path, u.Requires, u.Version)
	}
	for _, u := range r.UpdatedRanges {
		fmt.Fprintf(&b, "updated range: %s\n", rangeSentence(u.Path, u.Requires, u.Version, released[u.Requires]))
	}
	for _, u := range r.UnmetRequirements {
		fmt.Fprintf(&b, "unmet requirement: %s\n", unmetSentence(u.Path, u.Requires, u.Version, released[u.Requires]))
	}
	for _, c := range r.Changes {
		b.WriteString(c.Diff)
	}
	switch pr := r.PullRequest; {
	case pr == nil:
	case r.DryRun:
		fmt.Fprintf(&b, "commit on %s:\n\n%s\n\npull request into %s: %s\n\n%s", r.Branch,
			strings.TrimRight(r.Commit, "\n"), r.Base, pr.Title, pr.Body)
	case pr.Action == "create":
		fmt.Fprintf(&b, "opened pull request #%d: %s\n", pr.Number, pr.URL)
	default:
		fmt.Fprintf(&b, "updated pull request #%d: %s\n", pr.Number, pr.URL)
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// diffContext is the number of unchanged lines a hunk keeps around its changes.
const diffContext = 3

// diffOp is one line of an edit script: kind is ' ' for a kept line, '-' for a removed one
// and '+' for an added one.
type diffOp struct {
	kind byte
	text string
}

// unifiedDiff returns the unified diff of the file name from before to after, or "" when the
// lines are equal. A nil before is a file that does not exist. A difference in the final
// newline alone is not reported.
func unifiedDiff(name string, before, after []byte) string {
	ops := diffOps(lines(before), lines(after))
	var ranges [][2]int
	for i, o := range ops {
		if o.kind == ' ' {
			continue
		}
		lo, hi := max(i-diffContext, 0), min(i+diffContext+1, len(ops))
		if n := len(ranges); n > 0 && lo <= ranges[n-1][1] {
			ranges[n-1][1] = hi
		} else {
			ranges = append(ranges, [2]int{lo, hi})
		}
	}
	if len(ranges) == 0 {
		return ""
	}

	var b strings.Builder
	old := "a/" + name
	if before == nil {
		old = "/dev/null"
	}
	fmt.Fprintf(&b, "--- %s\n+++ b/%s\n", old, name)
	for _, r := range ranges {
		oldStart, newStart := 1, 1
		for _, o := range ops[:r[0]] {
			if o.kind != '+' {
				oldStart++
			}
			if o.kind != '-' {
				newStart++
			}
		}
		oldN, newN := 0, 0
		var body strings.Builder
		for _, o := range ops[r[0]:r[1]] {
			if o.kind != '+' {
				oldN++
			}
			if o.kind != '-' {
				newN++
			}
			body.WriteByte(o.kind)
			body.WriteString(o.text)
			body.WriteByte('\n')
		}
		if oldN == 0 {
			oldStart--
		}
		if newN == 0 {
			newStart--
		}
		fmt.Fprintf(&b, "@@ -%d,%d +%d,%d @@\n%s", oldStart, oldN, newStart, newN, body.String())
	}
	return b.String()
}

// lines splits data into its lines, without the newline that ends the last one.
func lines(data []byte) []string {
	if len(data) == 0 {
		return nil
	}
	return strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
}

// diffOps returns the edit script from a to b along a longest common subsequence. Where a
// removal and an addition lead to equally long ones, it removes first.
//
// The search leaves out the lines a and b share at their start. Without this, the rounds of a
// large block that is only removed or only added grow with the square of its lines.
func diffOps(a, b []string) []diffOp {
	pre := 0
	for pre < len(a) && pre < len(b) && a[pre] == b[pre] {
		pre++
	}
	rounds := diffRounds(a[pre:], b[pre:])

	// The rest of a and b takes as many edits as there are rounds left. A removal is right
	// when it leaves a rest that takes one edit less.
	var ops []diffOp
	i, j := 0, 0
	for i < len(a) || j < len(b) {
		if i < len(a) && j < len(b) && a[i] == b[j] {
			ops = append(ops, diffOp{' ', a[i]})
			i++
			j++
			continue
		}
		last := len(rounds) - 1
		x := len(a) - i - 1
		if rounds[last].reaches(x, x-(len(b)-j)) {
			ops = append(ops, diffOp{'-', a[i]})
			i++
		} else {
			ops = append(ops, diffOp{'+', b[j]})
			j++
		}
		rounds = rounds[:last]
	}
	return ops
}

// diffRound says which ends of two files d edits make equal, for the d that is its index in
// the result of diffRounds. The last x lines of one and the last y of the other are on
// diagonal x-y. far holds the greatest such x of every second diagonal from lo on: d edits
// reach no diagonal between them, and every smaller x of a diagonal they do reach.
type diffRound struct {
	lo  int
	far []int
}

// reaches reports whether the round's edits make the ends equal that have x lines of the
// first file and are on the diagonal k. No path of diffOps asks about a diagonal above the
// round's, or about one that diffRounds has dropped.
func (r diffRound) reaches(x, k int) bool {
	return k >= r.lo && x <= r.far[(k-r.lo)/2]
}

// diffRounds returns one round for each number of edits that is too small to turn a into b:
// Myers' greedy algorithm, run from the ends of a and b.
//
// Its memory grows with the square of the number of edits, not with the lines between them.
// A diagonal is dropped when it reaches the start of a or b, with those on its far side, as
// only the diagonals towards the goal can still lead to a shorter script. Each round moves a
// diagonal by a line or more, so the rounds hold at most one entry for each pair of a line of
// a and a line of b (and one for each end), however little a and b share. The first round
// passes the lines a and b share at their end, which cost no entry.
func diffRounds(a, b []string) []diffRound {
	goal := len(a) - len(b)
	// far[zero+k] is the greatest x of diagonal k so far, -1 for none.
	far, zero := slices.Repeat([]int{-1}, len(a)+len(b)+3), len(b)+1
	var rounds []diffRound
	for lo, hi := 0, 0; ; lo, hi = lo-1, hi+1 {
		r := diffRound{lo: lo, far: make([]int, 0, (hi-lo)/2+1)}
		for k := lo; k <= hi; k += 2 {
			x := max(far[zero+k-1]+1, far[zero+k+1])
			limit := min(len(a), len(b)+k)
			for x < limit && a[len(a)-1-x] == b[len(b)-1-x+k] {
				x++
			}
			far[zero+k] = x
			r.far = append(r.far, x)
			switch {
			case x < limit:
			case k < goal:
				lo = k + 2
			case k > goal:
				hi = k - 2
			default:
				return rounds
			}
		}
		rounds = append(rounds, r)
	}
}
