package gosum

import (
	"bytes"
	"encoding/json"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/mod/sumdb/dirhash"

	"github.com/pedromvgomes/toleo/internal/git/gittest"
)

var commitTime = time.Date(2026, 3, 4, 5, 6, 7, 0, time.FixedZone("x", 3600))

func readFile(t *testing.T, p ...string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(p...))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

var goModA = []byte("module " + modA + "\n\ngo 1.22\n")

func TestSeedProxyLaysOutTheModule(t *testing.T) {
	dir := t.TempDir()
	fsys := tree()
	rel := Planned{Path: "example.com/Repo/libs/a", Version: "v0.2.0", Dir: "libs/a", Time: commitTime, GoMod: goModA}
	if err := SeedProxy(dir, []Planned{rel}, fsys); err != nil {
		t.Fatal(err)
	}
	v := filepath.Join(dir, "example.com", "!repo", "libs", "a", "@v")
	if got := readFile(t, v, "list"); got != "v0.2.0\n" {
		t.Errorf("list = %q", got)
	}
	wantInfo := `{"Version":"v0.2.0","Time":"2026-03-04T04:06:07Z"}`
	if got := readFile(t, v, "v0.2.0.info"); got != wantInfo {
		t.Errorf("info = %q, want %q", got, wantInfo)
	}
	var parsed struct{ Version, Time string }
	if err := json.Unmarshal([]byte(readFile(t, v, "v0.2.0.info")), &parsed); err != nil {
		t.Errorf("info is not JSON: %v", err)
	}
	if got := readFile(t, v, "v0.2.0.mod"); got != "module "+modA+"\n\ngo 1.22\n" {
		t.Errorf("mod = %q", got)
	}
	var want bytes.Buffer
	if err := ModuleZip(fsys, "libs/a", rel.Path, rel.Version, &want); err != nil {
		t.Fatal(err)
	}
	if got := readFile(t, v, "v0.2.0.zip"); got != want.String() {
		t.Error("zip differs from ModuleZip")
	}
}

func TestSeedProxyEscapesUppercaseVersions(t *testing.T) {
	dir := t.TempDir()
	rel := Planned{Path: modA, Version: "v1.0.0-RC.1", Dir: "libs/a", Time: commitTime, GoMod: goModA}
	if err := SeedProxy(dir, []Planned{rel}, tree()); err != nil {
		t.Fatal(err)
	}
	v := filepath.Join(dir, "example.com", "repo.git", "libs", "a", "@v")
	for _, ext := range []string{".info", ".mod", ".zip"} {
		if _, err := os.Stat(filepath.Join(v, "v1.0.0-!r!c.1"+ext)); err != nil {
			t.Error(err)
		}
	}
	if got := readFile(t, v, "list"); got != "v1.0.0-RC.1\n" {
		t.Errorf("list = %q, want the unescaped version", got)
	}
}

