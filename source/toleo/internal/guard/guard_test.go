package guard

import (
	"reflect"
	"testing"
	"testing/fstest"

	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/language/languagetest"
	"github.com/pedromvgomes/toleo/internal/workspace"
)

const pseudo = "v0.0.0-20260101000000-abcdefabcdef"

// load builds a workspace of libs/a, libs/b and services/c, with the go.mod
// bodies given, each following a module directive for example.com/r/<dir>.
func load(t *testing.T, a, b, c string) workspace.Workspace {
	t.Helper()
	fsys := fstest.MapFS{
		"libs/a/go.mod":     {Data: []byte("module example.com/r/libs/a\n" + a)},
		"libs/b/go.mod":     {Data: []byte("module example.com/r/libs/b\n" + b)},
		"services/c/go.mod": {Data: []byte("module example.com/r/services/c\n" + c)},
	}
	cfg := config.Config{Modules: []config.Module{{Path: "services/c"}, {Path: "libs/a"}, {Path: "libs/b"}}}
	ws, err := workspace.Load(fsys, cfg)
	if err != nil {
		t.Fatal(err)
	}
	return *ws
}

const go1 = "go 1.27.4\n"

var tagsOfA = map[string][]string{"libs/a": {"v1.0.0", "v1.1.0"}}

func TestCheck(t *testing.T) {
	tests := []struct {
		name      string
		b         string
		releasing map[string]string
		want      []Violation
	}{
		{
			name:      "require on a tagged version of a module not releasing passes",
			b:         go1 + "require example.com/r/libs/a v1.1.0\n",
			releasing: map[string]string{"libs/b": "v1.0.0"},
		},
		{
			name:      "require on the planned version passes",
			b:         go1 + "require example.com/r/libs/a v1.2.0\n",
			releasing: map[string]string{"libs/a": "v1.2.0", "libs/b": "v1.0.0"},
		},
		{
			name:      "require on an untagged version of a module not releasing fails unreleased-dependency",
			b:         go1 + "require example.com/r/libs/a v1.2.0\n",
			releasing: map[string]string{"libs/b": "v1.0.0"},
			want:      []Violation{{UnreleasedDependency, "libs/b", "require example.com/r/libs/a v1.2.0"}},
		},
		{
			name:      "require on an untagged non-planned version of a releasing module fails unreleased-dependency only",
			b:         go1 + "require example.com/r/libs/a v1.3.0\n",
			releasing: map[string]string{"libs/a": "v1.2.0", "libs/b": "v1.0.0"},
			want:      []Violation{{UnreleasedDependency, "libs/b", "require example.com/r/libs/a v1.3.0"}},
		},
		{
			name:      "require on a tagged non-planned version of a releasing module fails stale-dependency",
			b:         go1 + "require example.com/r/libs/a v1.1.0\n",
			releasing: map[string]string{"libs/a": "v1.2.0", "libs/b": "v1.0.0"},
			want:      []Violation{{StaleDependency, "libs/b", "require example.com/r/libs/a v1.1.0, releasing as v1.2.0"}},
		},
		{
			name:      "require on a pseudo-version of a workspace module fails pseudo-version only",
			b:         go1 + "require example.com/r/libs/a " + pseudo + "\n",
			releasing: map[string]string{"libs/a": "v1.2.0", "libs/b": "v1.0.0"},
			want:      []Violation{{PseudoVersion, "libs/b", "require example.com/r/libs/a " + pseudo}},
		},
		{
			name:      "require on a pseudo-version of a module outside the workspace passes",
			b:         go1 + "require example.com/other " + pseudo + "\n",
			releasing: map[string]string{"libs/b": "v1.0.0"},
		},
		{
			name:      "require on any version of a module outside the workspace passes",
			b:         go1 + "require example.com/other v1.9.9\n",
			releasing: map[string]string{"libs/b": "v1.0.0"},
		},
		{
			name:      "replace to a module version fails replace-directive",
			b:         go1 + "require example.com/other v1.0.0\nreplace example.com/other => example.com/fork v1.0.1\n",
			releasing: map[string]string{"libs/b": "v1.0.0"},
			want:      []Violation{{ReplaceDirective, "libs/b", "replace example.com/other => example.com/fork v1.0.1"}},
		},
		{
			name:      "replace to a directory fails replace-directive and local-path",
			b:         go1 + "require example.com/r/libs/a v1.1.0\nreplace example.com/r/libs/a => ../a\n",
			releasing: map[string]string{"libs/b": "v1.0.0"},
			want: []Violation{
				{LocalPath, "libs/b", "replace example.com/r/libs/a => ../a"},
				{ReplaceDirective, "libs/b", "replace example.com/r/libs/a => ../a"},
			},
		},
		{
			name:      "require on a directory fails local-path",
			b:         go1 + "require ../other v0.0.0\n",
			releasing: map[string]string{"libs/b": "v1.0.0"},
			want:      []Violation{{LocalPath, "libs/b", "require ../other v0.0.0"}},
		},
		{
			name:      "go directive lower than a workspace dependency's fails go-directive-lower",
			b:         "go 1.26\nrequire example.com/r/libs/a v1.1.0\n",
			releasing: map[string]string{"libs/b": "v1.0.0"},
			want:      []Violation{{GoDirectiveLower, "libs/b", "go 1.26 is lower than go 1.27.4 of example.com/r/libs/a"}},
		},
		{
			name:      "go directive higher than a workspace dependency's passes",
			b:         "go 1.28\nrequire example.com/r/libs/a v1.1.0\n",
			releasing: map[string]string{"libs/b": "v1.0.0"},
		},
		{
			name:      "a missing go directive counts as go 1.16",
			b:         "require example.com/r/libs/a v1.1.0\n",
			releasing: map[string]string{"libs/b": "v1.0.0"},
			want:      []Violation{{GoDirectiveLower, "libs/b", "go 1.16 is lower than go 1.27.4 of example.com/r/libs/a"}},
		},
		{
			name:      "a module that does not release is not judged",
			b:         go1 + "require example.com/r/libs/a " + pseudo + "\nreplace example.com/x => ../x\n",
			releasing: map[string]string{"libs/a": "v1.2.0"},
		},
		{
			name:      "a releasing directory outside the workspace is ignored",
			b:         go1,
			releasing: map[string]string{"libs/z": "v1.0.0"},
		},
		{
			name:      "a require on the module itself is not judged",
			b:         go1 + "require example.com/r/libs/b v0.0.1\n",
			releasing: map[string]string{"libs/b": "v1.0.0"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ws := load(t, go1, tt.b, go1)
			got := Check(ws, tt.releasing, tagsOfA)
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("Check() = %#v\nwant %#v", got, tt.want)
			}
		})
	}
}

