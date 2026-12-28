package planfile

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"reflect"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/workspace"
)

func gomod(modulePath string, requires ...string) *fstest.MapFile {
	var b strings.Builder
	b.WriteString("module " + modulePath + "\n\ngo 1.27.4\n")
	for _, r := range requires {
		b.WriteString("\nrequire " + r + " v1.0.0\n")
	}
	return &fstest.MapFile{Data: []byte(b.String())}
}

func load(t *testing.T, fsys fstest.MapFS, dirs ...string) *workspace.Workspace {
	t.Helper()
	var cfg config.Config
	for _, d := range dirs {
		cfg.Modules = append(cfg.Modules, config.Module{Path: d})
	}
	ws, err := workspace.Load(fsys, cfg)
	if err != nil {
		t.Fatal(err)
	}
	return ws
}

// chain is libs/a <- libs/b, with services/c standing alone.
func chain(t *testing.T) *workspace.Workspace {
	return load(t, fstest.MapFS{
		"libs/a/go.mod":     gomod("example.com/r/libs/a"),
		"libs/b/go.mod":     gomod("example.com/r/libs/b", "example.com/r/libs/a"),
		"services/c/go.mod": gomod("example.com/r/services/c"),
	}, "libs/a", "libs/b", "services/c")
}

func releaseA() Release {
	return Release{Path: "libs/a", Module: "example.com/r/libs/a", Previous: "v0.1.0", Version: "v0.2.0", Level: 0, Tree: "t", Reason: ReasonChanged}
}

func releaseB() Release {
	return Release{Path: "libs/b", Module: "example.com/r/libs/b", Version: "v0.1.0", Level: 1, Tree: "t", Reason: ReasonCascade}
}

func goldenFile() File {
	r1, r2 := releaseA(), releaseB()
	r1.Tree = "1111111111111111111111111111111111111111"
	r2.Tree = "2222222222222222222222222222222222222222"
	return File{
		Version:  1,
		Releases: []Release{r1, r2},
		Skipped:  []Skip{{Path: "services/c", Reason: "not ready to ship"}},
		Written: []Written{
			{Path: "package-lock.json"},
			{Path: "package.json", Blob: "3333333333333333333333333333333333333333"},
		},
	}
}

func TestWriteMatchesGoldenAndReadRoundTrips(t *testing.T) {
	golden, err := os.ReadFile("testdata/plan.yaml")
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := Write(&buf, goldenFile()); err != nil {
		t.Fatal(err)
	}
	if buf.String() != string(golden) {
		t.Fatalf("Write =\n%s\nwant\n%s", buf.String(), golden)
	}
	got, err := Read(fstest.MapFS{FileName: {Data: golden}})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, goldenFile()) {
		t.Fatalf("Read = %+v, want %+v", got, goldenFile())
	}
}

func TestWriteOrdersByLevelThenPathWithoutMutatingInput(t *testing.T) {
	a, b := releaseA(), releaseB()
	b2 := b
	b2.Path, b2.Module = "libs/b2", "example.com/r/libs/b2"
	in := File{
		Version:  1,
		Releases: []Release{b2, b, a},
		Skipped:  []Skip{{Path: "z", Reason: "r"}, {Path: "y", Reason: "r"}},
		Written:  []Written{{Path: "n", Blob: "1"}, {Path: "m", Blob: "2"}},
	}
	shuffled := File{
		Version:  1,
		Releases: []Release{a, b, b2},
		Skipped:  []Skip{{Path: "y", Reason: "r"}, {Path: "z", Reason: "r"}},
		Written:  []Written{{Path: "m", Blob: "2"}, {Path: "n", Blob: "1"}},
	}
	var x, y bytes.Buffer
	if err := Write(&x, in); err != nil {
		t.Fatal(err)
	}
	if err := Write(&y, shuffled); err != nil {
		t.Fatal(err)
	}
	if x.String() != y.String() {
		t.Fatalf("output depends on input order:\n%s\nvs\n%s", x.String(), y.String())
	}
	var paths []string
	for _, r := range in.Releases {
		paths = append(paths, r.Path)
	}
	if !reflect.DeepEqual(paths, []string{"libs/b2", "libs/b", "libs/a"}) {
		t.Fatalf("Write reordered the caller's releases: %v", paths)
	}
	if in.Skipped[0].Path != "z" {
		t.Fatalf("Write reordered the caller's skipped entries: %v", in.Skipped)
	}
	if ia, ib := strings.Index(x.String(), "libs/a"), strings.Index(x.String(), "path: libs/b\n"); ia > ib {
		t.Fatalf("level 0 must come before level 1:\n%s", x.String())
	}
}

func TestWriteEmptyPlanRendersEmptyReleases(t *testing.T) {
	var buf bytes.Buffer
	if err := Write(&buf, File{Version: 1}); err != nil {
		t.Fatal(err)
	}
	if want := "version: 1\nreleases: []\n"; buf.String() != want {
		t.Fatalf("Write = %q, want %q", buf.String(), want)
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("disk full") }

func TestWriteReportsWriterFailure(t *testing.T) {
	err := Write(failingWriter{}, goldenFile())
	if err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Fatalf("err = %v, want the writer's error", err)
	}
}

func TestReadMissingFileIsNoPlan(t *testing.T) {
	_, err := Read(fstest.MapFS{})
	var np *NoPlanError
	if !errors.As(err, &np) || np.Path != FileName {
		t.Fatalf("err = %v, want *NoPlanError for %s", err, FileName)
	}
	if !errors.Is(err, fs.ErrNotExist) || !IsNoPlan(err) {
		t.Fatalf("err = %v, want it to match fs.ErrNotExist and IsNoPlan", err)
	}
	if !strings.Contains(err.Error(), FileName) {
		t.Fatalf("err = %q, want it to name the file", err)
	}
}

