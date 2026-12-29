package prompt

import (
	"bytes"
	"errors"
	"reflect"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/charmbracelet/huh"
)

// scripted returns an accessible Interactive answering from input, and the buffer it draws on.
func scripted(input string) (*Interactive, *bytes.Buffer) {
	var out bytes.Buffer
	return NewInteractive(strings.NewReader(input), &out, true), &out
}

func TestInteractiveConfirmVersion(t *testing.T) {
	cases := []struct {
		name    string
		input   string
		want    string
		errHas  string
		outHas  []string
		wantErr error
	}{
		{name: "empty line accepts the suggestion", input: "\n", want: "v1.3.0"},
		{name: "override", input: "v2.0.0\n", want: "v2.0.0"},
		{name: "override is trimmed", input: "  v1.2.4  \n", want: "v1.2.4"},
		{name: "last line without newline", input: "v1.5.0", want: "v1.5.0"},
		{
			name:   "invalid then valid",
			input:  "banana\nv1.0.0\nv1.4.0\n",
			want:   "v1.4.0",
			outHas: []string{"invalid proposed version", "is not greater than v1.2.3"},
		},
		{name: "input closed", input: "", errHas: "version of libs/a", wantErr: ErrInputClosed},
		{name: "input closed after invalid", input: "banana\n", errHas: "input closed", wantErr: ErrInputClosed},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p, out := scripted(tc.input)
			got, err := p.ConfirmVersion("libs/a", released, []string{"feat: a", "fix: b"})
			checkErr(t, err, tc.errHas)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("error = %v, want %v", err, tc.wantErr)
			}
			if got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
			for _, s := range append(tc.outHas, "Version of libs/a (current v1.2.3)") {
				if !strings.Contains(out.String(), s) {
					t.Errorf("output %q does not contain %q", out.String(), s)
				}
			}
		})
	}
}

func TestInteractiveConfirmVersionOfABeta(t *testing.T) {
	p, out := scripted("v1.2.0\nv1.2.0-rc.1\n")
	v := Version{Current: "v1.2.0-beta.2", Stable: "v1.1.0", Floor: "v1.2.0", Suggested: "v1.2.0-beta.3", Beta: true}
	got, err := p.ConfirmVersion("libs/a", v, nil)
	if err != nil || got != "v1.2.0-rc.1" {
		t.Fatalf("got %q, %v", got, err)
	}
	for _, s := range []string{"(current v1.2.0-beta.2, last stable v1.1.0)", "v1.2.0 is stable"} {
		if !strings.Contains(out.String(), s) {
			t.Errorf("output %q does not contain %q", out.String(), s)
		}
	}
}

func TestInteractiveAsksAgainForATakenVersion(t *testing.T) {
	// An empty line accepts the suggestion, which is judged like a typed answer.
	for _, taken := range []string{"v2.0.0", ""} {
		p, out := scripted(taken + "\nv1.4.0\n")
		v := Version{Current: "v1.2.3", Stable: "v1.2.3", Suggested: "v2.0.0", Taken: []string{"v1.2.3", "v2.0.0"}}
		got, err := p.ConfirmVersion("libs/a", v, nil)
		if err != nil || got != "v1.4.0" {
			t.Errorf("%q: got %q, %v, want v1.4.0", taken, got, err)
		}
		if want := "v2.0.0 is already tagged: enter a version that is free"; !strings.Contains(out.String(), want) {
			t.Errorf("%q: output %q does not contain %q", taken, out.String(), want)
		}
	}
}

func TestVersionCheck(t *testing.T) {
	stable := Version{Current: "v1.2.0", Suggested: "v1.3.0", Taken: []string{"v1.2.0", "v1.3.0-beta.1", "v2.0.0"}}
	beta := stable
	beta.Beta, beta.Suggested = true, "v1.3.0-beta.2"
	for _, c := range []struct {
		v      Version
		answer string
		is     error
		errHas string
	}{
		{stable, "v1.3.0", nil, ""},
		{stable, "v1.3.0-beta.2", nil, ""},
		{stable, "v1.2.0", nil, "is not greater than v1.2.0"},
		{stable, "v2.0.0", ErrTaken, "v2.0.0 is already tagged"},
		{stable, "v1.3.0-beta.1", ErrTaken, "v1.3.0-beta.1 is already tagged"},
		{beta, "v1.3.0-beta.2", nil, ""},
		{beta, "v1.3.0-beta.1", ErrTaken, "v1.3.0-beta.1 is already tagged"},
		{beta, "v1.3.0", ErrStable, "v1.3.0 is stable: a beta release needs a pre-release such as v1.3.0-beta.2"},
	} {
		err := c.v.Check(c.answer)
		checkErr(t, err, c.errHas)
		if c.is != nil && !errors.Is(err, c.is) {
			t.Errorf("Check(%q), beta %v = %v, want %v", c.answer, c.v.Beta, err, c.is)
		}
	}
}

