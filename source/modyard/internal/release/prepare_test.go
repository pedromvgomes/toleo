package release

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/vipengele/modyard/internal/config"
	"github.com/vipengele/modyard/internal/git/gittest"
	"github.com/vipengele/modyard/internal/plan"
	"github.com/vipengele/modyard/internal/planfile"
	"github.com/vipengele/modyard/internal/prompt"
	"github.com/vipengele/modyard/internal/workspace"
)

// The workspace: b and d require a, c requires a and b. b cascades from a, c from every
// dependency, d from nothing.
const modyardYAML = `version: 1
modules:
  - path: libs/a
    tag_prefix: libs/a/
  - path: libs/b
    tag_prefix: libs/b/
    bump_on: [libs/a]
  - path: libs/c
    tag_prefix: libs/c/
    bump_on: all
  - path: libs/d
    tag_prefix: libs/d/
`

func workspaceFiles() fstest.MapFS {
	return fstest.MapFS{
		".modyard.yaml": {Data: []byte(modyardYAML)},
		"libs/a/go.mod": {Data: []byte("module example.com/a\n\ngo 1.22\n")},
		"libs/b/go.mod": {Data: []byte("module example.com/b\n\ngo 1.22\n\nrequire example.com/a v0.1.0\n")},
		"libs/c/go.mod": {Data: []byte("module example.com/c\n\ngo 1.22\n\nrequire (\n\texample.com/a v0.1.0\n\texample.com/b v0.1.0\n)\n")},
		"libs/d/go.mod": {Data: []byte("module example.com/d\n\ngo 1.22\n\nrequire example.com/a v0.1.0\n")},
	}
}

var released = []string{"libs/a/", "libs/b/", "libs/c/", "libs/d/"}

// tagged returns a Fake whose modules are all tagged v0.1.0 at the first commit.
func tagged() *gittest.Fake {
	g := gittest.NewFake()
	g.AddCommit("chore: start", "", "libs/a/go.mod", "libs/b/go.mod", "libs/c/go.mod", "libs/d/go.mod")
	for _, p := range released {
		g.AddTag(p+"v0.1.0", "HEAD")
	}
	return g
}

var now = time.Date(2026, 12, 1, 23, 30, 0, 0, time.FixedZone("UTC-3", -3*3600))

// writes records the Prepared values Write is called with.
type writes struct {
	calls []Prepared
	err   error
}

func (w *writes) write(p Prepared) error {
	w.calls = append(w.calls, p)
	return w.err
}

func deps(fsys fstest.MapFS, g *gittest.Fake, p prompt.Prompter, w *writes) Deps {
	return Deps{FS: fsys, Git: g, Prompter: p, Now: func() time.Time { return now }, Write: w.write}
}

func scripted(a prompt.ScriptedAnswers) prompt.Prompter {
	return prompt.NewScripted(a, func(path string) ([]byte, error) {
		if path == "missing" {
			return nil, errors.New("no such file")
		}
		return []byte("notes from " + path + "\n"), nil
	})
}

// fake is a Prompter whose answers are set per test. A nil answer function accepts the
// suggestion.
type fake struct {
	selectFn  func(options []string) ([]string, error)
	versionFn func(module, current, suggested string) (string, error)
	notesFn   func(module, version, generated string) (string, error)

	asked    []string
	versions [][]string
	reasons  map[string][]string
}

func (f *fake) ConfirmVersion(module, current, suggested string, reasons []string) (string, error) {
	f.asked = append(f.asked, "version "+module)
	f.versions = append(f.versions, []string{module, current, suggested})
	if f.reasons == nil {
		f.reasons = map[string][]string{}
	}
	f.reasons[module] = reasons
	if f.versionFn != nil {
		return f.versionFn(module, current, suggested)
	}
	return suggested, nil
}

func (f *fake) EditNotes(module, version, generated string) (string, error) {
	f.asked = append(f.asked, "notes "+module)
	if f.notesFn != nil {
		return f.notesFn(module, version, generated)
	}
	return generated, nil
}

func (f *fake) Confirm(string) (bool, error) {
	f.asked = append(f.asked, "confirm")
	return true, nil
}

func (f *fake) SelectModules(title string, options []string, preselected []string) ([]string, error) {
	f.asked = append(f.asked, "select "+title+": "+strings.Join(options, ","))
	if !reflect.DeepEqual(options, preselected) {
		f.asked = append(f.asked, "preselected "+strings.Join(preselected, ","))
	}
	if f.selectFn != nil {
		return f.selectFn(options)
	}
	return preselected, nil
}