func TestCheckOrdersByModuleThenIDThenDetail(t *testing.T) {
	ws := load(t,
		"go 1.26\nrequire example.com/other v1.0.0\nreplace example.com/other => ../other\n",
		"go 1.26\nrequire example.com/r/libs/a v1.1.0\nrequire example.com/r/services/c v1.5.0\n",
		"go 1.27.4\nrequire example.com/r/libs/b "+pseudo+"\nrequire example.com/r/libs/a v1.3.0\n",
	)
	releasing := map[string]string{"libs/a": "v1.2.0", "libs/b": "v1.0.0", "services/c": "v1.0.0"}
	got := Check(ws, releasing, tagsOfA)
	want := []Violation{
		{LocalPath, "libs/a", "replace example.com/other => ../other"},
		{ReplaceDirective, "libs/a", "replace example.com/other => ../other"},
		{GoDirectiveLower, "libs/b", "go 1.26 is lower than go 1.27.4 of example.com/r/services/c"},
		{StaleDependency, "libs/b", "require example.com/r/libs/a v1.1.0, releasing as v1.2.0"},
		{UnreleasedDependency, "libs/b", "require example.com/r/services/c v1.5.0"},
		{PseudoVersion, "services/c", "require example.com/r/libs/b " + pseudo},
		{UnreleasedDependency, "services/c", "require example.com/r/libs/a v1.3.0"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Check() =\n%#v\nwant\n%#v", got, want)
	}
}

func TestCheckMajorPathMismatch(t *testing.T) {
	tests := []struct {
		name    string
		path    string
		version string
		want    []Violation
	}{
		{"v1 on a path without a suffix passes", "example.com/r/libs/a", "v1.2.0", nil},
		{"v0 on a path without a suffix passes", "example.com/r/libs/a", "v0.2.0", nil},
		{"v2 on a /v2 path passes", "example.com/r/libs/a/v2", "v2.0.0", nil},
		{"v2 on a path without a suffix fails", "example.com/r/libs/a", "v2.0.0", []Violation{
			{MajorPathMismatch, "libs/a", "version v2.0.0 does not match module path example.com/r/libs/a"},
		}},
		{"v1 on a /v2 path fails", "example.com/r/libs/a/v2", "v1.3.0", []Violation{
			{MajorPathMismatch, "libs/a", "version v1.3.0 does not match module path example.com/r/libs/a/v2"},
		}},
		{"v3 on a /v2 path fails", "example.com/r/libs/a/v2", "v3.0.0", []Violation{
			{MajorPathMismatch, "libs/a", "version v3.0.0 does not match module path example.com/r/libs/a/v2"},
		}},
		{"an empty version is not judged", "example.com/r/libs/a/v2", "", nil},
		{"an invalid version is not judged", "example.com/r/libs/a/v2", "latest", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fsys := fstest.MapFS{"libs/a/go.mod": {Data: []byte("module " + tt.path + "\n" + go1)}}
			ws, err := workspace.Load(fsys, config.Config{Modules: []config.Module{{Path: "libs/a"}}})
			if err != nil {
				t.Fatal(err)
			}
			got := Check(*ws, map[string]string{"libs/a": tt.version}, nil)
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("Check() = %#v\nwant %#v", got, tt.want)
			}
		})
	}
}

