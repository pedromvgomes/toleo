// Package prompt is how a command asks the person running it to confirm or change what toleomoja
// proposes. Interactive questions need a terminal; Scripted answers the same questions from
// flags so a release can run unattended.
package prompt

import "os"

// Prompter asks the release questions.
type Prompter interface {
	// ConfirmVersion returns the version accepted or overridden for module, given the current
	// version, the suggested next one and the reasons behind the suggestion.
	ConfirmVersion(module, current, suggested string, reasons []string) (string, error)
	// EditNotes returns the release notes for module at version, starting from generated.
	EditNotes(module, version, generated string) (string, error)
	// Confirm asks a yes or no question.
	Confirm(question string) (bool, error)
	// SelectModules returns the chosen subset of options, starting from preselected.
	SelectModules(title string, options []string, preselected []string) ([]string, error)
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
