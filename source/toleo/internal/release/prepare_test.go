package release

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/git/gittest"
	"github.com/pedromvgomes/toleo/internal/language/languagetest"
	"github.com/pedromvgomes/toleo/internal/output"
	"github.com/pedromvgomes/toleo/internal/plan"
	"github.com/pedromvgomes/toleo/internal/planfile"
	"github.com/pedromvgomes/toleo/internal/prompt"
	"github.com/pedromvgomes/toleo/internal/workspace"
)

// The workspace: b and d require a, c requires a and b. b cascades from a, c from every
// dependency, d from nothing.
const toleoYAML = `version: 1
modules:
  - path: libs/a
    language: go
    tag_prefix: libs/a/
  - path: libs/b
    language: go
    tag_prefix: libs/b/
    bump_on: [libs/a]
  - path: libs/c
    language: go
    tag_prefix: libs/c/
    bump_on: all
  - path: libs/d
    language: go
    tag_prefix: libs/d/
`

func workspaceFiles() fstest.MapFS {
	return fstest.MapFS{
		".toleo.yaml":   {Data: []byte(toleoYAML)},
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
	confirmFn func(question string) (bool, error)

	asked    []string
	versions [][]string
	reasons  map[string][]string
}

func (f *fake) ConfirmVersion(module string, v prompt.Version, reasons []string) (string, error) {
	current, suggested := v.Current, v.Suggested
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

func (f *fake) Confirm(question string) (bool, error) {
	f.asked = append(f.asked, "confirm "+question)
	if f.confirmFn != nil {
		return f.confirmFn(question)
	}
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

func TestSkippedChangedModuleIsRecordedAndSoIsTheCascadeItWithdraws(t *testing.T) {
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
			want := []planfile.Skip{{Path: "libs/a", Reason: tc.want}, {Path: "libs/b", Reason: "its bump_on dependency does not release"}, {Path: "libs/c", Reason: "its bump_on dependency does not release"}}
			if !reflect.DeepEqual(res.Skipped, want) {
				t.Errorf("skipped %v, want %v: the plan covers the cascade the withdrawn release leaves", res.Skipped, want)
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
	if !reflect.DeepEqual(got, []string{"libs/a", "libs/b", "libs/c", "libs/d"}) {
		t.Errorf("skipped %q", got)
	}
	if res.Releases != nil || w.calls != nil {
		t.Errorf("released %v, wrote %d", res.Releases, len(w.calls))
	}
}

func TestDeselectedCascadeModuleWhoseDependencyReleasesIsRecordedAsSkipped(t *testing.T) {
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
	if want := []planfile.Skip{{Path: "libs/b", Reason: DefaultSkipReason}}; !reflect.DeepEqual(res.Skipped, want) {
		t.Errorf("skipped %v, want %v: the plan covers every module that releases at HEAD", res.Skipped, want)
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

func TestScriptedMigrationWithoutMigrateOrYesAbortsNamingTheFlag(t *testing.T) {
	g := gittest.NewFake()
	g.AddCommit("feat: start", "", "libs/a/go.mod", "libs/b/go.mod", "libs/c/go.mod", "libs/d/go.mod")
	a := prompt.ScriptedAnswers{Skip: []string{"libs/d"}, Bump: map[string]string{"libs/a": "v2.0.0"}}
	w := &writes{}

	res, err := Prepare(deps(workspaceFiles(), g, scripted(a), w), Options{})
	var e *Error
	if !errors.As(err, &e) || e.Step != StepPrompt {
		t.Fatalf("error %v, want an *Error at %q", err, StepPrompt)
	}
	want := `no answer for "migrate libs/a to /v2 and update 3 dependents?": pass --migrate libs/a or --yes`
	if err.Error() != want {
		t.Errorf("error %q, want %q", err, want)
	}
	if !reflect.DeepEqual(res, Result{}) || w.calls != nil {
		t.Errorf("result %+v, writes %v alongside the error", res, w.calls)
	}
}

func TestScriptedMigrateAcceptsTheMigrationOfAnUntaggedModule(t *testing.T) {
	g := gittest.NewFake()
	g.AddCommit("feat: start", "", "libs/a/go.mod", "libs/b/go.mod", "libs/c/go.mod", "libs/d/go.mod")
	a := prompt.ScriptedAnswers{Skip: []string{"libs/d"}, Migrate: []string{"libs/a"},
		Bump:  map[string]string{"libs/a": "v2.0.0", "libs/b": "minor", "libs/c": "minor", "libs/d": "patch"},
		Notes: map[string]string{"libs/a": "a.md", "libs/b": "b.md", "libs/c": "c.md", "libs/d": "d.md"}}

	res, err := Prepare(deps(workspaceFiles(), g, scripted(a), &writes{}), Options{})
	if err != nil {
		t.Fatal(err)
	}
	// d is deselected, yet requires a and so releases with it.
	if got := dirs(res.Releases); !reflect.DeepEqual(got, []string{
		"libs/a@v2.0.0/changed", "libs/b@v0.1.0/changed", "libs/d@v0.0.1/changed", "libs/c@v0.1.0/changed",
	}) {
		t.Errorf("releases %q", got)
	}
	if res.Skipped != nil {
		t.Errorf("skipped %v", res.Skipped)
	}
	if a := res.Releases[0]; a.Module != "example.com/a/v2" || a.MigratedFrom != "example.com/a" {
		t.Errorf("libs/a module %q migrated from %q", a.Module, a.MigratedFrom)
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
			fsys: edit(func(f fstest.MapFS) { delete(f, ".toleo.yaml") }),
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
				f[".toleo.yaml"] = &fstest.MapFile{Data: []byte(toleoYAML + "    bump_on: [libs/b]\n")}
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
			name: "migration declined",
			prompt: &fake{
				versionFn: func(string, string, string) (string, error) { return "v2.0.0", nil },
				confirmFn: func(string) (bool, error) { return false, nil },
			},
			step: StepMigrate,
			msg:  "version of libs/a: v2.0.0 enters major version 2, which changes the module path example.com/a, and the migration was declined",
		},
		{
			name: "migration unanswered",
			prompt: &fake{
				versionFn: func(string, string, string) (string, error) { return "v2.0.0", nil },
				confirmFn: func(string) (bool, error) { return false, boom },
			},
			step: StepPrompt, msg: "boom",
		},
		{
			name:   "migration cannot rewrite a Go file",
			fsys:   edit(func(f fstest.MapFS) { f["libs/b/b.go"] = &fstest.MapFile{Data: []byte("not go")} }),
			prompt: &fake{versionFn: func(string, string, string) (string, error) { return "v2.0.0", nil }},
			step:   StepMigrate, msg: "migrate libs/a to major version 2: module example.com/b: libs/b/b.go",
		},
		{
			name: "migrated path taken by another module",
			fsys: edit(func(f fstest.MapFS) {
				f[".toleo.yaml"] = &fstest.MapFile{Data: []byte(toleoYAML + "  - path: libs/a2\n    language: go\n    tag_prefix: libs/a2/\n")}
				f["libs/a2/go.mod"] = &fstest.MapFile{Data: []byte("module example.com/a/v2\n\ngo 1.22\n")}
			}),
			git: func() *gittest.Fake {
				g := withFeat()
				g.AddCommit("chore: add a2", "", "libs/a2/go.mod")
				return g
			},
			prompt: &fake{versionFn: func(string, string, string) (string, error) { return "v2.0.0", nil }},
			step:   StepMigrate, msg: "modules libs/a and libs/a2 both declare the module path example.com/a/v2",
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
		// confirmed is the version confirmVersion returns, empty when it is the step that fails.
		confirmed string
	}{
		{"version unanswered", &fake{versionFn: func(string, string, string) (string, error) { return "", boom }}, StepPrompt, ""},
		{"version not greater", &fake{versionFn: func(string, string, string) (string, error) { return "v0.0.9", nil }}, StepVersion, ""},
		{"migration declined", &fake{
			versionFn: func(string, string, string) (string, error) { return "v2.0.0", nil },
			confirmFn: func(string) (bool, error) { return false, nil },
		}, StepMigrate, "v2.0.0"},
		{"notes unanswered", &fake{notesFn: func(string, string, string) (string, error) { return "", boom }}, StepPrompt, "v0.2.0"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := newDecider(Deps{FS: fsys, Git: tagged(), Prompter: tc.p, Now: func() time.Time { return now }}, cfg, ws)
			pm := plan.Module{Dir: "libs/a", Current: "v0.1.0", Target: "v0.2.0", Next: "v0.2.0", Changed: true}
			if v, err := d.confirmVersion(pm, ws.Module(pm.Dir), "v0.2.0", nil); v != tc.confirmed || (err == nil) != (v != "") {
				t.Errorf("confirmVersion = %q, %v, want %q", v, err, tc.confirmed)
			}
			rel, ok, err := d.decide(pm, nil)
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

// migratingFiles is the workspace with Go files that import a, and b, through their packages.
func migratingFiles() fstest.MapFS {
	fsys := workspaceFiles()
	fsys["libs/a/a.go"] = &fstest.MapFile{Data: []byte("package a\n\nconst X = 1\n")}
	fsys["libs/b/b.go"] = &fstest.MapFile{Data: []byte("package b\n\nimport \"example.com/a\"\n\nconst Y = a.X\n")}
	fsys["libs/c/c.go"] = &fstest.MapFile{Data: []byte("package c\n\nimport (\n\t\"example.com/a\"\n\t\"example.com/b\"\n)\n\nconst Z = a.X + b.Y\n")}
	return fsys
}

func TestMajorMigrationMovesTheModuleAndReleasesEveryDependent(t *testing.T) {
	g := tagged()
	g.AddCommit("feat!: drop the old api", "", "libs/a/a.go")
	w := &writes{}
	// Only a is selected; b also enters v2, so c is rewritten by both migrations.
	p := &fake{
		selectFn: func([]string) ([]string, error) { return []string{"libs/a"}, nil },
		versionFn: func(module, _, suggested string) (string, error) {
			if module == "libs/a" || module == "libs/b" {
				return "v2.0.0", nil
			}
			return suggested, nil
		},
	}

	res, err := Prepare(deps(migratingFiles(), g, p, w), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if got := dirs(res.Releases); !reflect.DeepEqual(got, []string{
		"libs/a@v2.0.0/changed", "libs/b@v2.0.0/cascade", "libs/d@v0.1.1/cascade", "libs/c@v0.1.1/cascade",
	}) {
		t.Errorf("releases %q", got)
	}
	var modules []string
	for _, r := range res.Releases {
		modules = append(modules, r.Module+" from "+r.MigratedFrom)
	}
	if want := []string{"example.com/a/v2 from example.com/a", "example.com/b/v2 from example.com/b",
		"example.com/d from ", "example.com/c from "}; !reflect.DeepEqual(modules, want) {
		t.Errorf("modules %q, want %q", modules, want)
	}
	if f := res.File(); f.Releases[0].Module != "example.com/a/v2" {
		t.Errorf("plan file releases %+v", f.Releases)
	}

	for _, q := range []string{"confirm migrate libs/a to /v2 and update 3 dependents?", "confirm migrate libs/b to /v2 and update 1 dependents?"} {
		if !slices.Contains(p.asked, q) {
			t.Errorf("asked %q, want %q among them", p.asked, q)
		}
	}
	wantReasons := map[string][]string{
		"libs/d": {"requires example.com/a/v2, migrated from example.com/a to release as v2.0.0"},
		"libs/c": {"bump_on libs/a, releasing as v2.0.0", "bump_on libs/b, releasing as v2.0.0",
			"requires example.com/a/v2, migrated from example.com/a to release as v2.0.0",
			"requires example.com/b/v2, migrated from example.com/b to release as v2.0.0"},
	}
	for dir, want := range wantReasons {
		if got := p.reasons[dir]; !reflect.DeepEqual(got, want) {
			t.Errorf("%s reasons %q, want %q", dir, got, want)
		}
	}
	if got := res.Releases[3].Notes; !strings.Contains(got, "- Require example.com/a/v2 v2.0.0\n- Require example.com/b/v2 v2.0.0\n") {
		t.Errorf("libs/c notes %q", got)
	}

	if len(w.calls) != 1 {
		t.Fatalf("write called %d times", len(w.calls))
	}
	got := w.calls[0]
	if a, b := got.Workspace.Module("libs/a"), got.Workspace.Module("libs/b"); a.Name != "example.com/a/v2" || b.Name != "example.com/b/v2" {
		t.Errorf("workspace paths %s, %s", a.Name, b.Name)
	}
	files := map[string]string{}
	var order []string
	for _, c := range got.Migrations {
		order = append(order, c.File)
		files[c.File] = string(c.After)
		if want := string(migratingFiles()[c.File].Data); string(c.Before) != want {
			t.Errorf("%s before %q, want the working tree's %q", c.File, c.Before, want)
		}
	}
	if want := []string{"libs/a/go.mod", "libs/b/go.mod", "libs/b/b.go", "libs/c/go.mod", "libs/c/c.go", "libs/d/go.mod"}; !reflect.DeepEqual(order, want) {
		t.Errorf("migrated files %q, want %q", order, want)
	}
	for file, want := range map[string]string{
		"libs/a/go.mod": "module example.com/a/v2\n\ngo 1.22\n",
		"libs/b/go.mod": "module example.com/b/v2\n\ngo 1.22\n\nrequire example.com/a/v2 v2.0.0\n",
		"libs/b/b.go":   "package b\n\nimport \"example.com/a/v2\"\n\nconst Y = a.X\n",
		"libs/c/go.mod": "module example.com/c\n\ngo 1.22\n\nrequire (\n\texample.com/a/v2 v2.0.0\n\texample.com/b/v2 v2.0.0\n)\n",
		"libs/c/c.go":   "package c\n\nimport (\n\t\"example.com/a/v2\"\n\t\"example.com/b/v2\"\n)\n\nconst Z = a.X + b.Y\n",
		"libs/d/go.mod": "module example.com/d\n\ngo 1.22\n\nrequire example.com/a/v2 v2.0.0\n",
	} {
		if files[file] != want {
			t.Errorf("%s =\n%s\nwant\n%s", file, files[file], want)
		}
	}
}

func TestModuleWhosePathAlreadyCarriesTheNewMajorDoesNotMigrate(t *testing.T) {
	fsys := workspaceFiles()
	fsys["libs/d/go.mod"] = &fstest.MapFile{Data: []byte("module example.com/d/v2\n\ngo 1.22\n")}
	g := tagged()
	g.AddCommit("fix: repair d", "", "libs/d/d.go")
	p := &fake{versionFn: func(string, string, string) (string, error) { return "v2.0.0", nil }}
	w := &writes{}

	res, err := Prepare(deps(fsys, g, p, w), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if got := dirs(res.Releases); !reflect.DeepEqual(got, []string{"libs/d@v2.0.0/changed"}) || res.Releases[0].MigratedFrom != "" {
		t.Errorf("releases %q, %+v", got, res.Releases)
	}
	if slices.ContainsFunc(p.asked, func(q string) bool { return strings.HasPrefix(q, "confirm") }) || w.calls[0].Migrations != nil {
		t.Errorf("asked %q, migrations %v", p.asked, w.calls[0].Migrations)
	}
}

// migrationRepo returns a repository whose a is tagged v1.2.0, requires c and is imported by
// b, and whose a has a breaking change and c a fix since.
func migrationRepo(t *testing.T) *gittest.Repo {
	t.Helper()
	r := gittest.NewRepo(t)
	r.Write(".toleo.yaml", "version: 1\nmodules:\n  - path: libs/a\n    language: go\n    tag_prefix: libs/a/\n  - path: libs/b\n    language: go\n    tag_prefix: libs/b/\n"+
		"  - path: libs/c\n    language: go\n    tag_prefix: libs/c/\n")
	r.Write("libs/a/go.mod", "module example.com/a\n\ngo 1.22\n\nrequire example.com/c v0.1.0\n")
	r.Write("libs/c/go.mod", "module example.com/c\n\ngo 1.22\n")
	r.Write("libs/c/c.go", "package c\n")
	r.Write("libs/a/a.go", "package a\n\nconst X = 1\n")
	r.Write("libs/b/go.mod", "module example.com/b\n\ngo 1.22\n\nrequire example.com/a v1.2.0\n")
	r.Write("libs/b/go.sum", "example.com/a v1.2.0 h1:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa=\n"+
		"example.com/a v1.2.0/go.mod h1:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=\n")
	r.Write("libs/b/b.go", "package b\n\nimport \"example.com/a\"\n\nconst Y = a.X\n")
	r.Commit("chore: start", ".")
	r.Tag("libs/a/v1.2.0")
	r.Tag("libs/b/v1.0.0")
	r.Tag("libs/c/v0.1.0")
	r.Write("libs/a/a.go", "package a\n\nconst X = 2\n")
	r.Commit("feat!: change x", "libs/a")
	r.Write("libs/c/c.go", "package c\n\nconst Z = 1\n")
	r.Commit("fix: add z", "libs/c")
	return r
}

func TestMajorMigrationWritesTheMigratedModuleAndItsDependents(t *testing.T) {
	r := migrationRepo(t)
	w := NewWriter(r.Path(), r.Runner(), languagetest.SumTidyRunner, output.Real{})
	d := Deps{FS: os.DirFS(r.Path()), Git: r.Git(), Prompter: scripted(prompt.ScriptedAnswers{Yes: true}),
		Now: func() time.Time { return now }, Write: w.Write}

	res, err := Prepare(d, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if got := dirs(res.Releases); !reflect.DeepEqual(got, []string{"libs/c@v0.1.1/changed", "libs/a@v2.0.0/changed", "libs/b@v1.0.1/cascade"}) {
		t.Errorf("releases %q", got)
	}
	read := func(name string) string {
		data, err := os.ReadFile(filepath.Join(r.Path(), name))
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	for name, want := range map[string]string{
		"libs/a/go.mod": "module example.com/a/v2\n\ngo 1.22\n\nrequire example.com/c v0.1.1\n",
		"libs/b/go.mod": "module example.com/b\n\ngo 1.22\n\nrequire example.com/a/v2 v2.0.0\n",
		"libs/b/b.go":   "package b\n\nimport \"example.com/a/v2\"\n\nconst Y = a.X\n",
	} {
		if got := read(name); got != want {
			t.Errorf("%s =\n%s\nwant\n%s", name, got, want)
		}
	}
	if sum := read("libs/b/go.sum"); !strings.Contains(sum, "example.com/a/v2 v2.0.0 h1:") || !strings.Contains(sum, "example.com/a/v2 v2.0.0/go.mod h1:") {
		t.Errorf("libs/b/go.sum lacks the lines of example.com/a/v2 v2.0.0:\n%s", sum)
	}
	plan, err := planfile.Read(os.DirFS(r.Path()))
	if err != nil {
		t.Fatal(err)
	}
	if a := plan.Releases[1]; a.Module != "example.com/a/v2" || a.Version != "v2.0.0" || a.Tree == "" {
		t.Errorf("plan release of libs/a %+v", a)
	}
	var written []string
	for _, c := range w.Changes() {
		written = append(written, c.File)
	}
	// a's go.mod is migrated and then pinned to c's release: one change.
	if want := []string{"libs/c/CHANGELOG.md", "libs/a/CHANGELOG.md", "libs/b/CHANGELOG.md", "libs/a/go.mod", "libs/b/go.mod",
		"libs/b/b.go", "libs/a/go.sum", "libs/b/go.sum", planfile.FileName}; !reflect.DeepEqual(written, want) {
		t.Errorf("changes %q, want %q", written, want)
	}
	if body := PRBody(res); !strings.Contains(body, "> major migration: import path changed to `example.com/a/v2`.") {
		t.Errorf("PR body does not mark the migration:\n%s", body)
	}
}

func TestAModuleWhoseNamePinsNoMajorReleasesAnyMajorWithoutMigrating(t *testing.T) {
	languagetest.Use(t, languagetest.Stub{})
	fsys := fstest.MapFS{".toleo.yaml": {Data: []byte("version: 1\nmodules:\n  - path: s\n    language: stub\n")}}
	g := gittest.NewFake()
	g.AddCommit("feat: start", "", "s/s.txt")
	a := prompt.ScriptedAnswers{Yes: true, Bump: map[string]string{"s": "v2.0.0"}}

	res, err := Prepare(deps(fsys, g, scripted(a), &writes{}), Options{})
	if err != nil {
		t.Fatal(err)
	}
	if got := res.Releases[0]; got.Version != "v2.0.0" || got.MigratedFrom != "" {
		t.Errorf("release %+v, want v2.0.0 without a migration", got)
	}
}

func TestForcedModuleReleasesWithoutChangesAndCascadesAndReportsTheDependentsItLeaves(t *testing.T) {
	g := tagged()
	w := &writes{}
	p := &fake{}

	res, err := Prepare(deps(workspaceFiles(), g, p, w), Options{Force: []string{"libs/a"}})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := dirs(res.Releases), []string{"libs/a@v0.1.1/override", "libs/b@v0.1.1/cascade", "libs/c@v0.1.1/cascade"}; !reflect.DeepEqual(got, want) {
		t.Errorf("releases %q, want %q", got, want)
	}
	if want := "## v0.1.1 - 2026-12-02\n\n### Other changes\n\n- Forced release; no changes since v0.1.0\n"; res.Releases[0].Notes != want {
		t.Errorf("notes %q, want %q", res.Releases[0].Notes, want)
	}
	if want := []Dependent{{Dir: "libs/d", Requires: "libs/a", Version: "v0.1.0"}}; !reflect.DeepEqual(res.Unreleased, want) {
		t.Errorf("unreleased %+v, want %+v", res.Unreleased, want)
	}
	if want := []string{"forced with --force"}; !reflect.DeepEqual(p.reasons["libs/a"], want) {
		t.Errorf("reasons of libs/a %q, want %q", p.reasons["libs/a"], want)
	}
	if want := "select " + SelectTitle + ": libs/b,libs/c"; p.asked[0] != want {
		t.Errorf("first question %q, want %q: a forced module is not offered", p.asked[0], want)
	}
}

func TestForcedModuleThatOnlyForcedModulesReleaseIsNeverSelectedByThePrompter(t *testing.T) {
	g := tagged()
	p := &fake{}

	res, err := Prepare(deps(workspaceFiles(), g, p, &writes{}), Options{Force: []string{"libs/d"}})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := dirs(res.Releases), []string{"libs/d@v0.1.1/override"}; !reflect.DeepEqual(got, want) {
		t.Errorf("releases %q, want %q", got, want)
	}
	if res.Unreleased != nil {
		t.Errorf("unreleased %+v, want none: nothing requires libs/d", res.Unreleased)
	}
	for _, q := range p.asked {
		if strings.HasPrefix(q, "select") {
			t.Errorf("asked %q, want no selection", q)
		}
	}
}

func TestForcedModuleThatChangedOrCascadesKeepsItsNaturalReason(t *testing.T) {
	g := tagged()
	g.AddCommit("fix(a): repair", "", "libs/a/a.go")

	res, err := Prepare(deps(workspaceFiles(), g, &fake{}, &writes{}), Options{Force: []string{"libs/a", "libs/b"}})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := dirs(res.Releases), []string{"libs/a@v0.1.1/changed", "libs/b@v0.1.1/cascade", "libs/c@v0.1.1/cascade"}; !reflect.DeepEqual(got, want) {
		t.Errorf("releases %q, want %q", got, want)
	}
	if strings.Contains(res.Releases[0].Notes, "Forced release") {
		t.Errorf("notes %q mention a forced release of a module that changed", res.Releases[0].Notes)
	}
}

func TestForcedModuleTakesAScriptedBumpAndNeedsAnAnswerWithoutYes(t *testing.T) {
	g := tagged()
	opts := Options{Force: []string{"libs/d"}}

	_, err := Prepare(deps(workspaceFiles(), g, scripted(prompt.ScriptedAnswers{}), &writes{}), opts)
	var pe *Error
	if !errors.As(err, &pe) || pe.Step != StepPrompt {
		t.Errorf("err = %v, want a prompt error: --force answers no question", err)
	}

	res, err := Prepare(deps(workspaceFiles(), g, scripted(prompt.ScriptedAnswers{Yes: true, Bump: map[string]string{"libs/d": "minor"}}), &writes{}), opts)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := dirs(res.Releases), []string{"libs/d@v0.2.0/override"}; !reflect.DeepEqual(got, want) {
		t.Errorf("releases %q, want %q", got, want)
	}
}

func TestForcingAnUnknownModuleFailsBeforeAnythingIsAsked(t *testing.T) {
	p := &fake{}
	_, err := Prepare(deps(workspaceFiles(), tagged(), p, &writes{}), Options{Force: []string{"libs/missing"}})
	var pe *Error
	if !errors.As(err, &pe) || pe.Step != StepForce || !strings.Contains(err.Error(), "libs/missing") {
		t.Errorf("err = %v, want a force error naming libs/missing", err)
	}
	if p.asked != nil {
		t.Errorf("asked %q", p.asked)
	}
}

func TestUnreleasedDependentsAreOrderedByDependentThenByForcedModule(t *testing.T) {
	res, err := Prepare(deps(workspaceFiles(), tagged(), scripted(prompt.ScriptedAnswers{Yes: true, Skip: []string{"libs/c"}}), &writes{}),
		Options{Force: []string{"libs/b", "libs/a"}})
	if err != nil {
		t.Fatal(err)
	}
	want := []Dependent{
		{Dir: "libs/c", Requires: "libs/a", Version: "v0.1.0"},
		{Dir: "libs/c", Requires: "libs/b", Version: "v0.1.0"},
		{Dir: "libs/d", Requires: "libs/a", Version: "v0.1.0"},
	}
	if !reflect.DeepEqual(res.Unreleased, want) {
		t.Errorf("unreleased %+v, want %+v", res.Unreleased, want)
	}
}

func TestDeselectedDependentOfAForcedModuleIsRecordedAsSkipped(t *testing.T) {
	p := &fake{selectFn: func([]string) ([]string, error) { return []string{"libs/c"}, nil }}

	res, err := Prepare(deps(workspaceFiles(), tagged(), p, &writes{}), Options{Force: []string{"libs/a"}})
	if err != nil {
		t.Fatal(err)
	}
	if want := []planfile.Skip{{Path: "libs/b", Reason: DefaultSkipReason}}; !reflect.DeepEqual(res.Skipped, want) {
		t.Errorf("skipped %v, want %v", res.Skipped, want)
	}
}

func TestForcingAModuleTwiceReportsEachUnreleasedDependentOnce(t *testing.T) {
	res, err := Prepare(deps(workspaceFiles(), tagged(), &fake{}, &writes{}), Options{Force: []string{"libs/a", "libs/a"}})
	if err != nil {
		t.Fatal(err)
	}
	if want := []Dependent{{Dir: "libs/d", Requires: "libs/a", Version: "v0.1.0"}}; !reflect.DeepEqual(res.Unreleased, want) {
		t.Errorf("unreleased %+v, want %+v", res.Unreleased, want)
	}
}

func TestSkippingAModuleInAForcedChainRecordsTheCascadeBeyondIt(t *testing.T) {
	fsys := workspaceFiles()
	fsys[".toleo.yaml"] = &fstest.MapFile{Data: []byte(strings.Replace(toleoYAML, "bump_on: all", "bump_on: [libs/b]", 1))}
	res, err := Prepare(deps(fsys, tagged(), scripted(prompt.ScriptedAnswers{Yes: true, Skip: []string{"libs/b"}}), &writes{}),
		Options{Force: []string{"libs/a"}})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := dirs(res.Releases), []string{"libs/a@v0.1.1/override"}; !reflect.DeepEqual(got, want) {
		t.Errorf("releases %q, want %q", got, want)
	}
	var skipped []string
	for _, s := range res.Skipped {
		skipped = append(skipped, s.Path)
	}
	if want := []string{"libs/b", "libs/c"}; !reflect.DeepEqual(skipped, want) {
		t.Errorf("skipped %q, want %q: libs/c cascades from libs/b, which does not release", skipped, want)
	}
}

func TestForcingSeveralUnknownModulesNamesTheFirstInDirectoryOrder(t *testing.T) {
	_, err := Prepare(deps(workspaceFiles(), tagged(), &fake{}, &writes{}), Options{Force: []string{"libs/z", "libs/y"}})
	if err == nil || !strings.Contains(err.Error(), "--force libs/y:") {
		t.Errorf("err = %v, want it to name libs/y, the first in directory order", err)
	}
}