func TestSeedProxyMergesTheListAndIsIdempotent(t *testing.T) {
	dir := t.TempDir()
	v := filepath.Join(dir, "example.com", "repo.git", "libs", "a", "@v")
	if err := os.MkdirAll(v, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(v, "list"), []byte("v0.10.0\nv0.1.0\nv0.2.0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	rels := []Planned{
		{Path: modA, Version: "v0.2.0", Dir: "libs/a", Time: commitTime, GoMod: goModA},
		{Path: modA, Version: "v0.3.0", Dir: "libs/a", Time: commitTime, GoMod: goModA},
	}
	for range 2 {
		if err := SeedProxy(dir, rels, tree()); err != nil {
			t.Fatal(err)
		}
		if got, want := readFile(t, v, "list"), "v0.1.0\nv0.2.0\nv0.3.0\nv0.10.0\n"; got != want {
			t.Errorf("list = %q, want %q", got, want)
		}
	}
}

func TestSeedProxyFails(t *testing.T) {
	tests := []struct {
		name, want string
		rel        Planned
		fsys       fs.FS
		prepare    func(dir string)
	}{
		{"bad module path", "seed proxy with bad path@v0.2.0", Planned{Path: "bad path", Version: "v0.2.0", Dir: "libs/a", GoMod: goModA}, tree(), nil},
		{"bad version", "@bad/version", Planned{Path: modA, Version: "bad/version", Dir: "libs/a", GoMod: goModA}, tree(), nil},
		{"missing go.mod", "no go.mod", Planned{Path: modA, Version: "v0.2.0", Dir: "libs/a"}, tree(), nil},
		{"zip fails", "not canonical", Planned{Path: modA, Version: "v0.2", Dir: "libs/a", GoMod: goModA}, tree(), nil},
		{"unwritable directory", "not a directory", Planned{Path: modA, Version: "v0.2.0", Dir: "libs/a", GoMod: goModA}, tree(), func(dir string) {
			if err := os.WriteFile(filepath.Join(dir, "example.com"), nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}},
		{"unreadable list", "is a directory", Planned{Path: modA, Version: "v0.2.0", Dir: "libs/a", GoMod: goModA}, tree(), func(dir string) {
			mkdir(t, dir, "example.com", "repo.git", "libs", "a", "@v", "list")
		}},
		{"unwritable file", "is a directory", Planned{Path: modA, Version: "v0.2.0", Dir: "libs/a", GoMod: goModA}, tree(), func(dir string) {
			mkdir(t, dir, "example.com", "repo.git", "libs", "a", "@v", "v0.2.0.info")
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			if tt.prepare != nil {
				tt.prepare(dir)
			}
			err := SeedProxy(dir, []Planned{tt.rel}, tt.fsys)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want one containing %q", err, tt.want)
			}
		})
	}
}

func TestSeedProxyFailsWithoutTheProxyDirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "absent")
	rel := Planned{Path: modA, Version: "v0.2.0", Dir: "libs/a", GoMod: goModA}
	err := SeedProxy(dir, []Planned{rel}, tree())
	if err == nil || !strings.HasPrefix(err.Error(), "seed proxy: ") {
		t.Fatalf("err = %v, want a seed proxy error", err)
	}
	if _, statErr := os.Stat(dir); !os.IsNotExist(statErr) {
		t.Errorf("stat %s = %v, want it not to exist", dir, statErr)
	}
}

func TestSeedProxyLeavesTheVersionOutOfTheListWhenAFileFails(t *testing.T) {
	dir := t.TempDir()
	mkdir(t, dir, "example.com", "repo.git", "libs", "a", "@v", "v0.2.0.info")
	rel := Planned{Path: modA, Version: "v0.2.0", Dir: "libs/a", GoMod: goModA}
	if err := SeedProxy(dir, []Planned{rel}, tree()); err == nil {
		t.Fatal("SeedProxy succeeded, want an error")
	}
	list := filepath.Join(dir, "example.com", "repo.git", "libs", "a", "@v", "list")
	if data, err := os.ReadFile(list); err == nil && strings.Contains(string(data), "v0.2.0") {
		t.Errorf("list = %q, want it not to name v0.2.0", data)
	}
}

