package plan

import (
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/git"
	"github.com/pedromvgomes/toleo/internal/history"
	"github.com/pedromvgomes/toleo/internal/language/languagetest"
	"github.com/pedromvgomes/toleo/internal/planfile"
	"github.com/pedromvgomes/toleo/internal/version"
	"github.com/pedromvgomes/toleo/internal/workspace"
)

// mod describes one workspace module of a fixture. requires and bumpOn name module
// directories; bumpOnAll sets bump_on: all.
type mod struct {
	dir       string
	version   string
	requires  []string
	bumpOn    []string
	bumpOnAll bool
	initial   string
}

// commit is a fixture commit; history fixtures list them newest first.
type commit struct {
	sha     string
	subject string
	files   []string
}

type fixture struct {
	mods     []mod
	exclude  []string
	defaults string
	commits  []commit
}

func modulePath(dir string) string {
	if dir == "." {
		return "example.com/r"
	}
	return "example.com/r/" + dir
}

// build loads the fixture's workspace from go.mod files and gives every module the history
// git would: each commit touching a file under the module's directory, nested modules
// included.
func build(t *testing.T, f fixture) (workspace.Workspace, config.Config, history.History) {
	t.Helper()
	fsys := fstest.MapFS{}
	cfg := config.Config{Exclude: f.exclude, Defaults: config.Defaults{InitialVersion: f.defaults}}
	hist := history.History{Head: "head"}
	for _, m := range f.mods {
		var b strings.Builder
		b.WriteString("module " + modulePath(m.dir) + "\n\ngo 1.27.4\n")
		for _, r := range m.requires {
			b.WriteString("\nrequire " + modulePath(r) + " v1.0.0\n")
		}
		fsys[strings.TrimPrefix(m.dir+"/go.mod", "./")] = &fstest.MapFile{Data: []byte(b.String())}
		cfg.Modules = append(cfg.Modules, config.Module{
			Path:           m.dir,
			BumpOn:         config.BumpOn{All: m.bumpOnAll, Modules: m.bumpOn},
			InitialVersion: m.initial,
		})
		hm := history.Module{Dir: m.dir, Version: m.version}
		for _, c := range f.commits {
			if slices.ContainsFunc(c.files, func(file string) bool {
				return m.dir == "." || strings.HasPrefix(file, m.dir+"/")
			}) {
				hm.Commits = append(hm.Commits, git.Commit{SHA: c.sha, Subject: c.subject, Files: c.files})
			}
		}
		hist.Modules = append(hist.Modules, hm)
	}
	ws, err := workspace.Load(fsys, cfg)
	if err != nil {
		t.Fatal(err)
	}
	return *ws, cfg, hist
}

// summary is a Module with its commits reduced to their SHAs.
type summary struct {
	Dir        string
	Current    string
	Commits    []string
	Changed    bool
	AffectedBy []string
	Cascade    bool
	Bump       version.Bump
	Next       string
	Level      int
}

func summarise(p Plan) []summary {
	var out []summary
	for _, m := range p.Modules {
		s := summary{m.Dir, m.Current, nil, m.Changed, m.AffectedBy, m.Cascade, m.Bump, m.Next, m.Level}
		for _, c := range m.Commits {
			s.Commits = append(s.Commits, c.SHA)
		}
		out = append(out, s)
	}
	return out
}

