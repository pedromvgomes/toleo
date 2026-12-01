// Package prompt is how a command asks the person running it to confirm or change what modyard
// proposes. Interactive questions need a terminal; Scripted answers the same questions from
// flags so a release can run unattended.
package prompt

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

// interactive builds the terminal Prompter. It is nil until a terminal implementation is
// registered, in which case New falls back to Scripted.
var interactive func() Prompter

// New returns the interactive Prompter when stdin is a terminal and --yes is not set, and a
// Scripted one answering from flags otherwise.
func New(isTTY bool, flags ScriptedAnswers) Prompter {
	if isTTY && !flags.Yes && interactive != nil {
		return interactive()
	}
	return NewScripted(flags, nil)
}
