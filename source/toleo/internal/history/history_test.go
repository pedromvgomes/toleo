package history

import (
	"bytes"
	"errors"
	"os"
	"path"
	"reflect"
	"slices"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/git"
	"github.com/pedromvgomes/toleo/internal/git/gittest"
	"github.com/pedromvgomes/toleo/internal/language/gomod"
	"github.com/pedromvgomes/toleo/internal/language/languagetest"
	"github.com/pedromvgomes/toleo/internal/planfile"
	"github.com/pedromvgomes/toleo/internal/workspace"
)

func module(dir, prefix, bootstrap string) *workspace.Module {
	return &workspace.Module{
		Dir:          dir,
		PinnedMajor:  1,
		ManifestPath: path.Join(dir, "go.mod"),
		Config:       config.Module{Path: dir, TagPrefix: prefix, BootstrapSHA: bootstrap},
	}
}

func shas(commits []git.Commit) []string {
	out := []string{}
	for _, c := range commits {
		out = append(out, c.SHA)
	}
	return out
}

// summary is a Module with each commit reduced to its SHA, so results compare at a glance.
type summary struct {
	Dir, TagPrefix, Version, Start string
	Latest                         git.Tag
	StartKind                      StartKind
	Commits                        []string
}

func summarise(h History) []summary {
	var out []summary
	for _, m := range h.Modules {
		out = append(out, summary{m.Dir, m.TagPrefix, m.Version, m.Start, m.Latest, m.StartKind, shas(m.Commits)})
	}
	return out
}