func TestCompute(t *testing.T) {
	cases := []struct {
		name string
		fixture
		want []summary
	}{
		{
			name: "a commit touching two modules counts fully for each",
			fixture: fixture{
				mods: []mod{{dir: "libs/a", version: "v1.0.0"}, {dir: "services/b", version: "v0.2.0"}},
				commits: []commit{
					{"c1", "feat: span both", []string{"libs/a/x.go", "services/b/y.go"}},
				},
			},
			want: []summary{
				{Dir: "libs/a", Current: "v1.0.0", Commits: []string{"c1"}, Changed: true, Bump: version.Minor, Next: "v1.1.0"},
				{Dir: "services/b", Current: "v0.2.0", Commits: []string{"c1"}, Changed: true, Bump: version.Minor, Next: "v0.3.0"},
			},
		},
		{
			name: "a file in a nested module counts for the nested module only",
			fixture: fixture{
				mods: []mod{{dir: "libs/a", version: "v1.0.0"}, {dir: "libs/a/sub", version: "v1.0.0"}},
				commits: []commit{
					{"c2", "fix: sub", []string{"libs/a/sub/z.go"}},
					{"c1", "fix: a", []string{"libs/a/x.go"}},
				},
			},
			want: []summary{
				{Dir: "libs/a", Current: "v1.0.0", Commits: []string{"c1"}, Changed: true, Bump: version.Patch, Next: "v1.0.1"},
				{Dir: "libs/a/sub", Current: "v1.0.0", Commits: []string{"c2"}, Changed: true, Bump: version.Patch, Next: "v1.0.1"},
			},
		},
		{
			name: "the root module owns only the files no other directory claims",
			fixture: fixture{
				mods:    []mod{{dir: ".", version: "v1.0.0"}, {dir: "libs/a", version: "v1.0.0"}},
				exclude: []string{"examples/demo"},
				commits: []commit{
					{"c4", "docs: demo", []string{"examples/demo/main.go"}},
					{"c3", "fix: both", []string{"main.go", "libs/a/y.go"}},
					{"c2", "docs: readme", []string{"README.md"}},
					{"c1", "fix: a", []string{"libs/a/x.go"}},
				},
			},
			want: []summary{
				{Dir: ".", Current: "v1.0.0", Commits: []string{"c3", "c2"}, Changed: true, Bump: version.Patch, Next: "v1.0.1"},
				{Dir: "libs/a", Current: "v1.0.0", Commits: []string{"c3", "c1"}, Changed: true, Bump: version.Patch, Next: "v1.0.1"},
			},
		},
		{
			name: "an untagged module releases as its initial version",
			fixture: fixture{
				mods: []mod{
					{dir: "libs/a"},
					{dir: "libs/b", initial: "v1.0.0"},
					{dir: "libs/c"},
				},
				defaults: "v0.5.0",
				commits: []commit{
					{"c1", "feat!: everything", []string{"libs/a/x.go", "libs/b/x.go"}},
				},
			},
			want: []summary{
				{Dir: "libs/a", Commits: []string{"c1"}, Changed: true, Bump: version.Major, Next: "v0.5.0"},
				{Dir: "libs/b", Commits: []string{"c1"}, Changed: true, Bump: version.Major, Next: "v1.0.0"},
				{Dir: "libs/c"},
			},
		},
		{
			name: "an untagged module with no initial version anywhere releases as v0.1.0",
			fixture: fixture{
				mods:    []mod{{dir: "libs/a"}},
				commits: []commit{{"c1", "chore: tidy", []string{"libs/a/x.go"}}},
			},
			want: []summary{
				{Dir: "libs/a", Commits: []string{"c1"}, Changed: true, Bump: version.Patch, Next: version.DefaultInitial},
			},
		},
		{
			name: "a dependent without bump_on is affected but does not release",
			fixture: fixture{
				mods: []mod{
					{dir: "libs/a", version: "v1.0.0"},
					{dir: "services/b", version: "v1.0.0", requires: []string{"libs/a"}},
				},
				commits: []commit{{"c1", "feat: a", []string{"libs/a/x.go"}}},
			},
			want: []summary{
				{Dir: "libs/a", Current: "v1.0.0", Commits: []string{"c1"}, Changed: true, Bump: version.Minor, Next: "v1.1.0"},
				{Dir: "services/b", Current: "v1.0.0", AffectedBy: []string{"libs/a"}, Level: 1},
			},
		},
		{
			name: "a dependent whose bump_on names a changed dependency cascades a patch",
			fixture: fixture{
				mods: []mod{
					{dir: "libs/a", version: "v1.0.0"},
					{dir: "services/b", version: "v1.0.0", requires: []string{"libs/a"}, bumpOn: []string{"libs/a"}},
				},
				commits: []commit{{"c1", "feat: a", []string{"libs/a/x.go"}}},
			},
			want: []summary{
				{Dir: "libs/a", Current: "v1.0.0", Commits: []string{"c1"}, Changed: true, Bump: version.Minor, Next: "v1.1.0"},
				{Dir: "services/b", Current: "v1.0.0", AffectedBy: []string{"libs/a"}, Cascade: true, Bump: version.Patch, Next: "v1.0.1", Level: 1},
			},
		},
		{
			name: "a cascading module that changed keeps its own larger bump",
			fixture: fixture{
				mods: []mod{
					{dir: "libs/a", version: "v1.0.0"},
					{dir: "services/b", version: "v1.0.0", requires: []string{"libs/a"}, bumpOnAll: true},
				},
				commits: []commit{
					{"c2", "feat: b", []string{"services/b/x.go"}},
					{"c1", "fix: a", []string{"libs/a/x.go"}},
				},
			},
			want: []summary{
				{Dir: "libs/a", Current: "v1.0.0", Commits: []string{"c1"}, Changed: true, Bump: version.Patch, Next: "v1.0.1"},
				{Dir: "services/b", Current: "v1.0.0", Commits: []string{"c2"}, Changed: true, AffectedBy: []string{"libs/a"}, Cascade: true, Bump: version.Minor, Next: "v1.1.0", Level: 1},
			},
		},
		{
			name: "affected modules are reached transitively and cascades follow bump_on chains",
			fixture: fixture{
				mods: []mod{
					{dir: "libs/a", version: "v1.0.0"},
					{dir: "libs/b", version: "v1.0.0", requires: []string{"libs/a"}},
					{dir: "libs/c", version: "v1.0.0", requires: []string{"libs/b"}},
					{dir: "svc/d", version: "v0.3.0", requires: []string{"libs/c"}, bumpOn: []string{"libs/c"}},
					{dir: "svc/e", version: "v0.3.0", requires: []string{"svc/d"}, bumpOnAll: true},
				},
				commits: []commit{
					{"c2", "fix: c", []string{"libs/c/x.go"}},
					{"c1", "fix: a", []string{"libs/a/x.go"}},
				},
			},
			want: []summary{
				{Dir: "libs/a", Current: "v1.0.0", Commits: []string{"c1"}, Changed: true, Bump: version.Patch, Next: "v1.0.1"},
				{Dir: "libs/b", Current: "v1.0.0", AffectedBy: []string{"libs/a"}, Level: 1},
				{Dir: "libs/c", Current: "v1.0.0", Commits: []string{"c2"}, Changed: true, AffectedBy: []string{"libs/a"}, Bump: version.Patch, Next: "v1.0.1", Level: 2},
				{Dir: "svc/d", Current: "v0.3.0", AffectedBy: []string{"libs/a", "libs/c"}, Cascade: true, Bump: version.Patch, Next: "v0.3.1", Level: 3},
				{Dir: "svc/e", Current: "v0.3.0", AffectedBy: []string{"libs/a", "libs/c"}, Cascade: true, Bump: version.Patch, Next: "v0.3.1", Level: 4},
			},
		},
		{
			name: "a dependency cycle leaves every module without a level",
			fixture: fixture{
				mods: []mod{
					{dir: "libs/a", version: "v1.0.0", requires: []string{"libs/b"}},
					{dir: "libs/b", version: "v1.0.0", requires: []string{"libs/a"}},
				},
				commits: []commit{{"c1", "fix: a", []string{"libs/a/x.go"}}},
			},
			want: []summary{
				{Dir: "libs/a", Current: "v1.0.0", Commits: []string{"c1"}, Changed: true, Bump: version.Patch, Next: "v1.0.1", Level: -1},
				{Dir: "libs/b", Current: "v1.0.0", AffectedBy: []string{"libs/a"}, Level: -1},
			},
		},
		{
			name: "a current version that is not semver yields no next version",
			fixture: fixture{
				mods:    []mod{{dir: "libs/a", version: "garbage"}},
				commits: []commit{{"c1", "fix: a", []string{"libs/a/x.go"}}},
			},
			want: []summary{
				{Dir: "libs/a", Current: "garbage", Commits: []string{"c1"}, Changed: true, Bump: version.Patch},
			},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ws, cfg, hist := build(t, c.fixture)
			p := Compute(ws, cfg, hist)
			if p.Head != "head" {
				t.Errorf("Head = %q, want head", p.Head)
			}
			if got := summarise(p); !reflect.DeepEqual(got, c.want) {
				t.Errorf("plan =\n%+v\nwant\n%+v", got, c.want)
			}
		})
	}
}

