package language

import (
	"context"
	"fmt"
	"io/fs"
	"maps"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/git"
	"github.com/pedromvgomes/toleo/internal/output"
)

// Stages are what a language does at each stage of a release: it prepares the
// manifests and lock data, sets up the environment a build runs in, proves the
// released versions through the channel consumers use, and checks the
// manifests are fit to be tagged. [RegisterStages] adds the stages of a
// language to the registry that [StagesFor] reads.
//
// A stage is given only the units of its own language, each with its
// effective distribution, and does nothing for a distribution it does not
// serve. Every request carries an [fs.FS] and the [config.Config], so a
// language reads the tree it is asked about through them and never through the
// workspace that called it.
type Stages interface {
	// Prepare starts the preparation of one release. Everything the release
	// accumulates lives in the returned [Session].
	Prepare(PrepareRequest) (Session, error)
	// Resolve returns the environment a build runs in so that it resolves the
	// planned versions as their consumers will.
	Resolve(ResolveRequest) ([]EnvVar, error)
	// Verify proves that each released version is what its consumers get.
	Verify(context.Context, VerifyRequest) ([]Verified, error)
	// Check judges whether the manifests of the units are fit to be tagged.
	Check(CheckRequest) []Violation
}

// Unit is one module a stage works on.
type Unit struct {
	// Dir is the module's directory, slash-separated and relative to the
	// repository root.
	Dir string
	// Name is the module's name, as [Loaded.Name] reports it.
	Name string
	// Version is the version the module releases as, empty when the unit is
	// judged as if it alone were tagged now.
	Version string
	// Level is the module's release level.
	Level int
	// Language is the module's language.
	Language string
	// Distribution is the module's effective distribution.
	Distribution string
}

// Change is one file a stage writes.
type Change struct {
	// File is the path, slash-separated and relative to the repository root.
	File string
	// Before is the file's content before the change, nil when the file does
	// not exist. After is the content the change writes.
	Before, After []byte
}

// PrepareRequest starts the preparation of one release.
type PrepareRequest struct {
	// FS is the tree being prepared: the working tree with every change
	// staged so far applied.
	FS fs.FS
	// Config is the loaded configuration.
	Config config.Config
	// Units are the language's modules that release, in release order.
	Units []Unit
	// Run runs the language's tool.
	Run CmdRunner
	// Getenv reads the environment the tool runs in, "" for an unset variable.
	Getenv func(string) string
	// TempDir is the CI runner's temporary directory, empty when the run has none.
	TempDir string
	// Files lists the files under dir, slash-separated and relative to the
	// repository root, that the release commit holds: those of the base commit
	// plus those the changes staged so far write. A file of FS it does not list,
	// such as an untracked or ignored one, is not part of the release. Nil means
	// every file of FS is.
	Files func(dir string) ([]string, error)
	// Tracked reports whether the file at path, slash-separated and relative to
	// the repository root, is tracked by git at the release base. Nil means no
	// file is.
	Tracked func(path string) bool
}

// Session is the preparation of one release by one language. Whatever the
// language computes along the way is kept in it.
type Session interface {
	// Pin returns the changes that rewrite the manifests and the requirements
	// between the language's modules to the planned versions, together with
	// whatever the language's tool then rewrites to leave the manifests and
	// lock data consistent with them. A package of the language that is no module of it
	// may have its requirements that exclude a planned version moved too. It runs
	// before the workspace is reloaded from the staged tree, and calling it
	// again on a tree that holds its changes returns none.
	Pin(staged fs.FS) ([]Change, error)
	// Seal returns the changes that write the integrity and lock data of the
	// units of one release level, after every lower level of the language was
	// sealed. Languages are sealed one at a time, Go last, so a Go module is
	// hashed with every file the other languages seal in its directory. tree
	// snapshots the repository with changes applied.
	Seal(level []Unit, tree Tree) ([]Change, error)
}

// Tree is the repository a release is prepared in, as a [Session] reaches it.
type Tree interface {
	// Snapshot commits the changes staged so far together with changes and
	// returns the tree the commit holds. Its archive is limited to paths,
	// plus the repository's root LICENSE when it has one.
	Snapshot(changes []Change, paths []string) (Snapshot, error)
}

// Snapshot is a commit of the release being prepared.
type Snapshot interface {
	// Archive is the commit's tree as `git archive` yields it, limited to the
	// paths the snapshot was taken with. Its files are eol-converted.
	Archive() fs.FS
	// ReadFile returns the content of the file at path in the commit, as
	// stored.
	ReadFile(path string) ([]byte, error)
	// WriteScratch writes data to a file of the given name in a scratch
	// directory that exists until the release is prepared, and returns its
	// operating system path.
	WriteScratch(name string, data []byte) (string, error)
}

