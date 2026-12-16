// Package pipeline is the neutral model of a repository's release pipeline: the modules that
// release, each with the modules it waits for, and the settings every CI platform renders from.
// It knows no platform. internal/platform renders a [Model] into the files of one.
package pipeline

import (
	"fmt"
	"slices"
	"strings"

	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/workspace"
)

// Model is what a pipeline is rendered from.
type Model struct {
	// DefaultBranch is the branch whose pushes publish releases.
	DefaultBranch string
	// Build and Ship are the permissions the build and ship stages hold, by name.
	Build map[string]string
	Ship  map[string]string
	// Bot is the app the cleanup job acts as, nil when none is configured.
	Bot *Bot
	// Modules are the workspace modules, ordered by path.
	Modules []Module
}

// Bot names the app the cleanup job acts as.
type Bot struct {
	// Environment is the environment holding the app's credentials.
	Environment string
	// IDVariable is the variable holding the app's client id.
	IDVariable string
	// KeySecret is the secret holding the app's private key.
	KeySecret string
}

// Module is one module of the pipeline: it gets a chain of stages of its own.
type Module struct {
	// Path is the module's directory, relative to the repository root and slash-separated.
	Path string
	// ID is the slug of Path, unique among the modules, that names the module's jobs and
	// outputs.
	ID string
	// Requires lists the IDs of every workspace module this one reaches through any chain
	// of requires, ordered by path. Each stage of the module waits for the same stage of
	// each of them.
	Requires []string
	// Toolchain is the name of the tool the module's publish stage runs, such as "go", empty
	// when it runs none. The version is not part of the model: the pipeline reads it from the
	// workspace when it runs.
	Toolchain string
}

// FromWorkspace builds the model of ws under cfg. Two modules whose paths slug to the same ID
// are an error.
func FromWorkspace(cfg config.Config, ws *workspace.Workspace) (Model, error) {
	mods := slices.Clone(ws.Modules)
	slices.SortFunc(mods, func(a, b *workspace.Module) int { return strings.Compare(a.Dir, b.Dir) })

	ids := make(map[*workspace.Module]string, len(mods))
	byID := make(map[string]string, len(mods))
	for _, m := range mods {
		id := Slug(m.Dir)
		if other, dup := byID[id]; dup {
			return Model{}, fmt.Errorf("modules %s and %s both slug to the job id %q", other, m.Dir, id)
		}
		byID[id] = m.Dir
		ids[m] = id
	}

	model := Model{
		DefaultBranch: cfg.Pipeline.DefaultBranch,
		Build:         cfg.Pipeline.Build.Resolved(),
		Ship:          cfg.Pipeline.Ship.Resolved(),
		Modules:       make([]Module, 0, len(mods)),
	}
	if b := cfg.Pipeline.Bot; b != nil {
		model.Bot = &Bot{Environment: b.Environment, IDVariable: b.IDVariable, KeySecret: b.KeySecret}
	}
	for _, m := range mods {
		requires := []string{}
		for _, r := range ws.Requirements(m) {
			requires = append(requires, ids[r])
		}
		toolchain := ""
		if m.Toolchain != nil {
			toolchain = m.Toolchain.Name
		}
		model.Modules = append(model.Modules, Module{Path: m.Dir, ID: ids[m], Requires: requires, Toolchain: toolchain})
	}
	return model, nil
}

// Slug returns the job id of a module path: its lower-case letters and digits, with every run
// of other characters as one hyphen and none at either end. The root module, "." is "root".
func Slug(path string) string {
	var b strings.Builder
	hyphen := false
	for _, r := range strings.ToLower(path) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			if hyphen && b.Len() > 0 {
				b.WriteByte('-')
			}
			hyphen = false
			b.WriteRune(r)
			continue
		}
		hyphen = true
	}
	if b.Len() == 0 {
		return "root"
	}
	return b.String()
}