func TestComputeFlagsMajorMigration(t *testing.T) {
	cases := []struct {
		name    string
		path    string
		current string
		initial string
		subject string
		want    *MajorMigration
	}{
		{"v1 module with a breaking change migrates to v2", "example.com/r/libs/a", "v1.4.0", "", "feat!: break", &MajorMigration{From: 1, To: 2}},
		{"v1 module without a breaking change does not migrate", "example.com/r/libs/a", "v1.4.0", "", "feat: add", nil},
		{"v0 module breaking within v0 does not migrate", "example.com/r/libs/a", "v0.4.0", "", "feat!: break", nil},
		{"v2 module bumping within v2 does not migrate", "example.com/r/libs/a/v2", "v2.1.0", "", "fix: repair", nil},
		{"v2 module with a breaking change migrates to v3", "example.com/r/libs/a/v2", "v2.1.0", "", "feat!: break", &MajorMigration{From: 2, To: 3}},
		{"v2 module without a tag releasing its v2 initial version does not migrate", "example.com/r/libs/a/v2", "", "v2.0.0", "feat: add", nil},
		{"v1 module without a tag and a v2 initial version migrates", "example.com/r/libs/a", "", "v2.0.0", "feat: add", &MajorMigration{From: 1, To: 2}},
		{"an untagged module releasing v0 does not migrate", "example.com/r/libs/a", "", "", "feat: add", nil},
		{"a module that does not release does not migrate", "example.com/r/libs/a", "v1.4.0", "", "docs: note", nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			fsys := fstest.MapFS{"libs/a/go.mod": {Data: []byte("module " + c.path + "\n\ngo 1.27.4\n")}}
			cfg := config.Config{Modules: []config.Module{{Path: "libs/a", InitialVersion: c.initial}}}
			ws, err := workspace.Load(fsys, cfg)
			if err != nil {
				t.Fatal(err)
			}
			hist := history.History{Head: "head", Modules: []history.Module{{
				Dir: "libs/a", Version: c.current,
				Commits: []git.Commit{{SHA: "c1", Subject: c.subject, Files: []string{"libs/a/x.go"}}},
			}}}
			got := Compute(*ws, cfg, hist).Modules[0].MajorMigration
			if !reflect.DeepEqual(got, c.want) {
				t.Errorf("MajorMigration = %+v, want %+v", got, c.want)
			}
		})
	}
}