// EnvVar is one variable of the environment a build runs in.
type EnvVar struct {
	Key, Value string
}

// ResolveDeps are the process boundaries of [Stages.Resolve].
type ResolveDeps struct {
	// Run runs git.
	Run git.Runner
	// MkdirAll creates a directory and its parents, as os.MkdirAll does.
	MkdirAll func(name string, perm fs.FileMode) error
	// MkdirTemp creates a temporary directory, as os.MkdirTemp does.
	MkdirTemp func(dir, pattern string) (string, error)
	// TempDir is the directory MkdirTemp creates in when given "".
	TempDir func() string
}

// Served is one planned version a language's environment serves to the build.
type Served struct {
	// Name is the module's name and Version the planned version.
	Name    string
	Version string
	// Dir is the module's directory.
	Dir string
	// Files are what serves the version, slash-separated and relative to
	// the directory in [ResolveRequest.ServedDir].
	Files []string
}

// ResolveRequest asks a language for the environment a build runs in.
type ResolveRequest struct {
	// FS is the working tree and Config the loaded configuration.
	FS     fs.FS
	Config config.Config
	// Units are the language's modules in the release plan, in plan order.
	// There are none when nothing is planned.
	Units []Unit
	// Root is the repository's directory in the operating system, and
	// Head the commit the planned versions are built from.
	Root string
	// Getenv reads the environment of the process.
	Getenv func(string) string
	// TempDir is the CI runner's temporary directory, empty when the run has none.
	TempDir string
	// Effects performs the steps that change anything, so a dry run changes
	// nothing.
	Effects output.Effects
	// Deps are the process boundaries.
	Deps ResolveDeps
	// Serve is called once for every version the language serves, in Units
	// order, after the environment is set up, with the directory it serves
	// them from.
	Serve func(served Served, dir string)
}

// Target is a released version to verify.
type Target struct {
	Unit
	// Tag is the full tag name of the version.
	Tag string
	// Commit is the release commit the tag points to.
	Commit string
	// FS is the repository at Commit and Config its configuration.
	FS     fs.FS
	Config config.Config
}

// Verified is one released version as its origin serves it.
type Verified struct {
	Tag string `json:"tag"`
	// Language is the language of the module the version belongs to.
	Language string `json:"language"`
	// Sum is the hash of the module zip, the hash of a "<module> <version>"
	// go.sum line. It is empty for a language without such hashes.
	Sum string `json:"sum,omitempty"`
	// GoModSum is the hash of the go.mod, the hash of a
	// "<module> <version>/go.mod" go.sum line. It is empty for a language
	// without such hashes.
	GoModSum string `json:"gomod_sum,omitempty"`
	// Registry is the registry that serves the version, empty for a language
	// whose versions have no registry of their own.
	Registry string `json:"registry,omitempty"`
	// GitHead is the commit the registry records the version was built from,
	// empty when it records none.
	GitHead string `json:"git_head,omitempty"`
	// Matches is true when the version is what its release commit says: its
	// hashes are the ones the release commit gives and every lock line holds
	// them, or the registry's commit is the release commit.
	Matches bool `json:"matches"`
	// Problems describe each hash and each lock line that differs.
	Problems []string `json:"-"`
}

// Cmd is one run of a language's tool.
type Cmd struct {
	// Dir is the working directory of the run.
	Dir string
	// Args are the arguments after the tool's name.
	Args []string
	// Env holds "KEY=value" entries that override toleo's own environment.
	Env []string
}

// CmdRunner runs a language's tool and returns its standard output. A run
// that exits non-zero returns its standard output beside an error that
// carries its standard error. A run still going when ctx is done is stopped
// and fails with ctx's error.
type CmdRunner func(ctx context.Context, c Cmd) ([]byte, error)

// The defaults of the clock a verification runs on.
const (
	// DefaultTimeout is how long a verification waits for the released
	// versions to resolve when [VerifyOptions.Timeout] is zero.
	DefaultTimeout = 5 * time.Minute
	// InitialBackoff is the wait after the first failed resolution. Each
	// further wait doubles, bounded by the time left before the timeout.
	InitialBackoff = 2 * time.Second
	// MinDownload is the least time one download is given, unless the
	// timeout itself is shorter. A download is otherwise stopped when the
	// timeout passes, and the last attempt, made as it passes, would have no
	// time to answer. No download runs longer than the timeout.
	MinDownload = 10 * time.Second
)

// The codes of the errors a verification returns.
const (
	// CodeUsage is a verification asked for something it cannot do.
	CodeUsage = "usage"
	// CodeGit is a repository state git cannot report.
	CodeGit = "git"
	// CodeVerify is a verification that cannot run: no temporary directory,
	// or a tool that succeeds without reporting both hashes.
	CodeVerify = "verify"
	// CodeUnresolved is a released version that does not resolve from its
	// origin before the timeout.
	CodeUnresolved = "unresolved"
	// CodeBuild is a released dependent that does not build against the
	// released versions with a clean module cache.
	CodeBuild = "build"
)

