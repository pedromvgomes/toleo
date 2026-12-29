// Package prompt is how a command asks the person running it to confirm or change what toleo
// proposes. Interactive questions need a terminal; Scripted answers the same questions from
// flags so a release can run unattended.
package prompt

import "os"

// Prompter asks the release questions.
type Prompter interface {
	// ConfirmVersion returns the version accepted or overridden for module, given what v knows
	// of its versions and the reasons behind the suggestion.
	ConfirmVersion(module string, v Version, reasons []string) (string, error)
	// EditNotes returns the release notes for module at version, starting from generated.
	EditNotes(module, version, generated string) (string, error)
	// Confirm asks a yes or no question.
	Confirm(question string) (bool, error)
	// SelectModules returns the chosen subset of options, starting from preselected.
	SelectModules(title string, options []string, preselected []string) ([]string, error)
}

// Version is what a version question knows of a module. Every version is in vX.Y.Z form.
type Version struct {
	// Current is the latest release, and Stable the last stable one; each is v0.0.0 when there
	// is none. They differ for a module on a beta.
	Current, Stable string
	// Floor is Current without its pre-release suffix, the lowest version a keyword leads to,
	// and empty for a module never released.
	Floor string
	// Suggested is the version toleo proposes.
	Suggested string
	// Beta is true when the answer has to be a pre-release.
	Beta bool
}

// New returns the interactive Prompter when stdin is a terminal and --yes is not set, and a
// Scripted one answering from flags otherwise. The interactive forms draw on stderr so stdout
// carries only the command's result.
func New(isTTY bool, flags ScriptedAnswers) Prompter {
	if isTTY && !flags.Yes {
		return NewInteractive(os.Stdin, os.Stderr, false)
	}
	return NewScripted(flags, nil)
}
