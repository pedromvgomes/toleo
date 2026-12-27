// Package app builds toleo's App on go.vipengele.org/cli: its identity, the
// build information "version" prints, the directory layout, and the "update"
// command with the background update check around every other command.
package app

import (
	_ "embed"
	"fmt"
	"net/http"
	"strings"
	"time"

	cli "go.vipengele.org/cli/core"
	"go.vipengele.org/cli/core/buildinfo"
	"go.vipengele.org/cli/spec"
	"go.vipengele.org/cli/spec/paths"
	"go.vipengele.org/update"
	"go.vipengele.org/update/updatecmd"

	"github.com/pedromvgomes/toleo/internal/checkcmd"
	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/execcmd"
	"github.com/pedromvgomes/toleo/internal/git"
	"github.com/pedromvgomes/toleo/internal/graphcmd"
	"github.com/pedromvgomes/toleo/internal/initcmd"
	"github.com/pedromvgomes/toleo/internal/language"
	"github.com/pedromvgomes/toleo/internal/language/generic"
	"github.com/pedromvgomes/toleo/internal/language/golang"
	"github.com/pedromvgomes/toleo/internal/language/gomod"
	"github.com/pedromvgomes/toleo/internal/language/typescript"
	"github.com/pedromvgomes/toleo/internal/publish"
	"github.com/pedromvgomes/toleo/internal/release"
	"github.com/pedromvgomes/toleo/internal/repocmd"
	"github.com/pedromvgomes/toleo/internal/statuscmd"
	"github.com/pedromvgomes/toleo/internal/verifycmd"
)

// PathsLayout is the directory layout of every directory toleo resolves, the
// App's and the updater's alike. XDG on every operating system keeps its state
// under $XDG_STATE_HOME/toleo, or ~/.local/state/toleo, on macOS as well as
// on Linux.
const PathsLayout = paths.LayoutXDG

// publicKey is the minisign public key every toleo release's checksums.txt
// is signed with.
//
//go:embed minisign.pub
var publicKey string

// SigningKey returns the key line of the minisign public key, the base64 key every toleo release
// is verified against, as the install action of a pipeline carries it.
func SigningKey() string {
	lines := strings.Split(strings.TrimSpace(publicKey), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

// Identity names the tool: its binary, the GitHub repository its releases are
// published from, the prefix of its TOLEO_* environment variables and the
// directory it owns under the platform's configuration, state and cache roots.
func Identity() spec.Identity {
	return spec.Identity{
		Name:      "toleo",
		Owner:     "pedromvgomes",
		Repo:      "toleo",
		EnvPrefix: "TOLEO",
		DirName:   "toleo",
	}
}

// Deps are the seams through which the App reaches the outside world. A zero
// field takes the production default of the [update.Config] field of the same
// name, so main passes [Production] and a test passes a release server, a
// temporary directory and a fixed clock.
type Deps struct {
	// Build is the build information "version" prints and the update check
	// compares releases against.
	Build buildinfo.Info
	// Source reports the releases the tool can update to. Nil means the tool's
	// GitHub releases.
	Source update.Source
	// StateDir is the directory the update check keeps its state in. Empty
	// means the tool's state directory.
	StateDir string
	// HTTPClient makes every request of an update. Nil means a client of the
	// update's own.
	HTTPClient *http.Client
	// Now returns the current time. Nil means [time.Now].
	Now func() time.Time
}

// Production returns the Deps of the running binary: its own build
// information and every other seam at its default.
func Production() Deps {
	return Deps{Build: buildinfo.Read()}
}

// New returns toleo's App, holding "version", "update", "completion", "init", "graph", "status", "check", "verify", "release", "exec", "publish", "repo" and "go", with
// the background update check around every command not annotated
// [spec.SkipUpdateCheck]. A development build, whose version is not a release,
// starts no background check, and "update" refuses it.
func New(d Deps) *cli.App {
	return newApp(d, updateConfig(d))
}

// newApp returns the App of [New] around updateCfg, so a test can hand it a
// configuration the embedded key and identity would never produce.
func newApp(d Deps, updateCfg update.Config) *cli.App {
	checkBefore, checkAfter, err := updateCfg.UpdateCheckHooks()
	if err != nil {
		panic(fmt.Sprintf("toleo: invalid update configuration: %v", err))
	}

	a := cli.New(Identity(),
		cli.WithBuildInfo(d.Build),
		cli.WithPathsLayout(PathsLayout),
		cli.WithCompletion(),
		cli.WithPreRun(checkBefore),
		cli.WithPostRun(checkAfter),
	)
	for _, cmd := range updatecmd.Commands(updateCfg) {
		a.Add(cmd)
	}
	a.Add(initcmd.Command(git.RunGit))
	a.Add(graphcmd.Command())
	a.Add(statuscmd.Command())
	language.RegisterLoader(gomod.Loader{})
	language.RegisterStages(config.LanguageGo, golang.Stages{})
	for _, cmd := range golang.Commands() {
		a.Add(cmd)
	}
	language.RegisterLoader(generic.Loader{})
	language.RegisterStages(config.LanguageGeneric, generic.Stages{})
	language.RegisterLoader(typescript.Loader{})
	language.RegisterStages(config.LanguageTypeScript, typescript.Stages{})
	a.Add(checkcmd.Command(checkcmd.Deps{}))
	a.Add(verifycmd.Command(verifycmd.Deps{}))
	a.Add(release.Command(release.CommandDeps{Now: d.Now, Go: publish.RunGo}))
	a.Add(execcmd.Command(execcmd.Deps{}))
	a.Add(publish.Command(publish.CommandDeps{}))
	pipeline := repocmd.Deps{SigningKey: SigningKey()}
	a.Add(repocmd.Command(pipeline))
	checkcmd.Register(pipelineDriftCheck(pipeline))
	checkcmd.Register(shipContractCheck())
	return a
}

// updateConfig returns the configuration of the tool's updates, whose state
// directory follows [PathsLayout] as the App's directories do.
func updateConfig(d Deps) update.Config {
	return update.Config{
		Identity:    Identity(),
		Version:     d.Build.Version,
		TrustedKeys: []string{publicKey},
		Source:      d.Source,
		StateDir:    d.StateDir,
		PathsLayout: PathsLayout,
		HTTPClient:  d.HTTPClient,
		Now:         d.Now,
	}
}