// TestSeedProxyServesTheGoModAsGitStoresIt checks that the seeded .mod holds the raw blob
// even where .gitattributes makes the archive's go.mod differ, so its hash is the modHash
// that Hashes returns for the blob.
func TestSeedProxyServesTheGoModAsGitStoresIt(t *testing.T) {
	r := gittest.NewRepo(t)
	r.Write(".gitattributes", "go.mod text eol=crlf\n")
	r.Write("go.mod", "module "+modA+"\n\ngo 1.22\n")
	r.Write("a.go", "package a\n")
	r.Commit("feat: module", ".")
	fsys, err := Archive(r.Path(), "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := r.Git().ShowFile("HEAD", "go.mod")
	if err != nil {
		t.Fatal(err)
	}
	archived, err := fs.ReadFile(fsys, "go.mod")
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(raw, archived) {
		t.Fatal("the archive's go.mod equals the raw blob, so the attribute has no effect")
	}
	dir := t.TempDir()
	rel := Planned{Path: modA, Version: "v0.2.0", Dir: ".", Time: commitTime, GoMod: raw}
	if err := SeedProxy(dir, []Planned{rel}, fsys); err != nil {
		t.Fatal(err)
	}
	v := filepath.Join(dir, "example.com", "repo.git", "libs", "a", "@v")
	zipHash, modHash, err := Hashes(filepath.Join(v, "v0.2.0.zip"), raw)
	if err != nil {
		t.Fatal(err)
	}
	if zipHash == "" {
		t.Error("empty zip hash")
	}
	seeded := func(data []byte) string {
		h, err := dirhash.Hash1([]string{"go.mod"}, func(string) (io.ReadCloser, error) {
			return io.NopCloser(bytes.NewReader(data)), nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	if got := seeded([]byte(readFile(t, v, "v0.2.0.mod"))); got != modHash {
		t.Errorf("seeded .mod hashes to %s, want %s", got, modHash)
	}
	if seeded(archived) == modHash {
		t.Error("the archive's go.mod hashes to the raw blob's hash")
	}
}

func mkdir(t *testing.T, p ...string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(p...), 0o750); err != nil {
		t.Fatal(err)
	}
}

// TestSeededProxyServesTheGoCommand releases libs/a, which no tag names, builds services/b
// against it from a seeded file proxy, and checks that the go.sum lines holding the
// computed hashes are the ones the go command wants: the build passes under -mod=readonly and -mod=mod and
// changes neither go.mod nor go.sum, and the hashes equal those `go mod download` reports.
func TestSeededProxyServesTheGoCommand(t *testing.T) {
	goRun, ok := execGo()
	if !ok {
		t.Skip("no go binary on PATH")
	}
	const (
		pathA = "github.com/example/a"
		pathB = "github.com/example/b"
	)
	goModB := "module " + pathB + "\n\ngo 1.22\n\nrequire " + pathA + " v0.2.0\n"
	r := gittest.NewRepo(t)
	r.Write("libs/a/go.mod", "module "+pathA+"\n\ngo 1.22\n")
	r.Write("libs/a/a.go", "package a\n\nfunc Hello() string { return \"hi\" }\n")
	r.Write("services/b/go.mod", goModB)
	r.Write("services/b/main.go", "package main\n\nimport \"github.com/example/a\"\n\nfunc main() { println(a.Hello()) }\n")
	r.Commit("feat: modules", ".")

	fsys, err := Archive(r.Path(), "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	goModA, err := r.Git().ShowFile("HEAD", "libs/a/go.mod")
	if err != nil {
		t.Fatal(err)
	}
	proxy := t.TempDir()
	if err := SeedProxy(proxy, []Planned{{Path: pathA, Version: "v0.2.0", Dir: "libs/a", Time: commitTime, GoMod: goModA}}, fsys); err != nil {
		t.Fatal(err)
	}

	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "GIT_") {
			env = append(env, kv)
		}
	}
	env = append(env, "GOFLAGS=-modcacherw", "GOENV=off", "GOTOOLCHAIN=local", "GOWORK=off", "GOSUMDB=off",
		"GOPRIVATE=", "GONOPROXY=", "GONOSUMDB=", "GOINSECURE=",
		"GOPROXY=file://"+filepath.ToSlash(proxy), "GOMODCACHE="+t.TempDir())

	out, err := goRun(t.TempDir(), env, "mod", "download", "-json", pathA+"@v0.2.0")
	if err != nil {
		t.Fatalf("go mod download: %v", err)
	}
	var got struct{ Sum, GoModSum string }
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatalf("parse go mod download output %q: %v", out, err)
	}
	zipHash, modHash, err := Hashes(filepath.Join(proxy, "github.com", "example", "a", "@v", "v0.2.0.zip"), goModA)
	if err != nil {
		t.Fatal(err)
	}
	if got.Sum != zipHash || got.GoModSum != modHash {
		t.Errorf("go command records %s %s, Hashes returns %s %s", got.Sum, got.GoModSum, zipHash, modHash)
	}

	consumer := filepath.Join(t.TempDir(), "b")
	mkdir(t, consumer)
	goSum := sumLines(pathA, "v0.2.0", zipHash, modHash)
	for name, data := range map[string]string{
		"go.mod":  goModB,
		"go.sum":  goSum,
		"main.go": "package main\n\nimport \"github.com/example/a\"\n\nfunc main() { println(a.Hello()) }\n",
	} {
		if err := os.WriteFile(filepath.Join(consumer, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, flags := range []string{"-mod=readonly", "-mod=mod"} {
		benv := append(append([]string{}, env...), "GOFLAGS="+flags+" -modcacherw", "GOMODCACHE="+t.TempDir())
		if _, err := goRun(consumer, benv, "build", "./..."); err != nil {
			t.Fatalf("go build with %s: %v", flags, err)
		}
		if g := readFile(t, consumer, "go.mod"); g != goModB {
			t.Errorf("go.mod changed under %s: %q", flags, g)
		}
		if g := readFile(t, consumer, "go.sum"); g != goSum {
			t.Errorf("go.sum changed under %s: %q", flags, g)
		}
	}
}

// TestSeededProxyServesAVanityPathModuleToItsDependent releases hatua.dev/go from go/, a
// directory unrelated to its module path that the monorepo tags as go/vX.Y.Z, and builds
// hatua.dev/runner in runner/ against it with GOWORK=off under -mod=readonly. The proxy is
// keyed by module path and version alone, so neither the directory nor the tag prefix reaches
// what the go command downloads, and go.sum lines holding the computed hashes are the ones it checks.
func TestSeededProxyServesAVanityPathModuleToItsDependent(t *testing.T) {
	goRun, ok := execGo()
	if !ok {
		t.Fatal("the go command is not on PATH")
	}
	const (
		pathGo     = "hatua.dev/go"
		pathRunner = "hatua.dev/runner"
		mainRunner = "package main\n\nimport \"hatua.dev/go\"\n\nfunc main() { println(hatua.Hello()) }\n"
	)
	goModRunner := "module " + pathRunner + "\n\ngo 1.22\n\nrequire " + pathGo + " v0.2.0\n"
	r := gittest.NewRepo(t)
	r.Write("go/go.mod", "module "+pathGo+"\n\ngo 1.22\n")
	r.Write("go/hatua.go", "package hatua\n\nfunc Hello() string { return \"hi\" }\n")
	r.Write("runner/go.mod", goModRunner)
	r.Write("runner/main.go", mainRunner)
	r.Commit("feat: modules", ".")
	r.Tag("go/v0.1.0")
	r.Tag("runner/v0.1.0")

	fsys, err := Archive(r.Path(), "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	goModGo, err := r.Git().ShowFile("HEAD", "go/go.mod")
	if err != nil {
		t.Fatal(err)
	}
	proxy := t.TempDir()
	if err := SeedProxy(proxy, []Planned{{Path: pathGo, Version: "v0.2.0", Dir: "go", Time: commitTime, GoMod: goModGo}}, fsys); err != nil {
		t.Fatal(err)
	}
	zipHash, modHash, err := Hashes(filepath.Join(proxy, "hatua.dev", "go", "@v", "v0.2.0.zip"), goModGo)
	if err != nil {
		t.Fatal(err)
	}

	runner := filepath.Join(t.TempDir(), "runner")
	mkdir(t, runner)
	goSum := sumLines(pathGo, "v0.2.0", zipHash, modHash)
	for name, data := range map[string]string{"go.mod": goModRunner, "go.sum": goSum, "main.go": mainRunner} {
		if err := os.WriteFile(filepath.Join(runner, name), []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "GIT_") {
			env = append(env, kv)
		}
	}
	env = append(env, "GOFLAGS=-mod=readonly -modcacherw", "GOENV=off", "GOTOOLCHAIN=local", "GOWORK=off",
		"GOSUMDB=off", "GOPRIVATE=", "GONOPROXY=", "GONOSUMDB=", "GOINSECURE=",
		"GOPROXY=file://"+filepath.ToSlash(proxy), "GOMODCACHE="+t.TempDir())
	if out, err := goRun(runner, env, "build", "./..."); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	if g := readFile(t, runner, "go.mod"); g != goModRunner {
		t.Errorf("go.mod changed: %q", g)
	}
	if g := readFile(t, runner, "go.sum"); g != goSum {
		t.Errorf("go.sum changed: %q", g)
	}
}

// sumLines is the go.sum of one module version.
func sumLines(modulePath, version, zipHash, modHash string) string {
	return modulePath + " " + version + " " + zipHash + "\n" + modulePath + " " + version + "/go.mod " + modHash + "\n"
}
