package prompt

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestScriptedConfirmVersion(t *testing.T) {
	cases := []struct {
		name    string
		answers ScriptedAnswers
		want    string
		errHas  string
	}{
		{"yes accepts the suggestion", ScriptedAnswers{Yes: true}, "v1.3.0", ""},
		{"bump keyword", ScriptedAnswers{Bump: map[string]string{"libs/a": "major"}}, "v2.0.0", ""},
		{"patch keyword", ScriptedAnswers{Bump: map[string]string{"libs/a": "patch"}}, "v1.2.4", ""},
		{"explicit version verbatim", ScriptedAnswers{Bump: map[string]string{"libs/a": "v1.9.0"}}, "v1.9.0", ""},
		{"bump wins over yes", ScriptedAnswers{Yes: true, Bump: map[string]string{"libs/a": "patch"}}, "v1.2.4", ""},
		{"invalid version", ScriptedAnswers{Bump: map[string]string{"libs/a": "banana"}}, "", "invalid proposed version"},
		{"version not greater", ScriptedAnswers{Bump: map[string]string{"libs/a": "v1.0.0"}}, "", "not greater"},
		{"no answer", ScriptedAnswers{}, "", "--bump libs/a=<minor|vX.Y.Z> or --yes"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := NewScripted(tc.answers, nil).ConfirmVersion("libs/a", "v1.2.3", "v1.3.0", nil)
			checkErr(t, err, tc.errHas)
			if got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestScriptedEditNotes(t *testing.T) {
	read := func(path string) ([]byte, error) {
		if path == "missing.md" {
			return nil, errors.New("boom")
		}
		return []byte("from " + path), nil
	}
	cases := []struct {
		name    string
		answers ScriptedAnswers
		want    string
		errHas  string
	}{
		{"yes keeps generated", ScriptedAnswers{Yes: true}, "generated", ""},
		{"file replaces notes", ScriptedAnswers{Notes: map[string]string{"libs/a": "a.md"}}, "from a.md", ""},
		{"read error", ScriptedAnswers{Notes: map[string]string{"libs/a": "missing.md"}}, "", "boom"},
		{"no answer", ScriptedAnswers{}, "", "--notes libs/a=<file> or --yes"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := NewScripted(tc.answers, read).EditNotes("libs/a", "v1.3.0", "generated")
			checkErr(t, err, tc.errHas)
			if got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

func TestNewScriptedDefaultsToOSReadFile(t *testing.T) {
	s := NewScripted(ScriptedAnswers{Notes: map[string]string{"m": "/nonexistent/notes.md"}}, nil)
	if _, err := s.EditNotes("m", "v1.0.0", ""); err == nil {
		t.Fatal("want an error reading a missing file")
	}
}

func TestScriptedConfirm(t *testing.T) {
	if ok, err := NewScripted(ScriptedAnswers{Yes: true}, nil).Confirm("go?"); err != nil || !ok {
		t.Errorf("Confirm under yes = %v, %v", ok, err)
	}
	_, err := NewScripted(ScriptedAnswers{}, nil).Confirm("go?")
	checkErr(t, err, "pass --yes")
}

func TestScriptedSelectModules(t *testing.T) {
	pre := []string{"libs/a", "services/c"}
	cases := []struct {
		name    string
		answers ScriptedAnswers
		want    []string
		errHas  string
	}{
		{"yes returns preselected", ScriptedAnswers{Yes: true}, pre, ""},
		{"skip removes modules", ScriptedAnswers{Skip: []string{"services/c"}}, []string{"libs/a"}, ""},
		{"yes with skip", ScriptedAnswers{Yes: true, Skip: []string{"libs/a"}}, []string{"services/c"}, ""},
		{"no answer", ScriptedAnswers{}, nil, "--skip <module> or --yes"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := NewScripted(tc.answers, nil).SelectModules("modules", pre, pre)
			checkErr(t, err, tc.errHas)
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestNew(t *testing.T) {
	t.Cleanup(func() { interactive = nil })
	marker := &Scripted{}
	interactive = func() Prompter { return marker }

	cases := []struct {
		name            string
		isTTY           bool
		yes             bool
		wantInteractive bool
	}{
		{"terminal", true, false, true},
		{"terminal with yes", true, true, false},
		{"no terminal", false, false, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := New(tc.isTTY, ScriptedAnswers{Yes: tc.yes})
			if (got == Prompter(marker)) != tc.wantInteractive {
				t.Errorf("interactive = %v, want %v", got == Prompter(marker), tc.wantInteractive)
			}
		})
	}

	interactive = nil
	if _, ok := New(true, ScriptedAnswers{}).(*Scripted); !ok {
		t.Error("New without a terminal implementation should return Scripted")
	}
}

func checkErr(t *testing.T, err error, want string) {
	t.Helper()
	switch {
	case want == "" && err != nil:
		t.Fatalf("unexpected error: %v", err)
	case want != "" && (err == nil || !strings.Contains(err.Error(), want)):
		t.Fatalf("error = %v, want it to contain %q", err, want)
	}
}