func TestCheckWithoutViolationsReturnsNil(t *testing.T) {
	ws := load(t, go1, go1, go1)
	if got := Check(ws, map[string]string{"libs/a": "v1.0.0"}, nil); got != nil {
		t.Errorf("Check() = %#v, want nil", got)
	}
}

func TestCheckUnpinnedSkipsStaleDependencyOnlyForTheNamedModules(t *testing.T) {
	ws := load(t,
		"go 1.27.4\nreplace example.com/other => ../other\n",
		"go 1.27.4\nrequire example.com/r/libs/a v1.1.0\nrequire example.com/r/services/c v1.5.0\n",
		"go 1.27.4\nrequire example.com/r/libs/b "+pseudo+"\n",
	)
	releasing := map[string]string{"libs/a": "v1.2.0", "libs/b": "v1.0.0", "services/c": "v1.0.0"}
	tags := map[string][]string{"libs/a": {"v1.1.0"}, "libs/b": {"v0.9.0"}}

	got := CheckUnpinned(ws, releasing, tags, map[string]bool{"example.com/r/libs/a": true})
	want := []Violation{
		{LocalPath, "libs/a", "replace example.com/other => ../other"},
		{ReplaceDirective, "libs/a", "replace example.com/other => ../other"},
		{UnreleasedDependency, "libs/b", "require example.com/r/services/c v1.5.0"},
		{PseudoVersion, "services/c", "require example.com/r/libs/b " + pseudo},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("CheckUnpinned() =\n%#v\nwant\n%#v", got, want)
	}

	got = CheckUnpinned(ws, releasing, tags, map[string]bool{"example.com/r/libs/b": true})
	if len(got) != 5 || got[2].ID != StaleDependency {
		t.Errorf("CheckUnpinned() = %#v, want the stale-dependency of a kept", got)
	}
}

func TestUnpinnedNamesTheModulesDistributedAsAssets(t *testing.T) {
	ws := load(t, go1, go1, go1)
	ws.Modules[1].Config.Distribution = config.DistributionAssets
	got := Unpinned(ws)
	if len(got) != 1 || !got[ws.Modules[1].Name] {
		t.Errorf("Unpinned() = %v", got)
	}
}