// HTTPClient sends an HTTP request, as [net/http.Client] does.
type HTTPClient interface {
	Do(*http.Request) (*http.Response, error)
}

// VerifyDeps are the process boundaries of [Stages.Verify].
type VerifyDeps struct {
	// Git is the repository's git.
	Git git.Git
	// RunGit runs the git binary. A language whose hashes are computed from
	// a release commit archives it through RunGit in [VerifyOptions.Dir].
	RunGit git.Runner
	// Run runs the language's tool.
	Run CmdRunner
	// Now is the current time and Sleep waits; together they pace the
	// retries.
	Now   func() time.Time
	Sleep func(time.Duration)
	// TempDir creates a new empty directory, which the verification removes
	// when done.
	TempDir func() (string, error)
	// HTTP sends the requests to a registry's API.
	HTTP HTTPClient
	// Getenv reads the environment of the process.
	Getenv func(string) string
}

// VerifyOptions configure a verification.
type VerifyOptions struct {
	// Timeout bounds how long the run waits for the targets to resolve, how
	// long each download may run, and how long each build may run;
	// [DefaultTimeout] when zero.
	Timeout time.Duration
	// Build builds every released dependent with a clean module cache once
	// every target matches.
	Build bool
	// Dir is the repository root in the working tree, where the released
	// dependents are built and git archives the release commits.
	Dir string
}

// VerifyRequest asks a language to verify released versions.
type VerifyRequest struct {
	// Targets are the language's released versions, in the order they were
	// released.
	Targets []Target
	Options VerifyOptions
	Deps    VerifyDeps
}

// Violation is one reason a module's manifest is not fit to be tagged.
type Violation struct {
	// ID is stable and names the rule in the output.
	ID string
	// Module is the directory of the module whose manifest violates.
	Module string
	// Detail names what is at fault.
	Detail string
}

// CheckRequest asks a language whether manifests are fit to be tagged.
type CheckRequest struct {
	// FS is the tree whose manifests are judged and Config its configuration.
	FS     fs.FS
	Config config.Config
	// Units are the modules judged. The units with a Version release together
	// as those versions in this plan; each unit without one is judged as if
	// it alone were tagged now.
	Units []Unit
	// Tags maps a module directory to the versions it is tagged at.
	Tags map[string][]string
}

// RequireHead fails with [CodeUsage] unless every target's commit is the HEAD
// commit of the working tree.
func RequireHead(g git.Git, targets []Target) error {
	head, err := g.ResolveRev("HEAD")
	if err != nil {
		return &output.Error{Code: CodeGit, Message: fmt.Sprintf("resolve HEAD: %v", err)}
	}
	for _, t := range targets {
		if t.Commit != head {
			return &output.Error{Code: CodeUsage, Message: fmt.Sprintf(
				"--build builds the working tree, which is at %s, not %s, the commit of %s; check out that commit or verify without --build",
				head, t.Commit, t.Tag)}
		}
	}
	return nil
}

var (
	stagesMu sync.RWMutex
	stages   = map[string]Stages{}
)

// RegisterStages makes s the stages of the language name, replacing any
// registered for it before.
func RegisterStages(name string, s Stages) {
	stagesMu.Lock()
	defer stagesMu.Unlock()
	stages[name] = s
}

// StagesFor returns the stages registered for a language.
func StagesFor(name string) (Stages, bool) {
	stagesMu.RLock()
	defer stagesMu.RUnlock()
	s, ok := stages[name]
	return s, ok
}

// UnregisterStages removes the stages of a language, if there are any.
func UnregisterStages(name string) {
	stagesMu.Lock()
	defer stagesMu.Unlock()
	delete(stages, name)
}

// Group is the items of one language.
type Group[T any] struct {
	Language string
	Items    []T
}

// GroupBy splits items by the language lang names for each, keeping their
// order within a group. The groups are ordered by language.
func GroupBy[T any](items []T, lang func(T) string) []Group[T] {
	byLang := map[string][]T{}
	for _, it := range items {
		l := lang(it)
		byLang[l] = append(byLang[l], it)
	}
	var out []Group[T]
	for _, l := range slices.Sorted(maps.Keys(byLang)) {
		out = append(out, Group[T]{Language: l, Items: byLang[l]})
	}
	return out
}

// RequireStages returns the stages registered for a language, or an error
// when there are none.
func RequireStages(name string) (Stages, error) {
	s, ok := StagesFor(name)
	if !ok {
		return nil, fmt.Errorf("no stages registered for language %q", name)
	}
	return s, nil
}