func dirs(rs []Release) []string {
	var out []string
	for _, r := range rs {
		out = append(out, r.Dir+"@"+r.Version+"/"+r.Reason)
	}
	return out
}

func TestFeatOnADependencyReleasesItAndCascadesToItsBumpOnDependents(t *testing.T) {
	g := tagged()
	feat := g.AddCommit("feat(a): add thing", "", "libs/a/a.go")
	w := &writes{}
	p := &fake{}

	res, err := Prepare(deps(workspaceFiles(), g, p, w), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Head != feat {
		t.Errorf("head %q, want %q", res.Head, feat)
	}
	want := []Release{
		{Dir: "libs/a", Module: "example.com/a", Previous: "v0.1.0", Suggested: "v0.2.0", Version: "v0.2.0", Level: 0, Reason: planfile.ReasonChanged,
			Notes: "## v0.2.0 - 2026-12-02\n\n### Features\n\n- **a:** add thing (" + feat[:7] + ")\n"},
		{Dir: "libs/b", Module: "example.com/b", Previous: "v0.1.0", Suggested: "v0.1.1", Version: "v0.1.1", Level: 1, Reason: planfile.ReasonCascade,
			Notes: "## v0.1.1 - 2026-12-02\n\n### Other changes\n\n- Require example.com/a v0.2.0\n"},
		{Dir: "libs/c", Module: "example.com/c", Previous: "v0.1.0", Suggested: "v0.1.1", Version: "v0.1.1", Level: 2, Reason: planfile.ReasonCascade,
			Notes: "## v0.1.1 - 2026-12-02\n\n### Other changes\n\n- Require example.com/a v0.2.0\n- Require example.com/b v0.1.1\n"},
	}
	if !reflect.DeepEqual(res.Releases, want) {
		t.Errorf("releases\n%+v\nwant\n%+v", res.Releases, want)
	}
	if res.Skipped != nil {
		t.Errorf("skipped %v", res.Skipped)
	}
	wantAsked := []string{
		"select " + SelectTitle + ": libs/a,libs/b,libs/c",
		"version libs/a", "notes libs/a",
		"version libs/b", "notes libs/b",
		"version libs/c", "notes libs/c",
	}
	if !reflect.DeepEqual(p.asked, wantAsked) {
		t.Errorf("asked %q, want %q", p.asked, wantAsked)
	}
	wantReasons := map[string][]string{
		"libs/a": {"feat(a): add thing"},
		"libs/b": {"bump_on libs/a, releasing as v0.2.0"},
		"libs/c": {"bump_on libs/a, releasing as v0.2.0", "bump_on libs/b, releasing as v0.1.1"},
	}
	if !reflect.DeepEqual(p.reasons, wantReasons) {
		t.Errorf("reasons %q, want %q", p.reasons, wantReasons)
	}
	if len(w.calls) != 1 {
		t.Fatalf("write called %d times", len(w.calls))
	}
	got := w.calls[0]
	if !reflect.DeepEqual(got.Result, res) || got.Workspace.Module("libs/b") == nil || len(got.Config.Modules) != 4 {
		t.Errorf("write got %+v", got)
	}
}

func TestCascadeUsesTheVersionTheDependencyWasConfirmedAt(t *testing.T) {
	g := tagged()
	g.AddCommit("fix: repair", "", "libs/a/a.go")
	p := &fake{versionFn: func(module, _, suggested string) (string, error) {
		if module == "libs/a" {
			return "v1.0.0", nil
		}
		return suggested, nil
	}}

	res, err := Prepare(deps(workspaceFiles(), g, p, &writes{}), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if got := p.reasons["libs/b"]; !reflect.DeepEqual(got, []string{"bump_on libs/a, releasing as v1.0.0"}) {
		t.Errorf("libs/b reasons %q", got)
	}
	if !strings.Contains(res.Releases[1].Notes, "- Require example.com/a v1.0.0\n") {
		t.Errorf("libs/b notes %q", res.Releases[1].Notes)
	}
}

func TestChangedModuleNotesListTheReleasingDependenciesItRequires(t *testing.T) {
	g := tagged()
	g.AddCommit("feat: add a", "", "libs/a/a.go")
	fix := g.AddCommit("fix: repair d", "", "libs/d/d.go")

	res, err := Prepare(deps(workspaceFiles(), g, &fake{}, &writes{}), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if got := dirs(res.Releases); !reflect.DeepEqual(got, []string{
		"libs/a@v0.2.0/changed", "libs/b@v0.1.1/cascade", "libs/d@v0.1.1/changed", "libs/c@v0.1.1/cascade",
	}) {
		t.Errorf("releases %q", got)
	}
	wantD := "## v0.1.1 - 2026-12-02\n\n### Fixes\n\n- repair d (" + fix[:7] + ")\n\n### Other changes\n\n- Require example.com/a v0.2.0\n"
	if got := res.Releases[2].Notes; got != wantD {
		t.Errorf("libs/d notes %q, want %q", got, wantD)
	}
}

func TestNothingToReleaseAsksNothingAndWritesNothing(t *testing.T) {
	g := tagged()
	w := &writes{}
	p := &fake{}

	res, err := Prepare(deps(workspaceFiles(), g, p, w), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Releases) != 0 || res.Skipped != nil || res.Head == "" {
		t.Errorf("result %+v", res)
	}
	if p.asked != nil || w.calls != nil {
		t.Errorf("asked %q, wrote %d", p.asked, len(w.calls))
	}
}

func TestSkippedChangedModuleIsRecordedAndWithdrawsItsCascade(t *testing.T) {
	for _, tc := range []struct {
		name    string
		reasons map[string]string
		want    string
	}{
		{"given reason", map[string]string{"libs/a": "waiting on review"}, "waiting on review"},
		{"default reason", nil, DefaultSkipReason},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g := tagged()
			g.AddCommit("feat: add a", "", "libs/a/a.go")
			g.AddCommit("fix: repair d", "", "libs/d/d.go")
			w := &writes{}

			res, err := Prepare(deps(workspaceFiles(), g, scripted(prompt.ScriptedAnswers{Yes: true, Skip: []string{"libs/a"}}), w),
				Options{SkipReasons: tc.reasons})
			if err != nil {
				t.Fatal(err)
			}
			if got := dirs(res.Releases); !reflect.DeepEqual(got, []string{"libs/d@v0.1.1/changed"}) {
				t.Errorf("releases %q", got)
			}
			if want := []planfile.Skip{{Path: "libs/a", Reason: tc.want}}; !reflect.DeepEqual(res.Skipped, want) {
				t.Errorf("skipped %v, want %v", res.Skipped, want)
			}
			if len(w.calls) != 1 {
				t.Errorf("write called %d times", len(w.calls))
			}
		})
	}
}

func TestSkippedModulesAreOrderedByDirectory(t *testing.T) {
	// a requires d, so d sits at a lower level than a and b although it sorts after them.
	fsys := workspaceFiles()
	fsys["libs/a/go.mod"] = &fstest.MapFile{Data: []byte("module example.com/a\n\ngo 1.22\n\nrequire example.com/d v0.1.0\n")}
	fsys["libs/d/go.mod"] = &fstest.MapFile{Data: []byte("module example.com/d\n\ngo 1.22\n")}
	g := tagged()
	g.AddCommit("fix: repair d", "", "libs/d/d.go")
	g.AddCommit("fix: repair b", "", "libs/b/b.go")
	g.AddCommit("fix: repair a", "", "libs/a/a.go")
	p := &fake{selectFn: func([]string) ([]string, error) { return nil, nil }}
	w := &writes{}

	res, err := Prepare(deps(fsys, g, p, w), Options{})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, s := range res.Skipped {
		got = append(got, s.Path)
	}
	if !reflect.DeepEqual(got, []string{"libs/a", "libs/b", "libs/d"}) {
		t.Errorf("skipped %q", got)
	}
	if res.Releases != nil || w.calls != nil {
		t.Errorf("released %v, wrote %d", res.Releases, len(w.calls))
	}
}

func TestDeselectedCascadeModuleNeitherReleasesNorIsSkipped(t *testing.T) {
	g := tagged()
	g.AddCommit("feat: add a", "", "libs/a/a.go")
	p := &fake{selectFn: func([]string) ([]string, error) { return []string{"libs/a", "libs/c"}, nil }}

	res, err := Prepare(deps(workspaceFiles(), g, p, &writes{}), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if got := dirs(res.Releases); !reflect.DeepEqual(got, []string{"libs/a@v0.2.0/changed", "libs/c@v0.1.1/cascade"}) {
		t.Errorf("releases %q", got)
	}
	if res.Skipped != nil {
		t.Errorf("skipped %v", res.Skipped)
	}
	if got := p.reasons["libs/c"]; !reflect.DeepEqual(got, []string{"bump_on libs/a, releasing as v0.2.0"}) {
		t.Errorf("libs/c reasons %q", got)
	}
}

func TestBumpOverrideReachesV1OnAZeroMajorModule(t *testing.T) {
	g := tagged()
	g.AddCommit("feat: add a", "", "libs/a/a.go")
	a := prompt.ScriptedAnswers{Yes: true, Bump: map[string]string{"libs/a": "v1.0.0", "libs/b": "minor"}}

	res, err := Prepare(deps(workspaceFiles(), g, scripted(a), &writes{}), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if got := dirs(res.Releases); !reflect.DeepEqual(got, []string{
		"libs/a@v1.0.0/changed", "libs/b@v0.2.0/cascade", "libs/c@v0.1.1/cascade",
	}) {
		t.Errorf("releases %q", got)
	}
	if res.Releases[0].Suggested != "v0.2.0" {
		t.Errorf("suggested %q", res.Releases[0].Suggested)
	}
}

func TestNotesFileReplacesTheGeneratedNotes(t *testing.T) {
	g := tagged()
	g.AddCommit("feat: add a", "", "libs/a/a.go")
	a := prompt.ScriptedAnswers{Yes: true, Notes: map[string]string{"libs/a": "a.md"}}

	res, err := Prepare(deps(workspaceFiles(), g, scripted(a), &writes{}), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Releases[0].Notes != "notes from a.md\n" {
		t.Errorf("notes %q", res.Releases[0].Notes)
	}
}

func TestUntaggedModuleReleasesAtItsInitialVersion(t *testing.T) {
	g := gittest.NewFake()
	g.AddCommit("feat: start", "", "libs/a/go.mod", "libs/b/go.mod", "libs/c/go.mod", "libs/d/go.mod")
	p := &fake{}

	res, err := Prepare(deps(workspaceFiles(), g, p, &writes{}), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if got := dirs(res.Releases); !reflect.DeepEqual(got, []string{
		"libs/a@v0.1.0/changed", "libs/b@v0.1.0/changed", "libs/d@v0.1.0/changed", "libs/c@v0.1.0/changed",
	}) {
		t.Errorf("releases %q", got)
	}
	if res.Releases[0].Previous != "" {
		t.Errorf("previous %q", res.Releases[0].Previous)
	}
	if got := p.versions[0]; !reflect.DeepEqual(got, []string{"libs/a", "v0.0.0", "v0.1.0"}) {
		t.Errorf("version question %q", got)
	}
}

func TestUntaggedModuleTakesAScriptedBumpKeyword(t *testing.T) {
	g := gittest.NewFake()
	g.AddCommit("feat: start", "", "libs/a/go.mod", "libs/b/go.mod", "libs/c/go.mod", "libs/d/go.mod")
	a := prompt.ScriptedAnswers{Yes: true, Bump: map[string]string{"libs/a": "patch"}}

	res, err := Prepare(deps(workspaceFiles(), g, scripted(a), &writes{}), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Releases[0].Version != "v0.0.1" {
		t.Errorf("version %q", res.Releases[0].Version)
	}
}

func TestUntaggedModuleRefusesAFirstReleaseThatChangesTheModulePath(t *testing.T) {
	g := gittest.NewFake()
	g.AddCommit("feat: start", "", "libs/a/go.mod", "libs/b/go.mod", "libs/c/go.mod", "libs/d/go.mod")
	a := prompt.ScriptedAnswers{Yes: true, Bump: map[string]string{"libs/a": "v2.0.0"}}
	w := &writes{}

	res, err := Prepare(deps(workspaceFiles(), g, scripted(a), w), Options{})
	var e *Error
	if !errors.As(err, &e) || e.Step != StepVersion {
		t.Fatalf("error %v, want an *Error at %q", err, StepVersion)
	}
	want := "version of libs/a: v2.0.0 enters a new major version from v0.0.0 (untagged), which changes the module path example.com/a"
	if !strings.Contains(err.Error(), want) {
		t.Errorf("error %q, want it to contain %q", err, want)
	}
	if !reflect.DeepEqual(res, Result{}) || w.calls != nil {
		t.Errorf("result %+v, writes %v alongside the error", res, w.calls)
	}
}

func TestResultFileCarriesReleasesAndSkippedWithoutTrees(t *testing.T) {
	res := Result{
		Head: "abc",
		Releases: []Release{{Dir: "libs/a", Module: "example.com/a", Previous: "v0.1.0", Suggested: "v0.2.0",
			Version: "v0.3.0", Level: 1, Reason: planfile.ReasonChanged, Notes: "n"}},
		Skipped: []planfile.Skip{{Path: "libs/b", Reason: "r"}},
	}
	want := planfile.File{
		Version: planfile.SchemaVersion,
		Releases: []planfile.Release{{Path: "libs/a", Module: "example.com/a", Previous: "v0.1.0", Version: "v0.3.0",
			Level: 1, Reason: planfile.ReasonChanged}},
		Skipped: []planfile.Skip{{Path: "libs/b", Reason: "r"}},
	}
	if got := res.File(); !reflect.DeepEqual(got, want) {
		t.Errorf("file %+v, want %+v", got, want)
	}
}

func TestNilWriteDecidesWithoutWriting(t *testing.T) {
	g := tagged()
	g.AddCommit("feat: add a", "", "libs/a/a.go")
	d := deps(workspaceFiles(), g, &fake{}, &writes{})
	d.Write = nil

	res, err := Prepare(d, Options{})
	if err != nil || len(res.Releases) != 3 {
		t.Errorf("releases %v, err %v", dirs(res.Releases), err)
	}
}

func TestPrepareFailsAtTheStepThatFails(t *testing.T) {
	boom := errors.New("boom")
	withFeat := func() *gittest.Fake {
		g := tagged()
		g.AddCommit("feat: add a", "", "libs/a/a.go")
		return g
	}
	edit := func(edit func(fstest.MapFS)) fstest.MapFS {
		fsys := workspaceFiles()
		edit(fsys)
		return fsys
	}

	for _, tc := range []struct {
		name   string
		fsys   fstest.MapFS
		git    func() *gittest.Fake
		prompt prompt.Prompter
		write  error
		step   string
		msg    string
	}{
		{
			name: "dirty tree",
			git:  func() *gittest.Fake { g := withFeat(); g.SetClean(false); return g },
			step: StepDirty, msg: "uncommitted changes",
		},
		{
			name: "status fails",
			git:  func() *gittest.Fake { g := withFeat(); g.FailNext("StatusClean", boom); return g },
			step: StepGit, msg: "boom",
		},
		{
			name: "missing config",
			fsys: edit(func(f fstest.MapFS) { delete(f, ".modyard.yaml") }),
			step: StepConfig, msg: "not found",
		},
		{
			name: "missing go.mod",
			fsys: edit(func(f fstest.MapFS) { delete(f, "libs/d/go.mod") }),
			step: StepWorkspace, msg: "libs/d/go.mod not found",
		},
		{
			name: "bump_on not a dependency",
			fsys: edit(func(f fstest.MapFS) {
				f[".modyard.yaml"] = &fstest.MapFile{Data: []byte(modyardYAML + "    bump_on: [libs/b]\n")}
			}),
			step: StepWorkspace, msg: "bump_on libs/b is not a direct dependency",
		},
		{
			name: "dependency cycle",
			fsys: edit(func(f fstest.MapFS) {
				f["libs/a/go.mod"] = &fstest.MapFile{Data: []byte("module example.com/a\n\nrequire example.com/b v0.1.0\n")}
			}),
			step: StepWorkspace, msg: "dependency cycle",
		},
		{
			name: "HEAD does not resolve",
			git:  func() *gittest.Fake { g := withFeat(); g.FailNext("ResolveRev", boom); return g },
			step: StepGit, msg: "boom",
		},
		{
			name: "history fails",
			git:  func() *gittest.Fake { g := withFeat(); g.FailNext("Tags", boom); return g },
			step: StepGit, msg: "history of module libs/a: boom",
		},
		{
			name:   "selection unanswered",
			prompt: scripted(prompt.ScriptedAnswers{}),
			step:   StepPrompt, msg: "pass --skip <module> or --yes",
		},
		{
			name:   "version unanswered",
			prompt: scripted(prompt.ScriptedAnswers{Skip: []string{"libs/d"}}),
			step:   StepPrompt, msg: "no answer for the version of libs/a",
		},
		{
			name:   "invalid override",
			prompt: scripted(prompt.ScriptedAnswers{Yes: true, Bump: map[string]string{"libs/a": "v0.1.0"}}),
			step:   StepPrompt, msg: "--bump libs/a=v0.1.0: proposed version v0.1.0 is not greater than v0.1.0",
		},
		{
			name:   "confirmed version not greater",
			prompt: &fake{versionFn: func(string, string, string) (string, error) { return "v0.0.9", nil }},
			step:   StepVersion, msg: "version of libs/a: proposed version v0.0.9 is not greater than v0.1.0",
		},
		{
			name:   "confirmed version invalid",
			prompt: &fake{versionFn: func(string, string, string) (string, error) { return "1.0", nil }},
			step:   StepVersion, msg: `version of libs/a: invalid proposed version "1.0"`,
		},
		{
			name:   "confirmed version changes the module path",
			prompt: &fake{versionFn: func(string, string, string) (string, error) { return "v2.0.0", nil }},
			step:   StepVersion, msg: "version of libs/a: v2.0.0 enters a new major version from v0.1.0, which changes the module path example.com/a",
		},
		{
			name:   "notes unanswered",
			prompt: scripted(prompt.ScriptedAnswers{Skip: []string{"libs/d"}, Bump: map[string]string{"libs/a": "minor"}}),
			step:   StepPrompt, msg: "no answer for the notes of libs/a",
		},
		{
			name:   "notes file unreadable",
			prompt: scripted(prompt.ScriptedAnswers{Yes: true, Notes: map[string]string{"libs/a": "missing"}}),
			step:   StepPrompt, msg: "--notes libs/a=missing: no such file",
		},
		{
			name:  "write fails",
			write: boom,
			step:  StepWrite, msg: "boom",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fsys, g, p := tc.fsys, withFeat(), tc.prompt
			if fsys == nil {
				fsys = workspaceFiles()
			}
			if tc.git != nil {
				g = tc.git()
			}
			if p == nil {
				p = &fake{}
			}
			w := &writes{err: tc.write}

			res, err := Prepare(deps(fsys, g, p, w), Options{})
			var e *Error
			if !errors.As(err, &e) {
				t.Fatalf("error %v is not an *Error", err)
			}
			if e.Step != tc.step || !strings.Contains(err.Error(), tc.msg) {
				t.Errorf("step %q, error %q; want step %q, error containing %q", e.Step, err, tc.step, tc.msg)
			}
			if !reflect.DeepEqual(res, Result{}) {
				t.Errorf("result %+v alongside the error", res)
			}
			if tc.write == nil && w.calls != nil {
				t.Errorf("write called after a failure")
			}
		})
	}
}

func TestDecideReportsNoReleaseAlongsideAnError(t *testing.T) {
	boom := errors.New("boom")
	fsys := workspaceFiles()
	cfg, err := config.Load(fsys)
	if err != nil {
		t.Fatal(err)
	}
	ws, err := workspace.Load(fsys, cfg)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		p    *fake
		step string
	}{
		{"version unanswered", &fake{versionFn: func(string, string, string) (string, error) { return "", boom }}, StepPrompt},
		{"version not greater", &fake{versionFn: func(string, string, string) (string, error) { return "v0.0.9", nil }}, StepVersion},
		{"version changes the module path", &fake{versionFn: func(string, string, string) (string, error) { return "v2.0.0", nil }}, StepVersion},
		{"notes unanswered", &fake{notesFn: func(string, string, string) (string, error) { return "", boom }}, StepPrompt},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := decider{deps: Deps{Prompter: tc.p}, ws: ws, releasing: map[string]string{}, date: "2026-12-01"}
			rel, ok, err := d.decide(plan.Module{Dir: "libs/a", Current: "v0.1.0", Next: "v0.2.0", Changed: true})
			var e *Error
			if !errors.As(err, &e) || e.Step != tc.step {
				t.Errorf("err = %v, want an *Error at step %q", err, tc.step)
			}
			if ok || !reflect.DeepEqual(rel, Release{}) {
				t.Errorf("decide = %+v, %v alongside the error, want no release", rel, ok)
			}
		})
	}
}

func TestDirtyTreeErrorMatchesErrDirty(t *testing.T) {
	g := tagged()
	g.SetClean(false)
	_, err := Prepare(deps(workspaceFiles(), g, &fake{}, &writes{}), Options{})
	if !errors.Is(err, ErrDirty) {
		t.Errorf("error %v is not ErrDirty", err)
	}
}
