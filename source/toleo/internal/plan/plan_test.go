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
	"github.com/pedromvgomes/toleo/internal/version"
	"github.com/pedromvgomes/toleo/internal/workspace"
)

// mod describes one workspace module of a fixture. requires and bumpOn name module
// directories; bumpOnAll sets bump_on: all. stable is the last stable version of a module
// whose version is a pre-release, and released names the commits that pre-release holds.
type mod struct {
	dir       string
	version   string
	stable    string
	released  []string
	requires  []string
	bumpOn    []string
	bumpOnAll bool
	initial   string
	taken     []string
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
		hm := history.Module{Dir: m.dir, Version: m.version, StableVersion: m.version, Taken: m.taken}
		if version.Channel(m.version) == version.Beta {
			hm.StableVersion = m.stable
		}
		for _, c := range f.commits {
			if slices.ContainsFunc(c.files, func(file string) bool {
				return m.dir == "." || strings.HasPrefix(file, m.dir+"/")
			}) {
				gc := git.Commit{SHA: c.sha, Subject: c.subject, Files: c.files}
				hm.SinceStable = append(hm.SinceStable, gc)
				if !slices.Contains(m.released, c.sha) {
					hm.Commits = append(hm.Commits, gc)
				}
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
			cs := []git.Commit{{SHA: "c1", Subject: c.subject, Files: []string{"libs/a/x.go"}}}
			hist := history.History{Head: "head", Modules: []history.Module{{
				Dir: "libs/a", Version: c.current, StableVersion: c.current, Commits: cs, SinceStable: cs,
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
			if got := Owner(tt.file, tt.owners); got != tt.want {
				t.Errorf("Owner(%q, %v) = %q, want %q", tt.file, tt.owners, got, tt.want)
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
	cs := []git.Commit{{SHA: "c1", Subject: "feat!: break", Files: []string{"s/x.txt"}}}
	hist := history.History{Head: "head", Modules: []history.Module{{
		Dir: "s", Version: "v2.1.0", StableVersion: "v2.1.0", Commits: cs, SinceStable: cs,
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
	p := ComputeForced(ws, cfg, hist, version.Stable, []string{"libs/a", "libs/e", "libs/f", "libs/missing"})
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

func TestComputeForcedVersionsBetasAndPromotions(t *testing.T) {
	const a = "libs/a"
	feat := commit{"feat", "feat: add", []string{"libs/a/x.go"}}
	fix := commit{"fix", "fix: repair", []string{"libs/a/x.go"}}
	breaking := commit{"breaking", "feat!: break", []string{"libs/a/x.go"}}
	foreign := commit{"foreign", "feat!: other", []string{"libs/a/sub/x.go"}}
	cases := []struct {
		name string
		mod  mod
		// commits are those since the last stable version, newest first.
		commits      []commit
		forced       bool
		target       string
		stable, beta string
	}{
		{"a feat after a stable version", mod{version: "v1.1.0"}, []commit{feat}, false, "v1.2.0", "v1.2.0", "v1.2.0-beta.1"},
		{"a stable module with nothing new", mod{version: "v1.1.0"}, nil, false, "v1.1.1", "", ""},
		{"a beta with nothing new", mod{version: "v1.2.0-beta.1", stable: "v1.1.0", released: []string{"feat"}}, []commit{feat}, false, "v1.2.0", "v1.2.0", ""},
		{"a fix after a beta", mod{version: "v1.2.0-beta.1", stable: "v1.1.0", released: []string{"feat"}}, []commit{fix, feat}, false, "v1.2.0", "v1.2.0", "v1.2.0-beta.2"},
		{"a feat after a beta of a fix", mod{version: "v1.1.1-beta.1", stable: "v1.1.0", released: []string{"fix"}}, []commit{feat, fix}, false, "v1.2.0", "v1.2.0", "v1.2.0-beta.1"},
		{"a breaking change after a beta", mod{version: "v1.2.0-beta.2", stable: "v1.1.0", released: []string{"fix", "feat"}}, []commit{breaking, fix, feat}, false, "v2.0.0", "v2.0.0", "v2.0.0-beta.1"},
		{"a breaking change after a beta of 0.x", mod{version: "v0.3.1-beta.1", stable: "v0.3.0", released: []string{"fix"}}, []commit{breaking, fix}, false, "v0.4.0", "v0.4.0", "v0.4.0-beta.1"},
		{"a module never released", mod{}, []commit{feat}, false, "v0.1.0", "v0.1.0", "v0.1.0-beta.1"},
		{"a module never released with nothing new", mod{}, nil, false, "v0.1.0", "", ""},
		{"a module whose only release is a beta", mod{version: "v0.1.0-beta.1", released: []string{"feat"}}, []commit{feat}, false, "v0.1.0", "v0.1.0", ""},
		{"a breaking change after the only beta", mod{version: "v0.1.0-beta.1", released: []string{"feat"}}, []commit{breaking, feat}, false, "v0.1.0", "v0.1.0", "v0.1.0-beta.2"},
		{"a configured initial version", mod{initial: "v1.0.0"}, []commit{feat}, false, "v1.0.0", "v1.0.0", "v1.0.0-beta.1"},
		{"a beta of a configured initial version", mod{version: "v1.0.0-beta.1", initial: "v1.0.0", released: []string{"feat"}}, []commit{fix, feat}, false, "v1.0.0", "v1.0.0", "v1.0.0-beta.2"},
		{"an only beta above the initial version", mod{version: "v0.5.0-beta.1", released: []string{"feat"}}, []commit{fix, feat}, false, "v0.5.0", "v0.5.0", "v0.5.0-beta.2"},
		{"a pre-release initial version", mod{initial: "v0.1.0-rc.1"}, []commit{feat}, false, "v0.1.0-rc.1", "v0.1.0-rc.1", "v0.1.0-rc.1"},
		{"a beta below a pre-release initial version", mod{version: "v0.1.0-beta.1", initial: "v0.2.0-rc.1"}, []commit{feat}, false, "v0.2.0", "v0.2.0", "v0.2.0-beta.1"},
		{"a beta with no commits since the stable version", mod{version: "v1.0.1-beta.1", stable: "v1.0.0"}, nil, false, "v1.0.1", "v1.0.1", ""},
		{"a beta whose version was typed above the computed target", mod{version: "v2.0.0-beta.1", stable: "v1.1.0", released: []string{"fix"}}, []commit{feat, fix}, false, "v2.0.0", "v2.0.0", "v2.0.0-beta.2"},
		{"a 0.x module on a typed beta of v1", mod{version: "v1.0.0-beta.1", stable: "v0.9.0"}, []commit{breaking}, false, "v1.0.0", "v1.0.0", "v1.0.0-beta.2"},
		{"a release candidate with nothing new", mod{version: "v1.3.0-rc.1", stable: "v1.2.0", released: []string{"feat"}}, []commit{feat}, false, "v1.3.0", "v1.3.0", ""},
		{"a feat after a release candidate", mod{version: "v1.3.0-rc.1", stable: "v1.2.0", released: []string{"fix"}}, []commit{feat, fix}, false, "v1.3.0", "v1.3.0", "v1.3.0-rc.2"},
		{"a beta tagged outside the history", mod{version: "v1.1.0", taken: []string{"v1.1.0", "v1.2.0-beta.1"}}, []commit{feat}, false, "v1.2.0", "v1.2.0", "v1.2.0-beta.2"},
		{"a taken stable version", mod{version: "v1.1.0", taken: []string{"v1.1.0", "v2.0.0"}}, []commit{breaking}, false, "v2.0.0", "v2.0.0", "v2.0.0-beta.1"},
		{"a taken pre-release initial version", mod{initial: "v0.1.0-rc.1", taken: []string{"v0.1.0-rc.1"}}, []commit{feat}, false, "v0.1.0-rc.1", "v0.1.0-rc.2", "v0.1.0-rc.2"},
		{"a forced stable module", mod{version: "v1.1.0"}, nil, true, "v1.1.1", "v1.1.1", "v1.1.1-beta.1"},
		{"a forced beta", mod{version: "v1.2.0-beta.1", stable: "v1.1.0", released: []string{"feat"}}, []commit{feat}, true, "v1.2.0", "v1.2.0", "v1.2.0-beta.2"},
		{"a commit of a nested module", mod{version: "v1.2.0-beta.1", stable: "v1.1.0", released: []string{"feat"}}, []commit{foreign, feat}, false, "v1.2.0", "v1.2.0", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			c.mod.dir = a
			ws, cfg, hist := build(t, fixture{mods: []mod{c.mod, {dir: "libs/a/sub", version: "v1.0.0"}}, commits: c.commits})
			var forced []string
			if c.forced {
				forced = []string{a}
			}
			for channel, want := range map[string]string{version.Stable: c.stable, version.Beta: c.beta} {
				m := ComputeForced(ws, cfg, hist, channel, forced).Modules[0]
				if m.Next != want || m.Target != c.target || (m.Bump == version.None) != (want == "") {
					t.Errorf("%s: Next = %q, Target = %q, Bump = %v, want %q and %q", channel, m.Next, m.Target, m.Bump, want, c.target)
				}
				if promotes := channel == version.Stable && strings.Contains(c.mod.version, "-"); m.Promotes != promotes {
					t.Errorf("%s: Promotes = %v, want %v", channel, m.Promotes, promotes)
				}
			}
		})
	}
}

func TestComputeGivesNoBetaOfAnInvalidVersion(t *testing.T) {
	ws, cfg, hist := build(t, fixture{mods: []mod{{dir: "libs/a", version: "bad"}}, commits: []commit{{"c1", "feat: a", []string{"libs/a/x.go"}}}})
	if m := ComputeForced(ws, cfg, hist, version.Beta, nil).Modules[0]; m.Target != "" || m.Next != "" {
		t.Errorf("Target = %q, Next = %q, want neither", m.Target, m.Next)
	}
}

func TestComputeCarriesTheTakenVersions(t *testing.T) {
	taken := []string{"v1.0.0", "v2.0.0"}
	ws, cfg, hist := build(t, fixture{mods: []mod{{dir: "libs/a", version: "v1.0.0", taken: taken}}})
	if got := Compute(ws, cfg, hist).Modules[0].Taken; !slices.Equal(got, taken) {
		t.Errorf("Taken = %v, want %v", got, taken)
	}
}

func TestComputeSplitsTheCommitsOfAModuleOnABeta(t *testing.T) {
	ws, cfg, hist := build(t, fixture{
		mods: []mod{{dir: "libs/a", version: "v1.2.0-beta.1", stable: "v1.1.0", released: []string{"c1"}}, {dir: "libs/a/sub", version: "v1.0.0"}},
		commits: []commit{
			{"c3", "feat!: sub", []string{"libs/a/sub/x.go"}},
			{"c2", "fix: a", []string{"libs/a/x.go"}},
			{"c1", "feat: a", []string{"libs/a/x.go"}},
		},
	})
	m := Compute(ws, cfg, hist).Modules[0]
	shas := func(cs []git.Commit) (out []string) {
		for _, c := range cs {
			out = append(out, c.SHA)
		}
		return out
	}
	if got := shas(m.Commits); !slices.Equal(got, []string{"c2"}) {
		t.Errorf("Commits = %v, want c2", got)
	}
	if got := shas(m.SinceStable); !slices.Equal(got, []string{"c2", "c1"}) {
		t.Errorf("SinceStable = %v, want c2 and c1", got)
	}
	if m.Stable != "v1.1.0" || m.Current != "v1.2.0-beta.1" || m.Bump != version.Minor {
		t.Errorf("Stable = %q, Current = %q, Bump = %v, want v1.1.0, v1.2.0-beta.1 and minor", m.Stable, m.Current, m.Bump)
	}
}

func TestComputeForcedCascadesBetasAndPromotions(t *testing.T) {
	chain := func(a, b, c mod) []mod {
		a.dir, b.dir, c.dir = "libs/a", "libs/b", "libs/c"
		b.requires, b.bumpOn = []string{"libs/a"}, []string{"libs/a"}
		c.requires, c.bumpOn = []string{"libs/b"}, []string{"libs/b"}
		return []mod{a, b, c}
	}
	feat := []commit{{"feat", "feat: a", []string{"libs/a/x.go"}}}
	fixAndFeat := append([]commit{{"fix", "fix: a", []string{"libs/a/x.go"}}}, feat...)
	onBeta := mod{version: "v1.1.0-beta.1", stable: "v1.0.0", released: []string{"feat"}}
	cascaded := mod{version: "v1.0.1-beta.1", stable: "v1.0.0"}
	stable := mod{version: "v1.0.0"}
	cases := []struct {
		name    string
		mods    []mod
		commits []commit
		channel string
		next    []string
		cascade []bool
	}{
		{"a beta cascades betas", chain(stable, stable, stable), feat, version.Beta,
			[]string{"v1.1.0-beta.1", "v1.0.1-beta.1", "v1.0.1-beta.1"}, []bool{false, true, true}},
		{"the next beta cascades to betas made by a cascade", chain(onBeta, cascaded, cascaded), fixAndFeat, version.Beta,
			[]string{"v1.1.0-beta.2", "v1.0.1-beta.2", "v1.0.1-beta.2"}, []bool{false, true, true}},
		{"betas made by a cascade are promoted", chain(onBeta, cascaded, cascaded), feat, version.Stable,
			[]string{"v1.1.0", "v1.0.1", "v1.0.1"}, []bool{false, true, true}},
		{"a promotion cascades to stable modules", chain(onBeta, stable, stable), feat, version.Stable,
			[]string{"v1.1.0", "v1.0.1", "v1.0.1"}, []bool{false, true, true}},
		{"an unchanged beta cascades nothing in the beta channel", chain(onBeta, stable, stable), feat, version.Beta,
			[]string{"", "", ""}, []bool{false, false, false}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ws, cfg, hist := build(t, fixture{mods: c.mods, commits: c.commits})
			for i, m := range ComputeForced(ws, cfg, hist, c.channel, nil).Modules {
				if m.Next != c.next[i] || m.Cascade != c.cascade[i] {
					t.Errorf("%s: Next = %q, Cascade = %v, want %q and %v", m.Dir, m.Next, m.Cascade, c.next[i], c.cascade[i])
				}
			}
		})
	}
}

func TestComputeForcedMigratesWhenTheBetaEntersTheMajor(t *testing.T) {
	breaking := []git.Commit{{SHA: "c1", Subject: "feat!: break", Files: []string{"libs/a/x.go"}}}
	cases := []struct {
		name, path, current, channel, next string
		commits                            []git.Commit
		want                               *MajorMigration
	}{
		{"the first beta of v2", "example.com/r/libs/a", "v1.2.0-beta.2", version.Beta, "v2.0.0-beta.1", breaking, &MajorMigration{From: 1, To: 2}},
		{"the next beta of v2", "example.com/r/libs/a/v2", "v2.0.0-beta.1", version.Beta, "v2.0.0-beta.2", breaking, nil},
		{"the promotion to v2", "example.com/r/libs/a/v2", "v2.0.0-beta.1", version.Stable, "v2.0.0", nil, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			cfg := config.Config{Modules: []config.Module{{Path: "libs/a"}}}
			ws, err := workspace.Load(fstest.MapFS{"libs/a/go.mod": {Data: []byte("module " + c.path + "\n\ngo 1.27.4\n")}}, cfg)
			if err != nil {
				t.Fatal(err)
			}
			hist := history.History{Modules: []history.Module{{
				Dir: "libs/a", Version: c.current, StableVersion: "v1.1.0", Commits: c.commits, SinceStable: breaking,
			}}}
			m := ComputeForced(*ws, cfg, hist, c.channel, nil).Modules[0]
			if m.Next != c.next || !reflect.DeepEqual(m.MajorMigration, c.want) {
				t.Errorf("Next = %q, MajorMigration = %+v, want %q and %+v", m.Next, m.MajorMigration, c.next, c.want)
			}
		})
	}
}