func TestComputeModuleWithoutHistory(t *testing.T) {
	ws, cfg, _ := build(t, fixture{mods: []mod{{dir: "libs/a"}}})
	got := summarise(Compute(ws, cfg, history.History{}))
	want := []summary{{Dir: "libs/a"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("plan = %+v, want %+v", got, want)
	}
}

func TestComputeKeepsCommitFields(t *testing.T) {
	ws, cfg, hist := build(t, fixture{
		mods:    []mod{{dir: "libs/a", version: "v1.0.0"}},
		commits: []commit{{"c1", "fix: a", []string{"libs/a/x.go", "README.md"}}},
	})
	hist.Modules[0].Commits[0].Body = "body"
	got := Compute(ws, cfg, hist).Modules[0].Commits
	want := []git.Commit{{SHA: "c1", Subject: "fix: a", Body: "body", Files: []string{"libs/a/x.go", "README.md"}}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Commits = %+v, want %+v", got, want)
	}
}

func TestOwner(t *testing.T) {
	tests := []struct {
		name   string
		file   string
		owners []string
		want   string
	}{
		{"no owner contains the file", "README.md", []string{"libs/a", "libs/b"}, ""},
		{"the root owns a file no other directory claims", "README.md", []string{".", "a"}, "."},
		{"a one-letter directory outranks the root", "a/x.go", []string{".", "a"}, "a"},
		{"the innermost directory wins", "libs/a/sub/x.go", []string{".", "libs/a", "libs/a/sub"}, "libs/a/sub"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := owner(tt.file, tt.owners); got != tt.want {
				t.Errorf("owner(%q, %v) = %q, want %q", tt.file, tt.owners, got, tt.want)
			}
		})
	}
}