type unreadableFS struct{}

func (unreadableFS) Open(string) (fs.File, error) { return nil, fs.ErrPermission }

func TestReadFailureIsNotNoPlan(t *testing.T) {
	_, err := Read(unreadableFS{})
	if err == nil || IsNoPlan(err) || !errors.Is(err, fs.ErrPermission) {
		t.Fatalf("err = %v, want a permission error that is not a no-plan error", err)
	}
}

func TestReadRejectsMalformedAndUnknownKeys(t *testing.T) {
	for name, content := range map[string]string{
		"malformed yaml":   "version: [1\n",
		"unknown key":      "version: 1\nreleases: []\nextra: true\n",
		"unknown nested":   "version: 1\nreleases:\n  - path: a\n    colour: red\n",
		"wrong value type": "version: one\n",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Read(fstest.MapFS{FileName: {Data: []byte(content)}})
			if err == nil || IsNoPlan(err) || !strings.Contains(err.Error(), FileName) {
				t.Fatalf("err = %v, want a parse error naming %s", err, FileName)
			}
		})
	}
}

func TestValidateAcceptsConsistentPlan(t *testing.T) {
	if err := Validate(goldenFile(), chain(t)); err != nil {
		t.Fatal(err)
	}
}

func TestValidateReportsProblems(t *testing.T) {
	with := func(edit func(r *Release)) File {
		r := releaseA()
		edit(&r)
		return File{Version: 1, Releases: []Release{r}}
	}
	tests := []struct {
		name string
		file File
		want []string
	}{
		{"unsupported version", File{Version: 2}, []string{"unsupported version 2"}},
		{"unknown directory", with(func(r *Release) { r.Path = "libs/zzz" }), []string{"releases[0] libs/zzz: not a workspace module"}},
		{"module path mismatch", with(func(r *Release) { r.Module = "example.com/other" }), []string{`module path "example.com/other" does not match go.mod path "example.com/r/libs/a"`}},
		{"missing version", with(func(r *Release) { r.Version = "" }), []string{`version "" is not a valid semantic version`}},
		{"invalid version", with(func(r *Release) { r.Version = "0.2" }), []string{`version "0.2" is not a valid semantic version`}},
		{"invalid previous", with(func(r *Release) { r.Previous = "nope" }), []string{`previous "nope" is not a valid semantic version`}},
		{"empty previous is a first release", with(func(r *Release) { r.Previous = "" }), nil},
		{"version equals previous", with(func(r *Release) { r.Version = r.Previous }), []string{"version v0.1.0 does not exceed previous v0.1.0"}},
		{"version below previous", with(func(r *Release) { r.Previous = "v1.0.0" }), []string{"version v0.2.0 does not exceed previous v1.0.0"}},
		{"level contradicts workspace", with(func(r *Release) { r.Level = 1 }), []string{"level 1 contradicts workspace level 0"}},
		{"invalid reason", with(func(r *Release) { r.Reason = "because" }), []string{`reason "because" is not one of`}},
		{"missing reason", with(func(r *Release) { r.Reason = "" }), []string{`reason "" is not one of`}},
		{"override reason", with(func(r *Release) { r.Reason = ReasonOverride }), nil},
		{"joined reason", with(func(r *Release) { r.Reason = ReasonJoined }), nil},
		{
			"duplicate path",
			File{Version: 1, Releases: []Release{releaseA(), releaseA()}},
			[]string{"releases[1] libs/a: released more than once"},
		},
		{
			"skipped unknown module",
			File{Version: 1, Skipped: []Skip{{Path: "nowhere", Reason: "r"}}},
			[]string{"skipped[0] nowhere: not a workspace module"},
		},
		{
			"skipped and released",
			File{Version: 1, Releases: []Release{releaseA()}, Skipped: []Skip{{Path: "libs/a", Reason: "r"}}},
			[]string{"skipped[0] libs/a: both released and skipped"},
		},
		{
			"skipped twice",
			File{Version: 1, Skipped: []Skip{{Path: "libs/a", Reason: "r"}, {Path: "libs/a", Reason: "r"}}},
			[]string{"skipped[1] libs/a: skipped more than once"},
		},
		{
			"written twice",
			File{Version: 1, Written: []Written{{Path: "yarn.lock"}, {Path: "go.work", Blob: "x"}, {Path: "yarn.lock", Blob: "y"}}},
			[]string{"written[2] yarn.lock: written more than once"},
		},
		{
			"all problems are collected",
			File{Version: 3, Releases: []Release{{Path: "libs/a", Module: "x", Version: "bad", Level: 4, Reason: "?"}}, Skipped: []Skip{{Path: "q"}}},
			[]string{"unsupported version 3", "does not match go.mod path", "not a valid semantic version", "contradicts workspace level", "is not one of", "skipped[0] q"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := Validate(tt.file, chain(t))
			if tt.want == nil {
				if err != nil {
					t.Fatalf("err = %v, want none", err)
				}
				return
			}
			if err == nil {
				t.Fatal("err = nil, want problems")
			}
			for _, w := range tt.want {
				if !strings.Contains(err.Error(), w) {
					t.Errorf("err = %q, want it to contain %q", err, w)
				}
			}
		})
	}
}

func TestValidateReportsCyclicWorkspace(t *testing.T) {
	ws := load(t, fstest.MapFS{
		"a/go.mod": gomod("example.com/r/a", "example.com/r/b"),
		"b/go.mod": gomod("example.com/r/b", "example.com/r/a"),
	}, "a", "b")
	err := Validate(File{Version: 1}, ws)
	if err == nil || !strings.Contains(err.Error(), "workspace levels") {
		t.Fatalf("err = %v, want a workspace levels error", err)
	}
}
