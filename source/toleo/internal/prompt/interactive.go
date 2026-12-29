package prompt

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/charmbracelet/huh"

	"github.com/pedromvgomes/toleo/internal/version"
)

// ErrInputClosed is returned when the input ends before a question is answered.
var ErrInputClosed = errors.New("input closed before the question was answered")

// Interactive is a Prompter that asks each question as a huh form on a terminal.
//
// In accessible mode the forms are plain line-by-line prompts instead of a redrawn screen: each
// question reads one line, and an empty line accepts the default. Accessible mode is what a
// screen reader needs, and it is what lets a script drive the forms through the input.
type Interactive struct {
	in         io.Reader
	out        io.Writer
	accessible bool
	// lines tracks the input in accessible mode, where huh answers every question with its
	// default once the input ends. It is nil otherwise.
	lines *lineReader
}

// NewInteractive returns an Interactive reading answers from in and drawing forms on out.
func NewInteractive(in io.Reader, out io.Writer, accessible bool) *Interactive {
	i := &Interactive{in: in, out: out, accessible: accessible}
	if accessible {
		i.lines = &lineReader{r: in}
		i.in = i.lines
	}
	return i
}

// ConfirmVersion asks for the version of module, offering the suggestion and listing the
// reasons for it. An answer must be a version greater than the current one, and a pre-release
// when v.Beta; an empty answer accepts the suggestion.
func (i *Interactive) ConfirmVersion(module string, v Version, reasons []string) (string, error) {
	title := fmt.Sprintf("Version of %s (current %s)", module, v.Current)
	if v.Stable != v.Current {
		title = fmt.Sprintf("Version of %s (current %s, last stable %s)", module, v.Current, v.Stable)
	}
	answer := v.Suggested
	input := huh.NewInput().
		Title(title).
		Description(strings.Join(reasons, "\n")).
		Value(&answer).
		Validate(func(s string) error {
			s = cmp.Or(strings.TrimSpace(s), v.Suggested)
			if err := version.Validate(v.Current, s); err != nil {
				return err
			}
			if v.Beta && version.Channel(s) != version.Beta {
				return fmt.Errorf("%s is stable: a beta release needs a pre-release such as %s", s, v.Suggested)
			}
			return nil
		})
	if err := i.run(input); err != nil {
		return "", fmt.Errorf("version of %s: %w", module, err)
	}
	return cmp.Or(strings.TrimSpace(answer), v.Suggested), nil
}

// EditNotes asks for the release notes of module at version in a text area pre-filled with
// generated. The text area opens $EDITOR on request.
func (i *Interactive) EditNotes(module, version, generated string) (string, error) {
	notes := generated
	text := huh.NewText().
		Title(fmt.Sprintf("Release notes for %s %s", module, version)).
		Value(&notes)
	if err := i.run(text); err != nil {
		return "", fmt.Errorf("notes of %s: %w", module, err)
	}
	return notes, nil
}

// Confirm asks a yes or no question whose default is no.
func (i *Interactive) Confirm(question string) (bool, error) {
	var ok bool
	if err := i.run(huh.NewConfirm().Title(question).Value(&ok)); err != nil {
		return false, fmt.Errorf("%q: %w", question, err)
	}
	return ok, nil
}

// SelectModules asks which of options to keep, with preselected already chosen.
func (i *Interactive) SelectModules(title string, options []string, preselected []string) ([]string, error) {
	selected := slices.Clone(preselected)
	field := huh.NewMultiSelect[string]().
		Title(title).
		Options(huh.NewOptions(options...)...).
		Value(&selected)
	if err := i.run(field); err != nil {
		return nil, fmt.Errorf("%q: %w", title, err)
	}
	return selected, nil
}

// run asks field as a one-field form.
func (i *Interactive) run(field huh.Field) error {
	form := huh.NewForm(huh.NewGroup(field)).
		WithInput(i.in).
		WithOutput(i.out).
		WithAccessible(i.accessible)
	if err := form.Run(); err != nil {
		return err
	}
	return i.lines.failure()
}

// lineReader hands huh its input one byte at a time and records how the input ended.
//
// huh reads each accessible prompt through a fresh bufio.Scanner, so a reader that returned
// more than one line per Read would lose the lines the previous scanner buffered. huh also
// answers with the default when the input ends, so the end is recorded here to be reported.
type lineReader struct {
	r io.Reader
	// partial is set while a line has been started but not ended. Input ending there still
	// answers the question with that last line.
	partial bool
	err     error
}

func (l *lineReader) Read(p []byte) (int, error) {
	n, err := l.r.Read(p[:1])
	if n == 1 {
		l.partial = p[0] != '\n'
	}
	if err != nil {
		if !l.partial || !errors.Is(err, io.EOF) {
			l.err = err
		}
		l.partial = false
	}
	return n, err
}

// failure reports the error that ended the input before a question was answered, if any.
func (l *lineReader) failure() error {
	switch {
	case l == nil || l.err == nil:
		return nil
	case errors.Is(l.err, io.EOF):
		return ErrInputClosed
	default:
		return fmt.Errorf("read input: %w", l.err)
	}
}