func TestComputeListsAffectedByInDirOrder(t *testing.T) {
	f := fixture{
		mods: []mod{
			{dir: "svc/d", version: "v1.0.0", requires: []string{"libs/z", "libs/a", "libs/m"}},
			{dir: "libs/z", version: "v1.0.0"},
			{dir: "libs/m", version: "v1.0.0"},
			{dir: "libs/a", version: "v1.0.0"},
		},
		commits: []commit{{"c1", "fix: z", []string{"libs/z/x.go"}}, {"c2", "fix: m", []string{"libs/m/x.go"}}, {"c3", "fix: a", []string{"libs/a/x.go"}}},
	}
	ws, cfg, hist := build(t, f)
	for _, m := range Compute(ws, cfg, hist).Modules {
		if m.Dir == "svc/d" {
			if want := []string{"libs/a", "libs/m", "libs/z"}; !slices.Equal(m.AffectedBy, want) {
				t.Errorf("AffectedBy = %v, want %v", m.AffectedBy, want)
			}
			return
		}
	}
	t.Fatal("svc/d missing from the plan")
}

func TestComputeIsDeterministic(t *testing.T) {
	f := fixture{
		mods: []mod{
			{dir: "svc/e", version: "v0.3.0", requires: []string{"libs/c", "libs/a"}, bumpOnAll: true},
			{dir: "libs/c", version: "v1.0.0", requires: []string{"libs/b", "libs/a"}},
			{dir: ".", version: "v1.0.0"},
			{dir: "libs/a", version: "v1.0.0"},
			{dir: "libs/b", requires: []string{"libs/a"}, bumpOn: []string{"libs/a"}},
		},
		commits: []commit{
			{"c3", "feat: e", []string{"svc/e/x.go", "go.sum"}},
			{"c2", "fix: c", []string{"libs/c/x.go"}},
			{"c1", "fix: a", []string{"libs/a/x.go"}},
		},
	}
	ws, cfg, hist := build(t, f)
	first := Compute(ws, cfg, hist)

	slices.Reverse(f.mods)
	rws, rcfg, rhist := build(t, f)
	slices.Reverse(rhist.Modules)
	for range 5 {
		if got := Compute(rws, rcfg, rhist); !reflect.DeepEqual(got, first) {
			t.Fatalf("plan from reordered inputs =\n%+v\nwant\n%+v", got, first)
		}
	}

	var dirs []string
	for _, m := range first.Modules {
		dirs = append(dirs, m.Dir)
		if !slices.IsSorted(m.AffectedBy) {
			t.Errorf("%s AffectedBy %v is not sorted", m.Dir, m.AffectedBy)
		}
	}
	if !slices.IsSorted(dirs) {
		t.Errorf("modules %v are not sorted by Dir", dirs)
	}
}

func TestComputeNeverMigratesAModuleWhoseNamePinsNoMajor(t *testing.T) {
	languagetest.Use(t, languagetest.Stub{})
	cfg := config.Config{Modules: []config.Module{{Path: "s", InitialVersion: "v2.0.0", Language: languagetest.StubName}}}
	ws, err := workspace.Load(fstest.MapFS{}, cfg)
	if err != nil {
		t.Fatal(err)
	}
	hist := history.History{Head: "head", Modules: []history.Module{{
		Dir: "s", Version: "v2.1.0",
		Commits: []git.Commit{{SHA: "c1", Subject: "feat!: break", Files: []string{"s/x.txt"}}},
	}}}
	got := Compute(*ws, cfg, hist).Modules[0]
	if got.Next != "v3.0.0" || got.MajorMigration != nil {
		t.Errorf("Next = %q, MajorMigration = %+v, want v3.0.0 and none", got.Next, got.MajorMigration)
	}
}

