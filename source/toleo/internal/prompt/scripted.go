package prompt

import (
	"fmt"
	"os"
	"slices"

	"github.com/pedromvgomes/toleo/internal/version"
)

// ScriptedAnswers are the answers given up front as flags.
type ScriptedAnswers struct {
	// Yes accepts every suggestion.
	Yes bool
	// Bump maps a module to a bump keyword (major, minor, patch) or an explicit vX.Y.Z version.
	Bump map[string]string
	// Skip lists modules removed from every selection.
	Skip []string
	// Notes maps a module to a file whose content replaces its release notes.
	Notes map[string]string
	// Migrate lists modules whose major-version migration is accepted.
	Migrate []string
}

// Scripted is a Prompter that answers from ScriptedAnswers. A question with no answer and no
// Yes is an error naming the flag that would answer it.
type Scripted struct {
	answers  ScriptedAnswers
	readFile func(string) ([]byte, error)
}

// NewScripted returns a Scripted reading notes files through readFile, or os.ReadFile when it
// is nil.
func NewScripted(answers ScriptedAnswers, readFile func(string) ([]byte, error)) *Scripted {
	if readFile == nil {
		readFile = os.ReadFile
	}
	return &Scripted{answers: answers, readFile: readFile}
}

// ConfirmVersion applies the module's --bump answer, or returns the suggestion under Yes. A
// keyword counts from the last stable version, never leading below the floor, and gives the
// next free pre-release of that version when v.Beta.
func (s *Scripted) ConfirmVersion(module string, v Version, _ []string) (string, error) {
	answer, ok := s.answers.Bump[module]
	if !ok {
		if s.answers.Yes {
			return v.Suggested, nil
		}
		return "", fmt.Errorf("no answer for the version of %s: pass --bump %s=<minor|vX.Y.Z> or --yes", module, module)
	}
	for _, b := range []version.Bump{version.Patch, version.Minor, version.Major} {
		if answer == b.String() {
			next, err := version.Target(v.Stable, v.Floor, b)
			if err == nil && v.Beta {
				next = version.NextBeta(v.Current, next, v.Taken)
			}
			return next, err
		}
	}
	if err := version.Validate(v.Current, answer); err != nil {
		return "", fmt.Errorf("--bump %s=%s: %w", module, answer, err)
	}
	return answer, nil
}

// EditNotes returns the content of the module's --notes file, or generated under Yes.
func (s *Scripted) EditNotes(module, _ string, generated string) (string, error) {
	path, ok := s.answers.Notes[module]
	if !ok {
		if s.answers.Yes {
			return generated, nil
		}
		return "", fmt.Errorf("no answer for the notes of %s: pass --notes %s=<file> or --yes", module, module)
	}
	data, err := s.readFile(path)
	if err != nil {
		return "", fmt.Errorf("--notes %s=%s: %w", module, path, err)
	}
	return string(data), nil
}

// Confirm answers true under Yes and is otherwise an error.
func (s *Scripted) Confirm(question string) (bool, error) {
	if s.answers.Yes {
		return true, nil
	}
	return false, fmt.Errorf("no answer for %q: pass --yes", question)
}

// ConfirmMigration accepts the major-version migration of module when --migrate names it or
// under Yes, and is otherwise an error naming --migrate.
func (s *Scripted) ConfirmMigration(module, question string) (bool, error) {
	if s.answers.Yes || slices.Contains(s.answers.Migrate, module) {
		return true, nil
	}
	return false, fmt.Errorf("no answer for %q: pass --migrate %s or --yes", question, module)
}

// SelectModules returns preselected without the skipped modules. It needs Yes or at least one
// skip to have an answer.
func (s *Scripted) SelectModules(title string, _ []string, preselected []string) ([]string, error) {
	if !s.answers.Yes && len(s.answers.Skip) == 0 {
		return nil, fmt.Errorf("no answer for %q: pass --skip <module> or --yes", title)
	}
	var out []string
	for _, m := range preselected {
		if !slices.Contains(s.answers.Skip, m) {
			out = append(out, m)
		}
	}
	return out, nil
}