func TestCheckDoesNotJudgeTheMajorOfAModuleWhoseNamePinsNone(t *testing.T) {
	languagetest.Use(t, languagetest.Stub{})
	cfg := config.Config{Modules: []config.Module{{Path: "s", Language: languagetest.StubName}}}
	ws, err := workspace.Load(fstest.MapFS{}, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if got := Check(*ws, map[string]string{"s": "v2.0.0"}, nil); len(got) != 0 {
		t.Errorf("Check = %v, want no violations", got)
	}
}

// loadVanity builds a workspace of hatua.dev/go in go/ and hatua.dev/runner in runner/, whose
// module paths are vanity paths unrelated to their directories, tagged with the prefixes go/ and
// runner/, with runner requiring go at the version given.
func loadVanity(t *testing.T, goVersion string) workspace.Workspace {
	t.Helper()
	fsys := fstest.MapFS{
		"go/go.mod":     {Data: []byte("module hatua.dev/go\n" + go1)},
		"runner/go.mod": {Data: []byte("module hatua.dev/runner\n" + go1 + "require hatua.dev/go " + goVersion + "\n")},
	}
	cfg := config.Config{Modules: []config.Module{
		{Path: "go", Language: config.LanguageGo, Distribution: config.DistributionRegistry, TagPrefix: "go/"},
		{Path: "runner", Language: config.LanguageGo, Distribution: config.DistributionRegistry, TagPrefix: "runner/"},
	}}
	ws, err := workspace.Load(fsys, cfg)
	if err != nil {
		t.Fatal(err)
	}
	return *ws
}

func TestCheckJudgesVanityPathsByDirectoryAndTagPrefix(t *testing.T) {
	tests := []struct {
		name      string
		require   string
		releasing map[string]string
		tags      map[string][]string
		want      []Violation
	}{
		{
			name:      "require on the planned version of a vanity-path module passes",
			require:   "v1.1.0",
			releasing: map[string]string{"go": "v1.1.0", "runner": "v1.0.0"},
			tags:      map[string][]string{"go": {"v1.0.0"}},
		},
		{
			name:      "require on a version neither planned nor tagged fails unreleased-dependency",
			require:   "v1.5.0",
			releasing: map[string]string{"go": "v1.1.0", "runner": "v1.0.0"},
			tags:      map[string][]string{"go": {"v1.0.0"}},
			want:      []Violation{{UnreleasedDependency, "runner", "require hatua.dev/go v1.5.0"}},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Check(loadVanity(t, tt.require), tt.releasing, tt.tags)
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("Check() = %#v\nwant %#v", got, tt.want)
			}
		})
	}
}

func TestAStableReleaseMayNotRequireAPreRelease(t *testing.T) {
	const beta = "v1.2.0-beta.1"
	requireBeta := go1 + "require example.com/r/libs/a " + beta + "\n"
	violation := func(fix string) []Violation {
		return []Violation{{PrereleaseDependency, "libs/b", "require example.com/r/libs/a " + beta + " is on a pre-release: " + fix}}
	}
	asStable := violation("release example.com/r/libs/a as stable too")
	tagged := []string{"v1.1.0", beta}
	for name, tc := range map[string]struct {
		releasing map[string]string
		tags      []string
		unpinned  map[string]bool
		want      []Violation
	}{
		"the sibling releases the pre-release": {releasing: map[string]string{"libs/a": beta, "libs/b": "v1.0.0"}, want: asStable},
		"the sibling stays on the pre-release": {releasing: map[string]string{"libs/b": "v1.0.0"}, tags: tagged, want: asStable},
		"the sibling has a stable version": {
			releasing: map[string]string{"libs/b": "v1.0.0"}, tags: []string{beta, "v1.2.0"},
			want: violation("move the requirement to v1.2.0 in an ordinary change first"),
		},
		"the sibling is left unpinned": {
			releasing: map[string]string{"libs/a": "v1.3.0", "libs/b": "v1.0.0"}, tags: tagged,
			unpinned: map[string]bool{"example.com/r/libs/a": true}, want: asStable,
		},
		"a pre-release may require pre-releases": {releasing: map[string]string{"libs/a": beta, "libs/b": "v1.0.0-beta.1"}},
		"a module judged without a version":      {releasing: map[string]string{"libs/b": ""}, tags: tagged},
		"an untagged pre-release is unreleased": {
			releasing: map[string]string{"libs/b": "v1.0.0"},
			want:      []Violation{{UnreleasedDependency, "libs/b", "require example.com/r/libs/a " + beta}},
		},
	} {
		t.Run(name, func(t *testing.T) {
			got := CheckUnpinned(load(t, go1, requireBeta, go1), tc.releasing, map[string][]string{"libs/a": tc.tags}, tc.unpinned)
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("violations = %+v, want %+v", got, tc.want)
			}
		})
	}
}