func TestComputeForcedReleasesAnUnchangedModuleAndCascadesFromIt(t *testing.T) {
	ws, cfg, hist := build(t, fixture{
		mods: []mod{
			{dir: "libs/a", version: "v1.2.3"},
			{dir: "libs/b", version: "v0.1.0", requires: []string{"libs/a"}, bumpOn: []string{"libs/a"}},
			{dir: "libs/c", version: "v0.1.0", requires: []string{"libs/b"}, bumpOn: []string{"libs/b"}},
			{dir: "libs/d", version: "v0.1.0", requires: []string{"libs/a"}},
			{dir: "libs/e", initial: "v0.3.0"},
			{dir: "libs/f", version: "v1.0.0"},
		},
		commits: []commit{{"c1", "feat: new", []string{"libs/f/x.go"}}},
	})
	p := ComputeForced(ws, cfg, hist, []string{"libs/a", "libs/e", "libs/f", "libs/missing"})
	type got struct {
		Forced, Cascade, Changed bool
		Bump                     version.Bump
		Next                     string
	}
	want := map[string]got{
		"libs/a": {Forced: true, Bump: version.Patch, Next: "v1.2.4"},
		"libs/b": {Cascade: true, Bump: version.Patch, Next: "v0.1.1"},
		"libs/c": {Cascade: true, Bump: version.Patch, Next: "v0.1.1"},
		"libs/d": {Bump: version.None},
		"libs/e": {Forced: true, Bump: version.Patch, Next: "v0.3.0"},
		"libs/f": {Forced: true, Changed: true, Bump: version.Minor, Next: "v1.1.0"},
	}
	seen := map[string]bool{}
	for _, m := range p.Modules {
		w, ok := want[m.Dir]
		if g := (got{m.Forced, m.Cascade, m.Changed, m.Bump, m.Next}); !ok || seen[m.Dir] || g != w {
			t.Errorf("%s = %+v, want %+v (expected %v, repeated %v)", m.Dir, g, w, ok, seen[m.Dir])
		}
		seen[m.Dir] = true
	}
	if len(seen) != len(want) {
		t.Errorf("%d modules, want %d", len(seen), len(want))
	}
}

func TestComputeForcesNothingByDefault(t *testing.T) {
	ws, cfg, hist := build(t, fixture{mods: []mod{{dir: "libs/a", version: "v1.0.0"}}})
	if m := Compute(ws, cfg, hist).Modules[0]; m.Forced || m.Bump != version.None {
		t.Errorf("module = %+v, want unforced and not releasing", m)
	}
}

// The root is a Go module, pkg a TypeScript module and pkg/example a package that is no module.
func TestComputeLeavesOutWhatAReleaseWritesOutsideItsModulesInTheCommitOfThePlan(t *testing.T) {
	ws := workspace.Workspace{Modules: []*workspace.Module{
		{Dir: ".", Config: config.Module{Path: ".", Language: config.LanguageGo}},
		{Dir: "pkg", Config: config.Module{Path: "pkg", Language: config.LanguageTypeScript}},
	}}
	changed := func(files ...string) []string {
		commits := []git.Commit{{SHA: "c1", Subject: "chore: change", Files: files}}
		hist := history.History{Modules: []history.Module{{Dir: ".", Commits: commits}, {Dir: "pkg", Commits: commits}}}
		var dirs []string
		for _, m := range Compute(ws, config.Config{}, hist).Modules {
			if m.Changed {
				dirs = append(dirs, m.Dir)
			}
		}
		return dirs
	}
	for _, tt := range []struct {
		file, owner string
		// written says a release writes the file outside its modules.
		written bool
	}{
		{"go.work", ".", true},
		{"package.json", ".", true},
		{"package-lock.json", ".", true},
		{"pnpm-lock.yaml", ".", true},
		{"web/yarn.lock", ".", true},
		{"pkg/example/package.json", "pkg", true},
		{"pkg/package.json", "pkg", false},
		{"pkg/index.ts", "pkg", false},
		{"main.go", ".", false},
		{"go.mod", ".", false},
		{"web/go.work", ".", false},
	} {
		t.Run(tt.file, func(t *testing.T) {
			if got := changed(tt.file); !slices.Equal(got, []string{tt.owner}) {
				t.Errorf("in an ordinary commit it changes %v, want %s", got, tt.owner)
			}
			var want []string
			if !tt.written {
				want = []string{tt.owner}
			}
			if got := changed(planfile.FileName, tt.file); !slices.Equal(got, want) {
				t.Errorf("in the commit of the plan it changes %v, want %v", got, want)
			}
		})
	}
}
