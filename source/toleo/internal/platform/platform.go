// Package platform is how toleo reaches the CI system it runs in: the repository the
// run belongs to, the URL of the run, the runner's temporary directory and the
// channel that carries environment variables to the steps that follow. The interface
// is experimental: it holds what the commands read today and changes as a second
// platform shows what else varies. githubactions implements it for GitHub Actions
// and platformtest holds an in-memory implementation and the contract suite every
// implementation passes.
package platform

import "github.com/pedromvgomes/toleo/internal/output"

// Var is one environment variable to export.
type Var struct {
	Key   string
	Value string
}

// Platform is what toleo asks of the CI system a command runs in. Each read says
// whether the platform provides the value, and a platform that is not in use
// provides none.
type Platform interface {
	// Repository returns the repository the run belongs to, as owner/name.
	Repository() (string, bool)
	// RunURL returns the URL of the run.
	RunURL() (string, bool)
	// TempDir returns the runner's temporary directory.
	TempDir() (string, bool)
	// ExportEnv appends vars to the environment of the steps that follow, through
	// effects, so a dry run exports nothing, and returns where it exports them to.
	// The target is empty, and nothing is exported, when the platform has no such
	// channel configured. A value no channel can carry is an error and exports
	// nothing.
	ExportEnv(vars []Var, effects output.Effects) (target string, err error)
}