func TestInteractiveEditNotes(t *testing.T) {
	cases := []struct {
		name    string
		input   string
		want    string
		wantErr error
	}{
		{name: "empty line keeps generated", input: "\n", want: "generated"},
		{name: "edited", input: "rewritten notes\n", want: "rewritten notes"},
		{name: "input closed", input: "", wantErr: ErrInputClosed},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p, out := scripted(tc.input)
			got, err := p.EditNotes("libs/a", "v1.3.0", "generated")
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("error = %v, want %v", err, tc.wantErr)
			}
			if got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
			if !strings.Contains(out.String(), "Release notes for libs/a v1.3.0") {
				t.Errorf("output %q does not name the module and version", out.String())
			}
		})
	}
}

func TestInteractiveConfirm(t *testing.T) {
	cases := []struct {
		name    string
		input   string
		want    bool
		wantErr error
	}{
		{name: "yes", input: "y\n", want: true},
		{name: "no", input: "no\n", want: false},
		{name: "empty line is no", input: "\n", want: false},
		{name: "unrecognised then yes", input: "maybe\nyes\n", want: true},
		{name: "input closed", input: "", wantErr: ErrInputClosed},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p, _ := scripted(tc.input)
			got, err := p.Confirm("Open the release pull request?")
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("error = %v, want %v", err, tc.wantErr)
			}
			if got != tc.want {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestInteractiveSelectModules(t *testing.T) {
	options := []string{"libs/a", "libs/b", "services/c"}
	cases := []struct {
		name    string
		input   string
		want    []string
		wantErr error
	}{
		{name: "keep the preselection", input: "0\n", want: []string{"libs/a", "services/c"}},
		{name: "toggle modules", input: "1\n2\n0\n", want: []string{"libs/b", "services/c"}},
		{name: "out of range then done", input: "9\n0\n", want: []string{"libs/a", "services/c"}},
		{name: "input closed", input: "1\n", wantErr: ErrInputClosed},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p, _ := scripted(tc.input)
			got, err := p.SelectModules("Modules to release", options, []string{"libs/a", "services/c"})
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("error = %v, want %v", err, tc.wantErr)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestInteractiveAnswersSuccessiveQuestionsFromOneInput(t *testing.T) {
	p, _ := scripted("y\nv2.0.0\n2\n0\nfinal notes\n")
	if ok, err := p.Confirm("go?"); err != nil || !ok {
		t.Fatalf("Confirm = %v, %v", ok, err)
	}
	if v, err := p.ConfirmVersion("libs/a", released, nil); err != nil || v != "v2.0.0" {
		t.Fatalf("ConfirmVersion = %q, %v", v, err)
	}
	mods, err := p.SelectModules("modules", []string{"libs/a", "libs/b"}, []string{"libs/a"})
	if err != nil || !reflect.DeepEqual(mods, []string{"libs/a", "libs/b"}) {
		t.Fatalf("SelectModules = %v, %v", mods, err)
	}
	if notes, err := p.EditNotes("libs/a", "v2.0.0", "generated"); err != nil || notes != "final notes" {
		t.Fatalf("EditNotes = %q, %v", notes, err)
	}
	if _, err := p.Confirm("again?"); !errors.Is(err, ErrInputClosed) {
		t.Fatalf("Confirm after the input ends = %v, want %v", err, ErrInputClosed)
	}
}

func TestInteractiveReadError(t *testing.T) {
	boom := errors.New("boom")
	p := NewInteractive(iotest.ErrReader(boom), &bytes.Buffer{}, true)
	_, err := p.Confirm("go?")
	if !errors.Is(err, boom) || errors.Is(err, ErrInputClosed) {
		t.Fatalf("error = %v, want it to wrap %v", err, boom)
	}
	checkErr(t, err, "read input")
}

func TestInteractiveTerminalForm(t *testing.T) {
	t.Run("enter submits the default", func(t *testing.T) {
		p := NewInteractive(strings.NewReader("\r"), &bytes.Buffer{}, false)
		if ok, err := p.Confirm("go?"); err != nil || ok {
			t.Fatalf("Confirm = %v, %v; want false, nil", ok, err)
		}
	})
	t.Run("ctrl-c aborts", func(t *testing.T) {
		p := NewInteractive(strings.NewReader("\x03"), &bytes.Buffer{}, false)
		if _, err := p.Confirm("go?"); !errors.Is(err, huh.ErrUserAborted) {
			t.Fatalf("error = %v, want %v", err, huh.ErrUserAborted)
		}
	})
}

func TestNew(t *testing.T) {
	cases := []struct {
		name            string
		isTTY           bool
		yes             bool
		wantInteractive bool
	}{
		{"terminal", true, false, true},
		{"terminal with yes", true, true, false},
		{"no terminal", false, false, false},
		{"no terminal with yes", false, true, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := New(tc.isTTY, ScriptedAnswers{Yes: tc.yes})
			_, interactive := got.(*Interactive)
			_, scripted := got.(*Scripted)
			if interactive != tc.wantInteractive || scripted == tc.wantInteractive {
				t.Errorf("New = %T, want interactive %v", got, tc.wantInteractive)
			}
		})
	}
}
