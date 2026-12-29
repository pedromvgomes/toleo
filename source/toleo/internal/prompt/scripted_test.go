package prompt

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

// released is the version question of a module at v1.2.3 that is not on a beta.
var released = Version{Current: "v1.2.3", Stable: "v1.2.3", Floor: "v1.2.3", Suggested: "v1.3.0"}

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
			got, err := NewScripted(tc.answers, nil).ConfirmVersion("libs/a", released, nil)
			checkErr(t, err, tc.errHas)
			if got != tc.want {
				t.Errorf("got %q, want %q", got, tc.want)
			}
		})
	}
}

// A keyword counts from the last stable version and never leads below the floor.
func TestScriptedConfirmVersionOfAModuleOnABeta(t *testing.T) {
	for _, tc := range []struct {
		answer string
		beta   bool
		want   string
	}{
		{"patch", false, "v1.2.0"},
		{"minor", false, "v1.2.0"},
		{"major", false, "v2.0.0"},
		{"patch", true, "v1.2.0-beta.3"},
		{"major", true, "v2.0.0-beta.1"},
		{"v1.2.0-rc.1", true, "v1.2.0-rc.1"},
	} {
		v := Version{Current: "v1.2.0-beta.2", Stable: "v1.1.0", Floor: "v1.2.0", Suggested: "v1.2.0", Beta: tc.beta}
		got, err := NewScripted(ScriptedAnswers{Bump: map[string]string{"libs/a": tc.answer}}, nil).ConfirmVersion("libs/a", v, nil)
		if err != nil || got != tc.want {
			t.Errorf("%s, beta %v: got %q, %v; want %q", tc.answer, tc.beta, got, err, tc.want)
		}
	}
}

func TestScriptedKeywordSkipsATakenPreRelease(t *testing.T) {
	v := Version{Current: "v1.1.0", Stable: "v1.1.0", Floor: "v1.1.0", Beta: true, Taken: []string{"v1.2.0-beta.1"}}
	got, err := NewScripted(ScriptedAnswers{Bump: map[string]string{"libs/a": "minor"}}, nil).ConfirmVersion("libs/a", v, nil)
	if err != nil || got != "v1.2.0-beta.2" {
		t.Errorf("got %q, %v, want v1.2.0-beta.2", got, err)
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
	ok, err := NewScripted(ScriptedAnswers{}, nil).Confirm("go?")
	checkErr(t, err, "pass --yes")
	if ok {
		t.Error("Confirm with no answer = true, want false")
	}
}

func TestScriptedConfirmMigration(t *testing.T) {
	for _, tc := range []struct {
		name    string
		answers ScriptedAnswers
		want    bool
		errHas  string
	}{
		{"yes accepts", ScriptedAnswers{Yes: true}, true, ""},
		{"migrate names the module", ScriptedAnswers{Migrate: []string{"libs/b", "libs/a"}}, true, ""},
		{"migrate names another module", ScriptedAnswers{Migrate: []string{"libs/b"}}, false,
			`no answer for "migrate libs/a?": pass --migrate libs/a or --yes`},
		{"no answer", ScriptedAnswers{}, false, "pass --migrate libs/a or --yes"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := NewScripted(tc.answers, nil).ConfirmMigration("libs/a", "migrate libs/a?")
			checkErr(t, err, tc.errHas)
			if got != tc.want {
				t.Errorf("got %v, want %v", got, tc.want)
			}
		})
	}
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

func checkErr(t *testing.T, err error, want string) {
	t.Helper()
	switch {
	case want == "" && err != nil:
		t.Fatalf("unexpected error: %v", err)
	case want != "" && (err == nil || !strings.Contains(err.Error(), want)):
		t.Fatalf("error = %v, want it to contain %q", err, want)
	}
}
