// Package platformtest holds an in-memory [platform.Platform] and the contract suite
// every implementation passes.
package platformtest

import (
	"fmt"
	"strings"

	"github.com/pedromvgomes/toleo/internal/output"
	"github.com/pedromvgomes/toleo/internal/platform"
)

// Scene is what a platform reports about the run it is in. A zero field is a value the
// platform does not provide.
type Scene struct {
	// Repository is the repository of the run, as owner/name.
	Repository string
	// RunURL is the URL of the run.
	RunURL string
	// TempDir is the runner's temporary directory.
	TempDir string
	// EnvFile is where exported variables go. A platform may place its target
	// elsewhere; any value provides one.
	EnvFile string
}

// Fake is a [platform.Platform] that reports a [Scene] and keeps what it exports in
// memory.
type Fake struct {
	scene    Scene
	exported strings.Builder
}

var _ platform.Platform = (*Fake)(nil)

// NewFake returns a Fake in scene.
func NewFake(scene Scene) *Fake { return &Fake{scene: scene} }

// Repository returns the scene's repository.
func (f *Fake) Repository() (string, bool) { return f.scene.Repository, f.scene.Repository != "" }

// RunURL returns the scene's run URL.
func (f *Fake) RunURL() (string, bool) { return f.scene.RunURL, f.scene.RunURL != "" }

// TempDir returns the scene's temporary directory.
func (f *Fake) TempDir() (string, bool) { return f.scene.TempDir, f.scene.TempDir != "" }

// ExportEnv appends vars to what the Fake has exported, one KEY=VALUE line each, and
// refuses a value with a line break.
func (f *Fake) ExportEnv(vars []platform.Var, effects output.Effects) (string, error) {
	if f.scene.EnvFile == "" {
		return "", nil
	}
	var lines strings.Builder
	for _, v := range vars {
		if strings.ContainsAny(v.Value, "\r\n") {
			return f.scene.EnvFile, fmt.Errorf("%s holds a line break: %q", v.Key, v.Value)
		}
		fmt.Fprintf(&lines, "%s=%s\n", v.Key, v.Value)
	}
	err := effects.Do("export "+f.scene.EnvFile, func() error {
		f.exported.WriteString(lines.String())
		return nil
	})
	return f.scene.EnvFile, err
}

// Exported returns the lines exported so far.
func (f *Fake) Exported() string { return f.exported.String() }