func TestCollectStartsEachModuleFromItsTagBootstrapOrGoMod(t *testing.T) {
	r := gittest.NewRepo(t)
	r.Write("go.mod", "module example.com/r\n")
	r.Write("README.md", "one\n")
	r.Write("services/c/go.mod", "module example.com/r/services/c\n")
	c1 := r.Commit("chore: init", ".")
	r.Write("libs/a/go.mod", "module example.com/r/libs/a\n")
	c2 := r.Commit("feat(a): add a", "libs/a")
	r.Tag("libs/a/v0.1.0")
	r.Write("libs/a/x.go", "package a\n")
	r.Write("libs/b/go.mod", "module example.com/r/libs/b\n")
	c3 := r.Commit("feat: add b and x", "libs")
	r.AnnotatedTag("libs/a/v1.0.0", "libs/a v1.0.0")
	r.Write("libs/a/y.go", "package a\n")
	c4 := r.Commit("fix(a): y", "libs/a")
	r.Tag("libs/a/v1")
	r.Tag("libs/a/vnext")
	r.Write("README.md", "two\n")
	r.Write("services/c/main.go", "package main\n")
	c5 := r.Commit("docs: readme and c", ".")
	r.Write("libs/b/z.go", "package b\n")
	c6 := r.Commit("feat(b): z", "libs/b")

	ws := workspace.Workspace{Modules: []*workspace.Module{
		module("services/c", "services/c/", c4),
		module("libs/b", "libs/b/", ""),
		module("libs/a", "libs/a/", ""),
		module(".", "", ""),
	}}
	h, err := Collect(r.Git(), ws, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if h.Head != "HEAD" {
		t.Errorf("Head = %q, want HEAD", h.Head)
	}
	want := []summary{
		{Dir: ".", StartKind: FromGoMod, Start: c1, Commits: []string{c6, c5, c4, c3, c2, c1}},
		{Dir: "libs/a", TagPrefix: "libs/a/", Version: "v1.0.0", Latest: git.Tag{Name: "libs/a/v1.0.0", Commit: c3},
			StartKind: FromTag, Start: c3, Commits: []string{c4}},
		{Dir: "libs/b", TagPrefix: "libs/b/", StartKind: FromGoMod, Start: c3, Commits: []string{c6, c3}},
		{Dir: "services/c", TagPrefix: "services/c/", StartKind: FromBootstrap, Start: c4, Commits: []string{c5}},
	}
	if got := summarise(h); !reflect.DeepEqual(got, want) {
		t.Errorf("Collect =\n%+v\nwant\n%+v", got, want)
	}

	// Files lists everything a commit touched, in every module.
	b := h.Modules[2]
	if got, want := b.Commits[1].Files, []string{"libs/a/x.go", "libs/b/go.mod"}; !reflect.DeepEqual(got, want) {
		t.Errorf("libs/b commit %s Files = %v, want %v", c3, got, want)
	}
	if got := b.Commits[1].Subject; got != "feat: add b and x" {
		t.Errorf("libs/b commit %s Subject = %q", c3, got)
	}
}

func TestCollectIncludesABootstrapCommitOnlyWhenItTouchesTheModule(t *testing.T) {
	r := gittest.NewRepo(t)
	r.Write("go.mod", "module example.com/r\n")
	c1 := r.Commit("chore: init", ".")
	r.Write("a/go.mod", "module example.com/r/a\n")
	r.Write("a/a.go", "package a\n")
	c2 := r.Commit("refactor: move a", "a")
	r.Write("README.md", "readme\n")
	c3 := r.Commit("docs: readme", ".")
	r.Write("a/b.go", "package a\n")
	c4 := r.Commit("feat(a): more", "a")

	tests := []struct {
		name, bootstrap string
		want            []string
	}{
		{"start touches the module", c2, []string{c4, c2}},
		{"start leaves the module alone", c3, []string{c4}},
		{"root start leaves the module alone", c1, []string{c4, c2}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ws := workspace.Workspace{Modules: []*workspace.Module{module("a", "a/", tt.bootstrap)}}
			h, err := Collect(r.Git(), ws, "HEAD")
			if err != nil {
				t.Fatal(err)
			}
			m := h.Modules[0]
			if m.StartKind != FromBootstrap || m.Start != tt.bootstrap {
				t.Errorf("start = %v %s, want bootstrap_sha %s", m.StartKind, m.Start, tt.bootstrap)
			}
			if got := shas(m.Commits); !reflect.DeepEqual(got, tt.want) {
				t.Errorf("Commits = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestCollectIncludesARootStartCommitThatTouchesTheModule(t *testing.T) {
	r := gittest.NewRepo(t)
	r.Write("a/go.mod", "module example.com/r/a\n")
	c1 := r.Commit("feat(a): add a", "a")
	r.Write("a/a.go", "package a\n")
	c2 := r.Commit("feat(a): more", "a")

	for _, bootstrap := range []string{"", c1} {
		ws := workspace.Workspace{Modules: []*workspace.Module{module("a", "a/", bootstrap)}}
		h, err := Collect(r.Git(), ws, "HEAD")
		if err != nil {
			t.Fatal(err)
		}
		m := h.Modules[0]
		if m.Start != c1 {
			t.Errorf("bootstrap %q: Start = %s, want the root commit %s", bootstrap, m.Start, c1)
		}
		if got, want := shas(m.Commits), []string{c2, c1}; !reflect.DeepEqual(got, want) {
			t.Errorf("bootstrap %q: Commits = %v, want %v", bootstrap, got, want)
		}
		if got, want := m.Commits[1].Files, []string{"a/go.mod"}; !reflect.DeepEqual(got, want) {
			t.Errorf("bootstrap %q: root commit Files = %v, want %v", bootstrap, got, want)
		}
	}
}

func TestStartOnlyExcludesEveryAncestor(t *testing.T) {
	r := gittest.NewRepo(t)
	r.Write("a/go.mod", "module example.com/r/a\n")
	r.Commit("feat(a): add a", "a")
	r.Write("a/a.go", "package a\n")
	c2 := r.Commit("feat(a): more", "a")
	r.Write("a/b.go", "package a\n")
	r.Commit("feat(a): b", "a")

	got, err := r.Git().Log("", startOnly(c2), []string{"a"})
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{c2}; !reflect.DeepEqual(shas(got), want) {
		t.Errorf("Log of %s = %v, want only %v", startOnly(c2), shas(got), want)
	}
}

func TestCollectOfUntaggedModulesOnAFake(t *testing.T) {
	f := gittest.NewFake()
	f.AddCommit("chore: init", "", "go.mod")
	c2 := f.AddCommit("feat(a): add a", "", "a/go.mod")
	c3 := f.AddCommit("docs: readme", "", "README.md")
	c4 := f.AddCommit("feat(a): more", "", "a/a.go")

	for _, tt := range []struct {
		bootstrap string
		want      summary
	}{
		{"", summary{Dir: "a", TagPrefix: "a/", StartKind: FromGoMod, Start: c2, Commits: []string{c4, c2}}},
		{c3, summary{Dir: "a", TagPrefix: "a/", StartKind: FromBootstrap, Start: c3, Commits: []string{c4}}},
	} {
		ws := workspace.Workspace{Modules: []*workspace.Module{module("a", "a/", tt.bootstrap)}}
		h, err := Collect(f, ws, "HEAD")
		if err != nil {
			t.Fatal(err)
		}
		if got := summarise(h); !reflect.DeepEqual(got, []summary{tt.want}) {
			t.Errorf("bootstrap %q: Collect =\n%+v\nwant\n%+v", tt.bootstrap, got, []summary{tt.want})
		}
	}
}

func TestCollectOfNoModulesIsEmpty(t *testing.T) {
	h, err := Collect(gittest.NewFake(), workspace.Workspace{}, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if len(h.Modules) != 0 {
		t.Errorf("Modules = %v, want none", h.Modules)
	}
}

func anyVersion(string) bool { return true }

func TestLatestOrdersBySemverAndSkipsNonCanonicalVersions(t *testing.T) {
	tags := func(names ...string) []git.Tag {
		var out []git.Tag
		for _, n := range names {
			out = append(out, git.Tag{Name: n, Commit: "sha-" + n})
		}
		return out
	}
	tests := []struct {
		name    string
		tags    []git.Tag
		prefix  string
		version string
	}{
		{"none", nil, "p/", ""},
		{"numeric not lexical", tags("p/v1.9.0", "p/v1.10.0", "p/v1.2.0"), "p/", "v1.10.0"},
		{"pre-release above its predecessor", tags("p/v1.0.0", "p/v1.1.0-rc.1"), "p/", "v1.1.0-rc.1"},
		{"release above its pre-release", tags("p/v1.1.0", "p/v1.1.0-rc.2"), "p/", "v1.1.0"},
		{"floating and partial skipped", tags("p/v1.0.0", "p/v2", "p/v1.5"), "p/", "v1.0.0"},
		{"build metadata skipped", tags("p/v1.0.0", "p/v3.0.0+meta"), "p/", "v1.0.0"},
		{"invalid only", tags("p/vnext", "p/v1.x.0"), "p/", ""},
		{"bare prefix", tags("v0.2.0", "v0.10.0"), "", "v0.10.0"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			tag, version := latest(tt.tags, tt.prefix, anyVersion)
			if version != tt.version {
				t.Errorf("version = %q, want %q", version, tt.version)
			}
			want := git.Tag{}
			if tt.version != "" {
				want = git.Tag{Name: tt.prefix + tt.version, Commit: "sha-" + tt.prefix + tt.version}
			}
			if tag != want {
				t.Errorf("tag = %+v, want %+v", tag, want)
			}
		})
	}
}

func TestLatestKeepsTheFirstOfEqualVersions(t *testing.T) {
	tags := []git.Tag{
		{Name: "p/v1.0.0", Commit: "first"},
		{Name: "p/v1.0.0", Commit: "second"},
	}
	tag, version := latest(tags, "p/", anyVersion)
	if want := (git.Tag{Name: "p/v1.0.0", Commit: "first"}); tag != want || version != "v1.0.0" {
		t.Errorf("latest = %+v, %q, want %+v, v1.0.0", tag, version, want)
	}
}

func TestWithinMajor(t *testing.T) {
	tests := []struct {
		version, major string
		within         bool
	}{
		{"v0.3.0", "v1", true},
		{"v1.9.0", "v1", true},
		{"v1.0.0-rc.1", "v1", true},
		{"v2.0.0", "v1", false},
		{"v0.3.0", "v2", false},
		{"v1.9.0", "v2", false},
		{"v2.1.0", "v2", true},
		{"v3.0.0", "v2", false},
		{"v12.0.0", "v12", true},
	}
	for _, tt := range tests {
		if got := withinMajor(tt.version, tt.major); got != tt.within {
			t.Errorf("withinMajor(%q, %q) = %v, want %v", tt.version, tt.major, got, tt.within)
		}
	}
}

func TestCollectTakesTheLatestTagWithinTheModulePathsMajor(t *testing.T) {
	f := gittest.NewFake()
	c1 := f.AddCommit("feat(a): add a", "", "libs/a/go.mod")
	f.AddTag("libs/a/v0.4.0", c1)
	c2 := f.AddCommit("feat(a): more", "", "libs/a/a.go")
	f.AddTag("libs/a/v1.9.0", c2)
	c3 := f.AddCommit("feat(a)!: v2", "", "libs/a/go.mod")
	f.AddTag("libs/a/v2.1.0", c3)
	c4 := f.AddCommit("feat(a)!: v3", "", "libs/a/go.mod")
	f.AddTag("libs/a/v3.0.0-rc.1", c4)
	c5 := f.AddCommit("fix(a): after", "", "libs/a/a.go")

	tests := []struct {
		path    string
		version string
		start   string
		commits []string
	}{
		{"example.com/r/libs/a", "v1.9.0", c2, []string{c5, c4, c3}},
		{"example.com/r/libs/a/v2", "v2.1.0", c3, []string{c5, c4}},
		{"example.com/r/libs/a/v3", "v3.0.0-rc.1", c4, []string{c5}},
		{"example.com/r/libs/a/v4", "", c4, []string{c5}},
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			m := module("libs/a", "libs/a/", "")
			m.Name = tt.path
			m.PinnedMajor = gomod.Major(tt.path)
			h, err := Collect(f, workspace.Workspace{Modules: []*workspace.Module{m}}, "HEAD")
			if err != nil {
				t.Fatal(err)
			}
			got := h.Modules[0]
			wantLatest := git.Tag{}
			if tt.version != "" {
				wantLatest = git.Tag{Name: "libs/a/" + tt.version, Commit: tt.start}
			}
			if got.Version != tt.version || got.Latest != wantLatest {
				t.Errorf("Latest = %+v %q, want %+v %q", got.Latest, got.Version, wantLatest, tt.version)
			}
			if got.StartKind != FromTag || got.Start != tt.start {
				t.Errorf("start = %v %s, want tag %s", got.StartKind, got.Start, tt.start)
			}
			if s := shas(got.Commits); !reflect.DeepEqual(s, tt.commits) {
				t.Errorf("Commits = %v, want %v", s, tt.commits)
			}
		})
	}
}

func TestCollectDoesNotStartFromTagsOfALaterMajor(t *testing.T) {
	f := gittest.NewFake()
	c1 := f.AddCommit("feat(a): add a", "", "libs/a/go.mod")
	c2 := f.AddCommit("feat(a): more", "", "libs/a/a.go")
	f.AddTag("libs/a/v2.0.0", c2)
	c3 := f.AddCommit("fix(a): after", "", "libs/a/a.go")

	m := module("libs/a", "libs/a/", "")
	m.Name = "example.com/r/libs/a"
	h, err := Collect(f, workspace.Workspace{Modules: []*workspace.Module{m}}, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	got := h.Modules[0]
	if got.Version != "" || got.StartKind != FromGoMod || got.Start != c1 {
		t.Errorf("start = %v %s version %q, want go.mod %s with no version", got.StartKind, got.Start, got.Version, c1)
	}
	if s := shas(got.Commits); !reflect.DeepEqual(s, []string{c3, c2, c1}) {
		t.Errorf("Commits = %v, want %v", s, []string{c3, c2, c1})
	}
}

func TestCollectOfAV2ModuleIgnoresOnlyItsV1TagsInARepo(t *testing.T) {
	r := gittest.NewRepo(t)
	r.Write("libs/a/go.mod", "module example.com/r/libs/a\n")
	r.Commit("feat(a): add a", "libs/a")
	r.Tag("libs/a/v1.9.0")
	r.Write("libs/a/go.mod", "module example.com/r/libs/a/v2\n")
	c2 := r.Commit("feat(a)!: move to v2", "libs/a")
	r.Tag("libs/a/v2.1.0")
	r.Write("libs/a/a.go", "package a\n")
	c3 := r.Commit("fix(a): a", "libs/a")

	m := module("libs/a", "libs/a/", "")
	m.Name = "example.com/r/libs/a/v2"
	m.PinnedMajor = 2
	h, err := Collect(r.Git(), workspace.Workspace{Modules: []*workspace.Module{m}}, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	want := []summary{{Dir: "libs/a", TagPrefix: "libs/a/", Version: "v2.1.0", Latest: git.Tag{Name: "libs/a/v2.1.0", Commit: c2},
		StartKind: FromTag, Start: c2, Commits: []string{c3}}}
	if got := summarise(h); !reflect.DeepEqual(got, want) {
		t.Errorf("Collect =\n%+v\nwant\n%+v", got, want)
	}
}

func TestStartKindString(t *testing.T) {
	for k, want := range map[StartKind]string{
		FromTag: "tag", FromBootstrap: "bootstrap_sha", FromGoMod: "go.mod", 0: "StartKind(0)",
	} {
		if got := k.String(); got != want {
			t.Errorf("%d.String() = %q, want %q", int(k), got, want)
		}
	}
}

func TestCollectReportsAShallowCloneAsShallowError(t *testing.T) {
	src := gittest.NewRepo(t)
	src.Write("a/go.mod", "module example.com/r/a\n")
	src.Commit("feat(a): add a", "a")
	src.Write("a/a.go", "package a\n")
	src.Commit("feat(a): more", "a")

	clone := gittest.NewRepo(t)
	clone.Run("fetch", "-q", "--depth=1", "file://"+src.Path(), "main")
	clone.Run("reset", "-q", "--hard", "FETCH_HEAD")

	_, err := Collect(clone.Git(), workspace.Workspace{Modules: []*workspace.Module{module("a", "a/", "")}}, "HEAD")
	var shallow *git.ShallowError
	if !errors.As(err, &shallow) {
		t.Fatalf("Collect error = %v, want a *git.ShallowError", err)
	}
	if !strings.Contains(err.Error(), "fetch-depth: 0") || !strings.Contains(err.Error(), "module a") {
		t.Errorf("Collect error = %q, want the module and the guidance", err)
	}
}

func TestCollectReportsAMissingBootstrapInAShallowFakeAsShallowError(t *testing.T) {
	f := gittest.NewFake()
	f.AddCommit("feat(a): add a", "", "a/go.mod")
	f.SetShallow(true)
	missing := strings.Repeat("e", 40)

	_, err := Collect(f, workspace.Workspace{Modules: []*workspace.Module{module("a", "a/", missing)}}, "HEAD")
	var shallow *git.ShallowError
	if !errors.As(err, &shallow) || shallow.Rev != missing {
		t.Fatalf("Collect error = %v, want a *git.ShallowError for %s", err, missing)
	}
}

// failingOwnLog fails the Log call that reads a start commit's own record, which is the
// one whose since is empty.
type failingOwnLog struct {
	*gittest.Fake
	err error
}

func (f failingOwnLog) Log(since, until string, paths []string) ([]git.Commit, error) {
	if since == "" {
		return nil, f.err
	}
	return f.Fake.Log(since, until, paths)
}

func TestCollectPropagatesGitFailures(t *testing.T) {
	boom := errors.New("boom")
	newFake := func() *gittest.Fake {
		f := gittest.NewFake()
		f.AddCommit("feat(a): add a", "", "a/go.mod")
		return f
	}
	tests := []struct {
		name string
		git  func() git.Git
	}{
		{"tags", func() git.Git { f := newFake(); f.FailNext("Tags", boom); return f }},
		{"first commit", func() git.Git { f := newFake(); f.FailNext("FirstCommitAdding", boom); return f }},
		{"log", func() git.Git { f := newFake(); f.FailNext("Log", boom); return f }},
		{"start commit log", func() git.Git { return failingOwnLog{newFake(), boom} }},
	}
	ws := workspace.Workspace{Modules: []*workspace.Module{module("a", "a/", "")}}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h, err := Collect(tt.git(), ws, "HEAD")
			if !errors.Is(err, boom) {
				t.Fatalf("Collect error = %v, want boom", err)
			}
			if !strings.HasPrefix(err.Error(), "history of module a: ") {
				t.Errorf("Collect error = %q, want it to name the module", err)
			}
			if h.Head != "" || h.Modules != nil {
				t.Errorf("Collect history = %+v, want the zero History", h)
			}
		})
	}
}

func stubWorkspace(t *testing.T, dir, prefix string) workspace.Workspace {
	t.Helper()
	languagetest.Use(t, languagetest.Stub{})
	cfg := config.Config{Modules: []config.Module{{Path: dir, TagPrefix: prefix, Language: languagetest.StubName}}}
	w, err := workspace.Load(fstest.MapFS{}, cfg)
	if err != nil {
		t.Fatal(err)
	}
	return *w
}

func TestCollectTakesTheLatestTagOfAnyMajorWhenTheNamePinsNone(t *testing.T) {
	f := gittest.NewFake()
	f.AddCommit("feat(s): add s", "", "s/s.txt")
	c2 := f.AddCommit("feat(s): v1", "", "s/s.txt")
	f.AddTag("s/v1.4.0", c2)
	c3 := f.AddCommit("feat(s)!: v2", "", "s/s.txt")
	f.AddTag("s/v2.0.0", c3)
	c4 := f.AddCommit("fix(s): after", "", "s/s.txt")

	h, err := Collect(f, stubWorkspace(t, "s", "s/"), "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	got := h.Modules[0]
	if got.Version != "v2.0.0" || got.StartKind != FromTag || got.Start != c3 {
		t.Errorf("start = %v %s version %q, want tag %s v2.0.0", got.StartKind, got.Start, got.Version, c3)
	}
	if s := shas(got.Commits); !reflect.DeepEqual(s, []string{c4}) {
		t.Errorf("Commits = %v, want %v", s, []string{c4})
	}
}

func TestCollectStartsAnUntaggedModuleWithoutAManifestAtItsFirstCommit(t *testing.T) {
	f := gittest.NewFake()
	f.AddCommit("chore: elsewhere", "", "other/o.txt")
	c2 := f.AddCommit("feat(s): add s", "", "s/notes.txt")
	c3 := f.AddCommit("feat(s): more", "", "s/s.txt")

	h, err := Collect(f, stubWorkspace(t, "s", "s/"), "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	got := h.Modules[0]
	if got.Version != "" || got.StartKind != FromGoMod || got.Start != c2 {
		t.Errorf("start = %v %s version %q, want %s with no version", got.StartKind, got.Start, got.Version, c2)
	}
	if s := shas(got.Commits); !reflect.DeepEqual(s, []string{c3, c2}) {
		t.Errorf("Commits = %v, want %v", s, []string{c3, c2})
	}
}

func TestCollectTakesTheLatestTagOfAnyMajorForAGenericModule(t *testing.T) {
	r := gittest.NewRepo(t)
	r.Write("docs/a.md", "a\n")
	c1 := r.Commit("docs: add a", "docs")
	r.Write("other/b.md", "b\n")
	r.Commit("docs: add b", "other")
	r.Write("docs/c.md", "c\n")
	c3 := r.Commit("feat: add c", "docs")

	cfg := config.Config{Modules: []config.Module{{
		Path: "docs", Language: config.LanguageGeneric, Distribution: config.DistributionTag, TagPrefix: "docs/",
	}}}
	load := func() Module {
		t.Helper()
		ws, err := workspace.Load(os.DirFS(r.Path()), cfg)
		if err != nil {
			t.Fatal(err)
		}
		h, err := Collect(r.Git(), *ws, "HEAD")
		if err != nil {
			t.Fatal(err)
		}
		return h.Modules[0]
	}

	untagged := load()
	if untagged.StartKind != FromGoMod || untagged.Start != c1 || !reflect.DeepEqual(shas(untagged.Commits), []string{c3, c1}) {
		t.Errorf("untagged = %+v, want a start at the first commit under the directory", summarise(History{Modules: []Module{untagged}}))
	}

	r.Tag("docs/v1.4.0")
	r.Tag("docs/v2.0.0")
	r.Write("docs/d.md", "d\n")
	c4 := r.Commit("fix: add d", "docs")
	tagged := load()
	if tagged.Version != "v2.0.0" || tagged.StartKind != FromTag || !reflect.DeepEqual(shas(tagged.Commits), []string{c4}) {
		t.Errorf("tagged = %+v, want v2.0.0 as the latest version", summarise(History{Modules: []Module{tagged}}))
	}
}

// planWith renders a plan that records written.
func planWith(t *testing.T, written ...planfile.Written) string {
	t.Helper()
	var b bytes.Buffer
	if err := planfile.Write(&b, planfile.File{Version: planfile.SchemaVersion, Written: written}); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// countingGit counts the listings of a revision's files.
type countingGit struct {
	git.Git
	listings int
}

func (c *countingGit) ListTree(rev, dir string) ([]string, error) {
	c.listings++
	return c.Git.ListTree(rev, dir)
}

func TestCollectLeavesOutOfACommitOfThePlanTheFilesThePlanRecordsAsTheyAreThere(t *testing.T) {
	r := gittest.NewRepo(t)
	r.Write("a/go.mod", "module example.com/r/a\n")
	r.Write("b/go.mod", "module example.com/r/b\n")
	r.Write("a/gone.lock", "gone\n")
	r.Write("a/moved.json", "moved\n")
	r.Commit("chore: start", ".")
	r.Tag("a/v1.0.0")
	r.Tag("b/v1.0.0")
	r.Write("a/moved.json", "moved further\n")
	moved := r.Run("hash-object", "a/moved.json")
	r.Write("a/edited.json", "written\n")
	edited := r.Run("hash-object", "a/edited.json")
	r.Write("a/edited.json", "edited\n")
	r.Write("a/x.lock", "lock\n")
	r.Write("a/unrecorded.lock", "lock\n")
	r.Write("b/late.go", "package b\n")
	r.Run("rm", "-q", "a/gone.lock")
	r.Write(planfile.FileName, planWith(t,
		planfile.Written{Path: "a/edited.json", Blob: edited},
		planfile.Written{Path: "a/gone.lock"},
		planfile.Written{Path: "a/moved.json", Blob: moved},
		planfile.Written{Path: "a/x.lock"},
	))
	release := r.Commit("chore: release", ".")
	r.Write("a/x.lock", "later\n")
	later := r.Commit("chore: install", ".")

	g := &countingGit{Git: r.Git()}
	h, err := Collect(g, workspace.Workspace{Modules: []*workspace.Module{module("a", "a/", ""), module("b", "b/", "")}}, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	kept := []string{"a/edited.json", "a/gone.lock", "a/unrecorded.lock", "b/late.go"}
	a, b := h.Modules[0].Commits, h.Modules[1].Commits
	if !reflect.DeepEqual(shas(a), []string{later, release}) || !reflect.DeepEqual(a[0].Files, []string{"a/x.lock"}) || !reflect.DeepEqual(a[1].Files, kept) {
		t.Errorf("commits of a = %+v", a)
	}
	if !reflect.DeepEqual(shas(b), []string{release}) || !reflect.DeepEqual(b[0].Files, kept) {
		t.Errorf("commits of b = %+v", b)
	}
	if want := map[string][]string{release: {planfile.FileName, "a/moved.json", "a/x.lock"}}; !reflect.DeepEqual(h.ReleaseWrites, want) {
		t.Errorf("ReleaseWrites = %v, want %v", h.ReleaseWrites, want)
	}
	if g.listings != 1 {
		t.Errorf("the plan of the commit both modules share is read %d times", g.listings)
	}
}

func TestCollectLeavesOutThePlanAloneWhenItRecordsNothing(t *testing.T) {
	for name, plan := range map[string]string{
		"no list":        planWith(t),
		"does not parse": "version: 1\nunknown: true\nwritten:\n  - path: a/x.lock\n",
		"deleted":        "",
	} {
		t.Run(name, func(t *testing.T) {
			r := gittest.NewRepo(t)
			r.Write("a/go.mod", "module example.com/r/a\n")
			r.Write(planfile.FileName, planWith(t, planfile.Written{Path: "a/x.lock"}))
			r.Commit("chore: start", ".")
			r.Tag("a/v1.0.0")
			r.Write("a/x.lock", "lock\n")
			r.Write(planfile.FileName, plan)
			if plan == "" {
				r.Run("rm", "-qf", planfile.FileName)
			}
			sha := r.Commit("chore: release", ".")

			h, err := Collect(r.Git(), workspace.Workspace{Modules: []*workspace.Module{module("a", "a/", "")}}, "HEAD")
			if err != nil {
				t.Fatal(err)
			}
			if got := h.Modules[0].Commits; len(got) != 1 || !reflect.DeepEqual(got[0].Files, []string{"a/x.lock"}) {
				t.Errorf("Commits = %+v", got)
			}
			if want := map[string][]string{sha: {planfile.FileName}}; !reflect.DeepEqual(h.ReleaseWrites, want) {
				t.Errorf("ReleaseWrites = %v, want %v", h.ReleaseWrites, want)
			}
		})
	}
}

func TestCollectFailsWhenGitCannotReadThePlanOfACommit(t *testing.T) {
	boom := errors.New("boom")
	for _, method := range []string{"ListTree", "ShowFile", "TreeHash"} {
		t.Run(method, func(t *testing.T) {
			f := gittest.NewFake()
			sha := f.AddCommit("feat(a): add a", "", "a/go.mod", "a/m.json", planfile.FileName)
			f.SetFile(sha, "a/m.json", []byte("m"))
			f.SetFile(sha, planfile.FileName, []byte(planWith(t, planfile.Written{Path: "a/m.json", Blob: "x"})))
			f.FailNext(method, boom)
			h, err := Collect(f, workspace.Workspace{Modules: []*workspace.Module{module("a", "a/", "")}}, "HEAD")
			if !errors.Is(err, boom) || !strings.HasPrefix(err.Error(), "release plan of commit "+sha+": ") {
				t.Errorf("Collect error = %v", err)
			}
			if !reflect.DeepEqual(h, History{}) {
				t.Errorf("Collect history = %+v, want the zero History", h)
			}
		})
	}
}

// sinceStable collects module m and returns its last stable version and the commits since.
func sinceStable(t *testing.T, g git.Git, m *workspace.Module) (string, git.Tag, []string) {
	t.Helper()
	h, err := Collect(g, workspace.Workspace{Modules: []*workspace.Module{m}}, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	got := h.Modules[0]
	return got.StableVersion, got.Stable, shas(got.SinceStable)
}

func TestCollectOfAModuleNotOnABetaGivesTheSameSinceStableAsSinceLatest(t *testing.T) {
	for name, tag := range map[string]string{"never released": "", "stable": "a/v1.1.0"} {
		t.Run(name, func(t *testing.T) {
			f := gittest.NewFake()
			c1 := f.AddCommit("feat(a): add a", "", "a/go.mod")
			if tag != "" {
				f.AddTag("a/v1.0.0-rc.1", c1)
				f.AddTag(tag, c1)
			}
			f.AddCommit("fix(a): after", "", "a/a.go", planfile.FileName)
			g := &countingLog{Git: f}

			h, err := Collect(g, workspace.Workspace{Modules: []*workspace.Module{module("a", "a/", "")}}, "HEAD")
			if err != nil {
				t.Fatal(err)
			}
			m := h.Modules[0]
			if m.Stable != m.Latest || m.StableVersion != m.Version || !reflect.DeepEqual(m.SinceStable, m.Commits) {
				t.Errorf("stable = %+v %q %+v, want the latest release's", m.Stable, m.StableVersion, m.SinceStable)
			}
			want := 1
			if tag == "" {
				want = 2
			}
			if g.logs != want {
				t.Errorf("Log calls = %d, want %d", g.logs, want)
			}
		})
	}
}

// countingLog counts the Log calls.
type countingLog struct {
	git.Git
	logs int
}

func (c *countingLog) Log(since, until string, paths []string) ([]git.Commit, error) {
	c.logs++
	return c.Git.Log(since, until, paths)
}

func TestCollectCountsSinceTheLastStableTagForAModuleOnABeta(t *testing.T) {
	f := gittest.NewFake()
	c1 := f.AddCommit("feat(a): add a", "", "a/go.mod")
	f.AddTag("a/v1.1.0", c1)
	c2 := f.AddCommit("feat(a): one", "", "a/a.go")
	f.AddTag("a/v1.2.0-rc.1", c2)
	c3 := f.AddCommit("chore: release", "", "a/CHANGELOG.md", planfile.FileName)
	f.AddTag("a/v1.2.0-beta.2", c3)
	c4 := f.AddCommit("chore: release", "", "a/CHANGELOG.md", planfile.FileName)
	f.AddTag("a/v1.2.0-rc.10", c4)

	h, err := Collect(f, workspace.Workspace{Modules: []*workspace.Module{module("a", "a/", "")}}, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	m := h.Modules[0]
	if m.Version != "v1.2.0-rc.10" || len(m.Commits) != 0 {
		t.Errorf("latest = %q %v, want v1.2.0-rc.10 with no commits", m.Version, shas(m.Commits))
	}
	if m.StableVersion != "v1.1.0" || m.Stable != (git.Tag{Name: "a/v1.1.0", Commit: c1}) {
		t.Errorf("stable = %+v %q, want v1.1.0", m.Stable, m.StableVersion)
	}
	// The pre-release tag on a feature leaves the feature in.
	if got := shas(m.SinceStable); !reflect.DeepEqual(got, []string{c2}) {
		t.Errorf("SinceStable = %v, want %v", got, []string{c2})
	}
}

func TestCollectOrdersBetaNumbersNumerically(t *testing.T) {
	f := gittest.NewFake()
	c1 := f.AddCommit("feat(a): add a", "", "a/go.mod")
	f.AddTag("a/v1.0.0-beta.2", c1)
	c2 := f.AddCommit("fix(a): a", "", "a/a.go")
	f.AddTag("a/v1.0.0-beta.10", c2)

	h, err := Collect(f, workspace.Workspace{Modules: []*workspace.Module{module("a", "a/", "")}}, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	if got := h.Modules[0].Version; got != "v1.0.0-beta.10" {
		t.Errorf("Version = %q, want v1.0.0-beta.10", got)
	}
}

func TestCollectStartsAModuleWithOnlyBetasWhereAnUntaggedOneStarts(t *testing.T) {
	f := gittest.NewFake()
	f.AddCommit("chore: init", "", "README.md")
	c2 := f.AddCommit("feat(a): add a", "", "a/go.mod")
	c3 := f.AddCommit("chore: release", "", "a/CHANGELOG.md", planfile.FileName)
	f.AddTag("a/v0.1.0-beta.1", c3)
	c4 := f.AddCommit("fix(a): after", "", "a/a.go")

	for _, tt := range []struct {
		bootstrap string
		want      []string
	}{
		{"", []string{c4, c2}},
		{c4, []string{c4}},
	} {
		v, tag, got := sinceStable(t, f, module("a", "a/", tt.bootstrap))
		if v != "" || tag != (git.Tag{}) || !reflect.DeepEqual(got, tt.want) {
			t.Errorf("bootstrap %q: stable = %+v %q %v, want none and %v", tt.bootstrap, tag, v, got, tt.want)
		}
	}
}

func TestCollectLooksUpTheStableTagOfABetaInAnEarlierMajor(t *testing.T) {
	f := gittest.NewFake()
	c1 := f.AddCommit("feat(a): add a", "", "a/go.mod")
	f.AddTag("a/v1.4.0", c1)
	c2 := f.AddCommit("feat(a): more", "", "a/a.go")
	f.AddTag("a/v1.5.0-rc.1", c2)
	c3 := f.AddCommit("feat(a)!: v2", "", "a/go.mod")
	f.AddTag("a/v2.0.0-beta.1", c3)

	m := module("a", "a/", "")
	m.PinnedMajor = 2
	v, tag, got := sinceStable(t, f, m)
	if v != "v1.4.0" || tag.Commit != c1 || !reflect.DeepEqual(got, []string{c3, c2}) {
		t.Errorf("stable = %+v %q %v, want v1.4.0 and %v", tag, v, got, []string{c3, c2})
	}
}

func TestCollectCountsSinceTheLastStableTagForAnUntaggedMajorAfterABeta(t *testing.T) {
	for name, stable := range map[string]bool{"stable tag": true, "only betas": false} {
		t.Run(name, func(t *testing.T) {
			f := gittest.NewFake()
			c1 := f.AddCommit("feat(a): add a", "", "a/go.mod")
			c2 := f.AddCommit("feat(a): x", "", "a/a.go")
			f.AddTag("a/v1.5.0-beta.1", c2)
			c3 := f.AddCommit("feat(a)!: v2", "", "a/go.mod")
			want := []string{c3, c2, c1}
			if stable {
				f.AddTag("a/v1.4.0", c1)
				want = []string{c3, c2}
			}

			m := module("a", "a/", "")
			m.PinnedMajor = 2
			h, err := Collect(f, workspace.Workspace{Modules: []*workspace.Module{m}}, "HEAD")
			if err != nil {
				t.Fatal(err)
			}
			got := h.Modules[0]
			if !reflect.DeepEqual(shas(got.Commits), []string{c3}) || !reflect.DeepEqual(shas(got.SinceStable), want) {
				t.Errorf("Commits = %v, SinceStable = %v, want %v and %v", shas(got.Commits), shas(got.SinceStable), []string{c3}, want)
			}
			if got.Version != "" || got.Stable != (git.Tag{}) || got.StableVersion != "" {
				t.Errorf("Version = %q, stable = %+v %q, want none", got.Version, got.Stable, got.StableVersion)
			}
		})
	}
}

func TestCollectLeavesABetaReleaseCommitOutOnlyForTheModuleItReleases(t *testing.T) {
	r := gittest.NewRepo(t)
	r.Write("a/go.mod", "module example.com/r/a\n")
	r.Write("b/go.mod", "module example.com/r/b\n")
	r.Commit("chore: start", ".")
	r.Tag("a/v1.0.0")
	r.Tag("b/v1.0.0")
	r.Write("b/b.go", "package b\n")
	feat := r.Commit("feat(b): b", "b")
	r.Tag("b/v1.1.0-beta.1")
	r.Write("a/CHANGELOG.md", "beta\n")
	r.Write("b/extra.go", "package b\n")
	r.Write(planfile.FileName, planWith(t, planfile.Written{Path: "a/CHANGELOG.md"}))
	release := r.Commit("chore: release", ".")
	r.Tag("a/v1.1.0-beta.1")

	h, err := Collect(r.Git(), workspace.Workspace{Modules: []*workspace.Module{module("a", "a/", ""), module("b", "b/", "")}}, "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	a, b := h.Modules[0], h.Modules[1]
	if len(a.SinceStable) != 0 {
		t.Errorf("a SinceStable = %v, want none", shas(a.SinceStable))
	}
	if got := shas(b.SinceStable); !reflect.DeepEqual(got, []string{release, feat}) {
		t.Fatalf("b SinceStable = %v, want %v", got, []string{release, feat})
	}
	// What the release wrote outside its modules is left out of both lists alike.
	want := []string{"b/extra.go"}
	if len(b.Commits) != 1 || !reflect.DeepEqual(b.Commits[0].Files, want) || !reflect.DeepEqual(b.SinceStable[0].Files, want) {
		t.Errorf("b release Files = %+v and %+v, want %v", b.Commits, b.SinceStable[0].Files, want)
	}
}

func TestCollectLeavesABetaReleaseCommitOutUnderAHigherStableTagOutsideHead(t *testing.T) {
	r := gittest.NewRepo(t)
	r.Write("a/go.mod", "module example.com/r/a\n")
	r.Commit("chore: start", ".")
	r.Tag("a/v1.0.0")
	r.Run("branch", "release/1.0")
	r.Write("a/a.go", "package a\n")
	feat := r.Commit("feat(a): more", "a")
	r.Write("a/CHANGELOG.md", "beta\n")
	r.Write(planfile.FileName, planWith(t, planfile.Written{Path: "a/CHANGELOG.md"}))
	r.Commit("chore: release", ".")
	r.Tag("a/v1.0.1-beta.1")
	r.Run("checkout", "-q", "release/1.0")
	r.Write("a/fix.go", "package a\n")
	r.Commit("fix(a): fix", "a")
	r.Tag("a/v1.0.1")

	h, err := Collect(r.Git(), workspace.Workspace{Modules: []*workspace.Module{module("a", "a/", "")}}, "main")
	if err != nil {
		t.Fatal(err)
	}
	m := h.Modules[0]
	if m.Version != "v1.0.1" {
		t.Fatalf("Version = %q, want v1.0.1", m.Version)
	}
	if !reflect.DeepEqual(shas(m.Commits), []string{feat}) || !reflect.DeepEqual(shas(m.SinceStable), []string{feat}) {
		t.Errorf("Commits = %v, SinceStable = %v, want %v", shas(m.Commits), shas(m.SinceStable), []string{feat})
	}
}

func TestCollectPropagatesGitFailuresSinceTheLastStableTag(t *testing.T) {
	boom := errors.New("boom")
	ws := workspace.Workspace{Modules: []*workspace.Module{module("a", "a/", "")}}
	for name, fail := range map[string]func(*gittest.Fake) git.Git{
		"first commit": func(f *gittest.Fake) git.Git { f.FailNext("FirstCommitAdding", boom); return f },
		"log":          func(f *gittest.Fake) git.Git { return failingOwnLog{f, boom} },
		"ancestry":     func(f *gittest.Fake) git.Git { f.FailNext("IsAncestor", boom); return f },
	} {
		t.Run(name, func(t *testing.T) {
			f := gittest.NewFake()
			c1 := f.AddCommit("feat(a): add a", "", "a/go.mod")
			f.AddTag("a/v0.1.0-beta.1", c1)
			if _, err := Collect(fail(f), ws, "HEAD"); !errors.Is(err, boom) {
				t.Errorf("Collect error = %v, want boom", err)
			}
		})
	}
}

func TestCollectIgnoresABetaWhoseCommitIsNotInTheHistoryOfHead(t *testing.T) {
	r := gittest.NewRepo(t)
	r.Write("a/go.mod", "module example.com/r/a\n")
	c1 := r.Commit("feat(a): add a", "a")
	r.Tag("a/v1.2.0")
	r.Run("branch", "release/1.2")
	r.Write("a/a.go", "package a\n")
	c2 := r.Commit("feat(a): more", "a")
	r.Tag("a/v1.3.0-beta.1")
	r.Run("branch", "beta.1")
	r.Write("a/b.go", "package a\n")
	r.Commit("feat(a): even more", "a")
	r.Tag("a/v1.3.0-beta.2")
	r.Tag("a/v1.3.0-beta.3")
	r.Run("checkout", "-q", "release/1.2")
	r.Write("a/fix.go", "package a\n")
	fix := r.Commit("fix(a): fix", "a")

	// Under the /v2 path every tag is of an earlier major, so only the start shows the choice.
	v2 := module("a", "a/", "")
	v2.PinnedMajor = 2
	for _, tt := range []struct {
		head, version, start string
		commits, sinceStable []string
	}{
		{"main", "v1.3.0-beta.3", r.Run("rev-parse", "main"), []string{}, []string{r.Run("rev-parse", "main"), c2}},
		{"beta.1", "v1.3.0-beta.1", c2, []string{}, []string{c2}},
		{"release/1.2", "v1.2.0", c1, []string{fix}, []string{fix}},
	} {
		t.Run(tt.head, func(t *testing.T) {
			h, err := Collect(r.Git(), workspace.Workspace{Modules: []*workspace.Module{module("a", "a/", "")}}, tt.head)
			if err != nil {
				t.Fatal(err)
			}
			m := h.Modules[0]
			if m.Version != tt.version || m.Latest.Name != "a/"+tt.version || m.Start != tt.start || m.StableVersion != "v1.2.0" {
				t.Errorf("Version = %q (%+v) from %s, StableVersion = %q, want %s from %s and v1.2.0",
					m.Version, m.Latest, m.Start, m.StableVersion, tt.version, tt.start)
			}
			if !reflect.DeepEqual(shas(m.Commits), tt.commits) || !reflect.DeepEqual(shas(m.SinceStable), tt.sinceStable) {
				t.Errorf("Commits = %v, SinceStable = %v, want %v and %v", shas(m.Commits), shas(m.SinceStable), tt.commits, tt.sinceStable)
			}

			h, err = Collect(r.Git(), workspace.Workspace{Modules: []*workspace.Module{v2}}, tt.head)
			if err != nil {
				t.Fatal(err)
			}
			if m := h.Modules[0]; m.Version != "" || m.Start != tt.start || m.StartKind != FromTag || !reflect.DeepEqual(shas(m.Commits), tt.commits) {
				t.Errorf("v2: Version = %q from %s (%s), Commits = %v, want none from %s and %v",
					m.Version, m.Start, m.StartKind, shas(m.Commits), tt.start, tt.commits)
			}
		})
	}
}

func TestCollectListsEveryVersionTheTagsOfAModuleName(t *testing.T) {
	r := gittest.NewRepo(t)
	r.Write("go.mod", "module example.com/r\n")
	r.Write("a/go.mod", "module example.com/r/a\n")
	r.Commit("feat: add", ".")
	for _, tag := range []string{"v0.1.0", "a/v1.0.0", "a/v1", "a/v2.0.0", "a/v1.1.0+meta", "a/vnext", "a/b/v3.0.0"} {
		r.Tag(tag)
	}
	r.Run("checkout", "-q", "-b", "side")
	r.Write("a/a.go", "package a\n")
	r.Commit("feat: side", "a")
	r.Tag("a/v1.1.0-beta.1")

	h, err := Collect(r.Git(), workspace.Workspace{Modules: []*workspace.Module{module(".", "", ""), module("a", "a/", "")}}, "main")
	if err != nil {
		t.Fatal(err)
	}
	for i, want := range [][]string{{"v0.1.0"}, {"v1", "v1.0.0", "v1.1.0+meta", "v1.1.0-beta.1", "v2.0.0"}} {
		m := h.Modules[i]
		if got := slices.Sorted(slices.Values(m.Taken)); !slices.Equal(got, want) {
			t.Errorf("%s: Taken = %v, want %v", m.Dir, got, want)
		}
	}
}

func TestCollectCountsAStableTagWhoseCommitIsNotInTheHistoryOfHead(t *testing.T) {
	f := gittest.NewFake()
	c1 := f.AddCommit("feat(a): add a", "", "a/go.mod")
	f.AddTag("a/v1.2.0", c1)
	f.AddTag("a/v1.3.0", f.AddCommit("feat(a): more", "", "a/a.go"))
	f.FailNext("IsAncestor", errors.New("a stable tag is not asked about"))

	h, err := Collect(f, workspace.Workspace{Modules: []*workspace.Module{module("a", "a/", "")}}, c1)
	if err != nil {
		t.Fatal(err)
	}
	if got := h.Modules[0].Version; got != "v1.3.0" {
		t.Errorf("Version = %q, want v1.3.0", got)
	}
}

func TestCollectPropagatesAGitFailureOverABetaOfAnEarlierMajor(t *testing.T) {
	boom := errors.New("boom")
	f := gittest.NewFake()
	f.AddTag("a/v1.0.0-beta.1", f.AddCommit("feat(a): add a", "", "a/go.mod"))
	f.FailNext("IsAncestor", boom)
	m := module("a", "a/", "")
	m.PinnedMajor = 2
	if _, err := Collect(f, workspace.Workspace{Modules: []*workspace.Module{m}}, "HEAD"); !errors.Is(err, boom) {
		t.Errorf("Collect error = %v, want boom", err)
	}
}

func TestCollectTakesTheStableTagOfABetaFromTheMajorsTheNameAdmits(t *testing.T) {
	f := gittest.NewFake()
	c1 := f.AddCommit("feat: add", "", "a/go.mod", "s/s.txt")
	f.AddTag("a/v1.0.0", c1)
	f.AddTag("a/v2.0.0", c1)
	f.AddTag("s/v1.0.0", c1)
	c2 := f.AddCommit("feat: more", "", "a/a.go", "s/s.txt")
	f.AddTag("a/v1.1.0-beta.1", c2)
	f.AddTag("s/v1.1.0-beta.1", c2)

	// A path without a suffix admits no v2 tag; a name that pins no major admits any.
	for name, m := range map[string]*workspace.Module{
		"pinned":   module("a", "a/", ""),
		"unpinned": stubWorkspace(t, "s", "s/").Modules[0],
	} {
		if v, _, _ := sinceStable(t, f, m); v != "v1.0.0" {
			t.Errorf("%s: StableVersion = %q, want v1.0.0", name, v)
		}
	}
}
