package config

import (
	"errors"
	"flag"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"
)

var update = flag.Bool("update", false, "rewrite the expected error listings in testdata/errors")

func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestParseFullFileAppliesEveryKey(t *testing.T) {
	got, err := Parse(readFixture(t, "valid/full.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	want := Config{
		Version: 1,
		Defaults: Defaults{
			BumpOn:         BumpOn{Modules: []string{"libs/b"}},
			InitialVersion: "v1.0.0",
		},
		Release: Release{Branch: "release/next"},
		Pipeline: Pipeline{
			Source:        PipelineSourceLocal,
			DefaultBranch: "trunk",
			GoVersion:     "1.24",
			BuildCommand:  "go build -v ./...",
			TestCommand:   "go test -race ./...",
			Build:         Stage{Permissions: map[string]string{"packages": "read"}},
			Ship:          Stage{Permissions: map[string]string{"contents": "write", "id-token": "write"}},
		},
		Exclude: []string{"tools/scratch"},
		Modules: []Module{
			{
				Path:           "libs/a",
				TagPrefix:      "alpha/",
				BumpOn:         BumpOn{All: true},
				InitialVersion: "v0.2.0",
				BootstrapSHA:   "0123abcdEF",
				FloatMajor:     true,
				Language:       LanguageGo,
				Distribution:   DistributionRegistry,
			},
			{
				Path:           "libs/b",
				TagPrefix:      "libs/b/",
				BumpOn:         BumpOn{Modules: []string{"libs/b"}},
				InitialVersion: "v1.0.0",
				Language:       LanguageGo,
				Distribution:   DistributionRegistry,
			},
			{
				Path:           "libs/c",
				TagPrefix:      "libs/c/",
				BumpOn:         BumpOn{},
				InitialVersion: "v1.0.0",
				Language:       LanguageGo,
				Distribution:   DistributionAssets,

				DistributionDeclared: true,
			},
			{
				Path:           ".",
				TagPrefix:      "",
				BumpOn:         BumpOn{Modules: []string{"libs/b"}},
				InitialVersion: "v1.0.0",
				Language:       LanguageGo,
				Distribution:   DistributionRegistry,
			},
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Parse mismatch : got %#v, want %#v", got, want)
	}
}

func TestParseMinimalFileTakesTheDefaults(t *testing.T) {
	got, err := Parse(readFixture(t, "valid/minimal.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	want := Config{
		Version:  1,
		Defaults: Defaults{InitialVersion: DefaultInitialVersion},
		Release:  Release{Branch: DefaultReleaseBranch},
		Pipeline: Pipeline{
			Source:        DefaultPipelineSource,
			DefaultBranch: DefaultPipelineBranch,
			BuildCommand:  DefaultBuildCommand,
			TestCommand:   DefaultTestCommand,
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Parse mismatch : got %#v, want %#v", got, want)
	}
}

func TestParseRootModuleHasBareTags(t *testing.T) {
	got, err := Parse(readFixture(t, "valid/root_module.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	want := []Module{
		{Path: ".", TagPrefix: "", BumpOn: BumpOn{All: true}, InitialVersion: DefaultInitialVersion, Language: LanguageGo, Distribution: DistributionRegistry},
		{Path: "libs/a", TagPrefix: "libs/a/", BumpOn: BumpOn{Modules: []string{"."}}, InitialVersion: DefaultInitialVersion, Language: LanguageGo, Distribution: DistributionRegistry},
	}
	if !reflect.DeepEqual(got.Modules, want) {
		t.Errorf("modules mismatch : got %#v, want %#v", got.Modules, want)
	}
}

func TestParseTagPrefixWithoutTrailingSlashGainsOne(t *testing.T) {
	got, err := Parse(readFixture(t, "valid/tag_prefix_forms.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	var prefixes []string
	for _, m := range got.Modules {
		prefixes = append(prefixes, m.TagPrefix)
	}
	if want := []string{"libs/a/", "libs/b/", ""}; !reflect.DeepEqual(prefixes, want) {
		t.Errorf("tag prefixes = %q, want %q", prefixes, want)
	}
}

func TestParseErrorFixtures(t *testing.T) {
	files, err := filepath.Glob("testdata/errors/*.yaml")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) == 0 {
		t.Fatal("no error fixtures")
	}
	for _, file := range files {
		name := strings.TrimSuffix(filepath.Base(file), ".yaml")
		t.Run(name, func(t *testing.T) {
			cfg, err := Parse(readFixture(t, "errors/"+name+".yaml"))
			if err == nil {
				t.Fatal("Parse returned no error")
			}
			if !reflect.DeepEqual(cfg, Config{}) {
				t.Errorf("a failed Parse returned a Config: %#v", cfg)
			}
			var errs Errors
			if !errors.As(err, &errs) {
				t.Fatalf("error is %T, want Errors", err)
			}
			var first *Error
			if !errors.As(err, &first) || first != errs[0] {
				t.Errorf("errors.As(*Error) did not find the first problem")
			}
			got := err.Error() + "\n"
			want := filepath.Join("testdata", "errors", name+".want")
			if *update {
				if err := os.WriteFile(want, []byte(got), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			if want := string(readFixture(t, "errors/"+name+".want")); got != want {
				t.Errorf("errors mismatch\ngot:\n%s\nwant:\n%s", got, want)
			}
		})
	}
}

func TestLoadReadsTheFileAtTheRoot(t *testing.T) {
	fsys := fstest.MapFS{FileName: {Data: readFixture(t, "valid/minimal.yaml")}}
	got, err := Load(fsys)
	if err != nil {
		t.Fatal(err)
	}
	if got.Version != 1 {
		t.Errorf("Version = %d, want 1", got.Version)
	}
}

func TestLoadReportsParseErrors(t *testing.T) {
	fsys := fstest.MapFS{FileName: {Data: readFixture(t, "errors/version_two.yaml")}}
	_, err := Load(fsys)
	var errs Errors
	if !errors.As(err, &errs) {
		t.Fatalf("error is %v, want Errors", err)
	}
}

func TestLoadMissingFileIsNotFound(t *testing.T) {
	_, err := Load(fstest.MapFS{})
	if !IsNotFound(err) {
		t.Fatalf("IsNotFound(%v) = false", err)
	}
	var nf *NotFoundError
	if !errors.As(err, &nf) || nf.Path != FileName {
		t.Errorf("error = %#v, want *NotFoundError for %s", err, FileName)
	}
	if !errors.Is(err, fs.ErrNotExist) {
		t.Error("NotFoundError does not match fs.ErrNotExist")
	}
	if got, want := err.Error(), ".toleo.yaml not found"; got != want {
		t.Errorf("Error() = %q, want %q", got, want)
	}
}

func TestIsNotFoundIgnoresOtherErrors(t *testing.T) {
	if IsNotFound(errors.New("boom")) {
		t.Error("IsNotFound reported a plain error")
	}
	if IsNotFound(nil) {
		t.Error("IsNotFound reported nil")
	}
}

type failingFS struct{ err error }

func (f failingFS) Open(string) (fs.File, error) { return nil, f.err }

func TestLoadReadFailureIsNotNotFound(t *testing.T) {
	boom := errors.New("disk on fire")
	_, err := Load(failingFS{err: boom})
	if err == nil || IsNotFound(err) {
		t.Fatalf("Load error = %v, want a read failure", err)
	}
	if !errors.Is(err, boom) {
		t.Errorf("read failure does not wrap the cause: %v", err)
	}
	if !strings.Contains(err.Error(), FileName) {
		t.Errorf("read failure does not name the file: %v", err)
	}
}

func TestErrorFormatting(t *testing.T) {
	withKey := &Error{File: FileName, Line: 4, Key: "modules[0].path", Message: "is required"}
	if got, want := withKey.Error(), ".toleo.yaml:4: modules[0].path: is required"; got != want {
		t.Errorf("Error() = %q, want %q", got, want)
	}
	noKey := &Error{File: FileName, Line: 2, Message: "invalid YAML"}
	if got, want := noKey.Error(), ".toleo.yaml:2: invalid YAML"; got != want {
		t.Errorf("Error() = %q, want %q", got, want)
	}
}

func TestStageResolvedAppliesAdditionsToTheBaseline(t *testing.T) {
	got := Stage{Permissions: map[string]string{"contents": "write", "id-token": "write"}}.Resolved()
	if want := map[string]string{"contents": "write", "id-token": "write"}; !reflect.DeepEqual(got, want) {
		t.Errorf("Resolved() = %v, want %v", got, want)
	}
	got = Stage{}.Resolved()
	if want := map[string]string{"contents": "read"}; !reflect.DeepEqual(got, want) {
		t.Errorf("Resolved() of an empty stage = %v, want %v", got, want)
	}
	got["contents"] = "write"
	if StageBaseline["contents"] != "read" {
		t.Error("changing a resolved map changed the baseline")
	}
}

func TestUnknownLanguageListsTheDeclarableLanguagesInOrder(t *testing.T) {
	saved := Distributions
	t.Cleanup(func() { Distributions = saved })
	Distributions = map[string]DistributionSet{
		"zz": {Default: DistributionTag, Supported: []string{DistributionTag}},
		"go": saved[LanguageGo],
		"aa": {Default: DistributionTag, Supported: []string{DistributionTag}},
	}
	_, err := Parse([]byte("version: 1\nmodules:\n  - path: a\n    language: cobol\n"))
	if err == nil || !strings.Contains(err.Error(), "use one of aa, go, zz") {
		t.Errorf("error = %v, want the languages listed as aa, go, zz", err)
	}
}

func TestGenericModuleDefaultsToTagAndAcceptsAssets(t *testing.T) {
	cfg, err := Parse([]byte("version: 1\nmodules:\n  - path: a\n    language: generic\n  - path: b\n    language: generic\n    distribution: assets\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Modules[0].Distribution; got != DistributionTag {
		t.Errorf("default distribution = %q, want tag", got)
	}
	if got := cfg.Modules[1].Distribution; got != DistributionAssets {
		t.Errorf("distribution = %q, want assets", got)
	}
	_, err = Parse([]byte("version: 1\nmodules:\n  - path: a\n    language: generic\n    distribution: registry\n"))
	if err == nil || !strings.Contains(err.Error(), "not supported for generic") {
		t.Errorf("error = %v, want registry refused for generic", err)
	}
}
