package gosum

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"testing/fstest"

	modzip "golang.org/x/mod/zip"

	"github.com/toleomoja/toleomoja/internal/git"
	"github.com/toleomoja/toleomoja/internal/git/gittest"
)

const modA = "example.com/repo.git/libs/a"

// tree is a repository tree holding libs/a, which carries the zip edge cases and no
// LICENSE of its own, and libs/b, which has its own LICENSE.
func tree() fstest.MapFS {
	return fstest.MapFS{
		"LICENSE":                          {Data: []byte("root licence\n")},
		"libs/other.txt":                   {Data: []byte("outside every module\n")},
		"libs/a/go.mod":                    {Data: []byte("module " + modA + "\n\ngo 1.22\n")},
		"libs/a/a.go":                      {Data: []byte("package a\n")},
		"libs/a/.gitignore":                {Data: []byte("ignored.txt\n")},
		"libs/a/testdata/fixture.txt":      {Data: []byte("fixture\n")},
		"libs/a/vendor/example.com/v/v.go": {Data: []byte("package v\n")},
		"libs/a/nested/go.mod":             {Data: []byte("module " + modA + "/nested\n")},
		"libs/a/nested/n.go":               {Data: []byte("package nested\n")},
		"libs/a/link.go":                   {Data: []byte("a.go"), Mode: fs.ModeSymlink | 0o777},
		"libs/b/go.mod":                    {Data: []byte("module example.com/repo.git/libs/b\n")},
		"libs/b/LICENSE":                   {Data: []byte("b licence\n")},
		"libs/b/b.go":                      {Data: []byte("package b\n")},
	}
}

// zipContents returns each file of a module zip by its name relative to the module root.
func zipContents(t *testing.T, data []byte) map[string]string {
	t.Helper()
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatalf("read zip: %v", err)
	}
	files := map[string]string{}
	for _, f := range zr.File {
		_, rest, _ := strings.Cut(f.Name, "@")
		_, name, _ := strings.Cut(rest, "/")
		rc, err := f.Open()
		if err != nil {
			t.Fatalf("open %s: %v", f.Name, err)
		}
		b, err := io.ReadAll(rc)
		_ = rc.Close()
		if err != nil {
			t.Fatalf("read %s: %v", f.Name, err)
		}
		files[name] = string(b)
	}
	return files
}

func names(files map[string]string) []string {
	var out []string
	for n := range files {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}

func moduleZip(t *testing.T, fsys fs.FS, dir, path string) map[string]string {
	t.Helper()
	var buf bytes.Buffer
	if err := ModuleZip(fsys, dir, path, "v0.2.0", &buf); err != nil {
		t.Fatalf("ModuleZip: %v", err)
	}
	return zipContents(t, buf.Bytes())
}

func TestModuleZipAppliesTheGoCommandsFileRules(t *testing.T) {
	files := moduleZip(t, tree(), "libs/a", modA)
	want := []string{".gitignore", "LICENSE", "a.go", "go.mod", "testdata/fixture.txt"}
	if got := names(files); !reflect.DeepEqual(got, want) {
		t.Fatalf("files = %v, want %v", got, want)
	}
	if files["LICENSE"] != "root licence\n" {
		t.Errorf("LICENSE = %q, want the root licence", files["LICENSE"])
	}
}

func TestModuleZipKeepsTheModulesOwnLicense(t *testing.T) {
	files := moduleZip(t, tree(), "libs/b", "example.com/repo.git/libs/b")
	if got, want := names(files), []string{"LICENSE", "b.go", "go.mod"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("files = %v, want %v", got, want)
	}
	if files["LICENSE"] != "b licence\n" {
		t.Errorf("LICENSE = %q, want the module's own", files["LICENSE"])
	}
}

func TestModuleZipAtTheRootLeavesOutEveryNestedModule(t *testing.T) {
	fsys := tree()
	fsys["go.mod"] = &fstest.MapFile{Data: []byte("module example.com/repo.git\n")}
	files := moduleZip(t, fsys, ".", "example.com/repo.git")
	if got, want := names(files), []string{"LICENSE", "go.mod", "libs/other.txt"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("files = %v, want %v", got, want)
	}
}

// A git archive stores a symlink as an entry holding the link's target, and its fs.FS
// opens that entry without following it, as git cat-file reads the link's blob.
func TestModuleZipReadsASymlinkedRootLicenseAsAFile(t *testing.T) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, f := range []struct {
		name, content string
		mode          fs.FileMode
	}{
		{"LICENSE", "COPYING", fs.ModeSymlink | 0o777},
		{"libs/a/go.mod", "module " + modA + "\n", 0o644},
	} {
		h := &zip.FileHeader{Name: f.name}
		h.SetMode(f.mode)
		w, err := zw.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.WriteString(w, f.content); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatal(err)
	}
	if got := moduleZip(t, zr, "libs/a", modA)["LICENSE"]; got != "COPYING" {
		t.Errorf("LICENSE = %q, want the link's blob", got)
	}
}

func TestModuleZipLeavesOutAnUnusableRootLicense(t *testing.T) {
	tests := map[string]func(fstest.MapFS){
		"absent":    func(m fstest.MapFS) { delete(m, "LICENSE") },
		"directory": func(m fstest.MapFS) { delete(m, "LICENSE"); m["LICENSE/text"] = &fstest.MapFile{} },
		"too large": func(m fstest.MapFS) {
			m["LICENSE"] = &fstest.MapFile{Data: make([]byte, modzip.MaxLICENSE+1)}
		},
	}
	for name, edit := range tests {
		t.Run(name, func(t *testing.T) {
			fsys := tree()
			edit(fsys)
			if _, ok := moduleZip(t, fsys, "libs/a", modA)["LICENSE"]; ok {
				t.Error("zip holds a LICENSE")
			}
		})
	}
}

func TestModuleZipAddsARootLicenseOfTheLargestAllowedSize(t *testing.T) {
	fsys := tree()
	data := bytes.Repeat([]byte("x"), modzip.MaxLICENSE)
	fsys["LICENSE"] = &fstest.MapFile{Data: data}
	if got := moduleZip(t, fsys, "libs/a", modA)["LICENSE"]; got != string(data) {
		t.Errorf("LICENSE holds %d bytes, want %d", len(got), len(data))
	}
}

func TestLicenseFileIsARegularFileOfItsSize(t *testing.T) {
	f := licenseFile([]byte("licence\n"))
	info, err := f.Lstat()
	if err != nil {
		t.Fatal(err)
	}
	if f.Path() != "LICENSE" || info.Name() != "LICENSE" || !info.Mode().IsRegular() || info.Size() != 8 {
		t.Errorf("licenseFile = %s %s %v %d, want LICENSE, a regular file of 8 bytes", f.Path(), info.Name(), info.Mode(), info.Size())
	}
}

// infoErrFS is a tree whose directory entries cannot describe themselves.
type infoErrFS struct{ fstest.MapFS }

func (f infoErrFS) ReadDir(name string) ([]fs.DirEntry, error) {
	entries, err := f.MapFS.ReadDir(name)
	for i, e := range entries {
		entries[i] = infoErrEntry{e}
	}
	return entries, err
}

type infoErrEntry struct{ fs.DirEntry }

func (infoErrEntry) Info() (fs.FileInfo, error) { return nil, errors.New("no info") }

type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, errors.New("disk full") }

func TestModuleZipFails(t *testing.T) {
	tests := []struct {
		name, dir, version, want string
		fsys                     fs.FS
		w                        io.Writer
	}{
		{"missing directory", "libs/z", "v0.2.0", "list module files in libs/z", tree(), io.Discard},
		{"unreadable entry", "libs/a", "v0.2.0", "no info", infoErrFS{tree()}, io.Discard},
		{"invalid version", "libs/a", "v0.2", "not canonical", tree(), io.Discard},
		{"failing writer", "libs/a", "v0.2.0", "disk full", tree(), failWriter{}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ModuleZip(tt.fsys, tt.dir, modA, tt.version, tt.w)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want one containing %q", err, tt.want)
			}
		})
	}
}

func TestHashes(t *testing.T) {
	var buf bytes.Buffer
	if err := ModuleZip(tree(), "libs/a", modA, "v0.2.0", &buf); err != nil {
		t.Fatal(err)
	}
	zipPath := filepath.Join(t.TempDir(), "a.zip")
	if err := os.WriteFile(zipPath, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	zipHash, modHash, err := Hashes(zipPath, []byte("module "+modA+"\n\ngo 1.22\n"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(zipHash, "h1:") {
		t.Errorf("zipHash = %q, want an h1: hash", zipHash)
	}
	// The go command's /go.mod hash for this go.mod.
	if want := "h1:76LDdoSjWCNbL3t2carLfZdbzPsqm7alrE8tRbJzd94="; modHash != want {
		t.Errorf("modHash = %q, want %q", modHash, want)
	}
}

func TestHashesFailsOnAMissingZip(t *testing.T) {
	zipHash, modHash, err := Hashes(filepath.Join(t.TempDir(), "none.zip"), nil)
	if err == nil {
		t.Fatal("err = nil, want one")
	}
	if zipHash != "" || modHash != "" {
		t.Errorf("hashes = %q, %q, want none", zipHash, modHash)
	}
}

// fakeGit answers the commands ArchiveWithRunner runs, recording each one, and fails the
// command whose first argument after any -c pairs is failOn.
type fakeGit struct {
	t       *testing.T
	failOn  string
	initBad func(bare string)
	archive []byte
	calls   []string
	// alternates and attributes are the bare repository's files as git archive saw them.
	alternates, attributes string
}

func (g *fakeGit) run(dir string, args ...string) ([]byte, error) {
	g.calls = append(g.calls, strings.Join(args, " "))
	verb := args[0]
	if verb == "-c" {
		verb = args[4]
	}
	if verb+" "+args[1] == g.failOn || verb == g.failOn {
		return nil, errors.New("git broke")
	}
	switch verb {
	case "rev-parse":
		if args[1] == "--verify" {
			return []byte("c0ffee\n"), nil
		}
		return []byte("/repo/.git\n"), nil
	case "init":
		if g.initBad != nil {
			g.initBad(dir)
			return nil, nil
		}
		if err := os.MkdirAll(filepath.Join(dir, "objects", "info"), 0o750); err != nil {
			g.t.Fatal(err)
		}
		return nil, nil
	case "archive":
		alt, _ := os.ReadFile(filepath.Join(dir, "objects", "info", "alternates"))
		attr, _ := os.ReadFile(filepath.Join(dir, "info", "attributes"))
		g.alternates, g.attributes = string(alt), string(attr)
		return g.archive, nil
	}
	g.t.Fatalf("unexpected git %v", args)
	return nil, nil
}

func archiveOf(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestArchiveWithRunnerArchivesTheCommitInABorrowingBareRepository(t *testing.T) {
	g := &fakeGit{t: t, archive: archiveOf(t, map[string]string{"libs/a/go.mod": "module a\n"})}
	fsys, err := ArchiveWithRunner(g.run, "/repo/sub", "release")
	if err != nil {
		t.Fatal(err)
	}
	if data, err := fs.ReadFile(fsys, "libs/a/go.mod"); err != nil || string(data) != "module a\n" {
		t.Errorf("libs/a/go.mod = %q, %v", data, err)
	}
	want := []string{
		"rev-parse --verify --end-of-options release^{commit}",
		"rev-parse --path-format=absolute --git-common-dir",
		"init -q --bare",
		"-c core.autocrlf=input -c core.eol=lf archive --format=zip --end-of-options c0ffee",
	}
	if !reflect.DeepEqual(g.calls, want) {
		t.Errorf("calls = %q, want %q", g.calls, want)
	}
	if want := filepath.Join("/repo/.git", "objects") + "\n"; g.alternates != want {
		t.Errorf("alternates = %q, want %q", g.alternates, want)
	}
	if g.attributes != archiveAttributes {
		t.Errorf("attributes = %q, want %q", g.attributes, archiveAttributes)
	}
}

func TestArchiveWithRunnerNamesEachPathLiterally(t *testing.T) {
	g := &fakeGit{t: t, archive: archiveOf(t, map[string]string{"libs/a/go.mod": "module a\n"})}
	if _, err := ArchiveWithRunner(g.run, "/repo", "HEAD", "libs/[a]", "LICENSE"); err != nil {
		t.Fatal(err)
	}
	want := "-c core.autocrlf=input -c core.eol=lf archive --format=zip --end-of-options c0ffee :(literal)libs/[a] :(literal)LICENSE"
	if got := g.calls[len(g.calls)-1]; got != want {
		t.Errorf("archive call = %q, want %q", got, want)
	}
}

// TestArchiveOfModulePathsBuildsTheSameModuleZip archives only a module's directory and the
// root LICENSE, and expects the module zip built from it to equal the one built from the
// whole tree: the root's attributes still apply, a nested module is still left out and the
// root LICENSE is still added.
func TestArchiveOfModulePathsBuildsTheSameModuleZip(t *testing.T) {
	r := gittest.NewRepo(t)
	r.Write("LICENSE", "root licence\n")
	r.Write(".gitattributes", "libs/a/crlf.txt text eol=crlf\nlibs/a/ignored.txt export-ignore\n")
	r.Write("libs/other.txt", "outside every module\n")
	r.Write("libs/ab/go.mod", "module example.com/ab\n")
	r.Write("libs/a/go.mod", "module "+modA+"\n")
	r.Write("libs/a/crlf.txt", "one\ntwo\n")
	r.Write("libs/a/ignored.txt", "kept\n")
	r.Write("libs/a/nested/go.mod", "module "+modA+"/nested\n")
	r.Commit("feat: modules", ".")

	full, err := Archive(r.Path(), "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	part, err := ArchiveWithRunner(git.RunGit, r.Path(), "HEAD", "libs/a", "LICENSE")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"libs/other.txt", "libs/ab/go.mod"} {
		if _, err := fs.Stat(part, name); err == nil {
			t.Errorf("%s is in the archive of libs/a and LICENSE", name)
		}
	}
	var want, got bytes.Buffer
	if err := ModuleZip(full, "libs/a", modA, "v0.1.0", &want); err != nil {
		t.Fatal(err)
	}
	if err := ModuleZip(part, "libs/a", modA, "v0.1.0", &got); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got.Bytes(), want.Bytes()) {
		t.Errorf("module zip = %v, want %v", zipContents(t, got.Bytes()), zipContents(t, want.Bytes()))
	}
	if files := zipContents(t, got.Bytes()); files["crlf.txt"] != "one\r\ntwo\r\n" ||
		files["LICENSE"] != "root licence\n" {
		t.Errorf("module zip = %v", files)
	}
}

func TestArchiveWithRunnerFails(t *testing.T) {
	tests := []struct {
		name, failOn, want string
		initBad            func(string)
		archive            []byte
	}{
		{name: "commit", failOn: "rev-parse --verify", want: "git rev-parse --verify"},
		{name: "common dir", failOn: "rev-parse --path-format=absolute", want: "git rev-parse --path-format"},
		{name: "init", failOn: "init", want: "git init"},
		{name: "alternates", initBad: func(string) {}, want: "alternates"},
		{name: "info directory", initBad: func(bare string) {
			_ = os.MkdirAll(filepath.Join(bare, "objects", "info"), 0o750)
			_ = os.WriteFile(filepath.Join(bare, "info"), nil, 0o600)
		}, want: "info"},
		{name: "attributes", initBad: func(bare string) {
			_ = os.MkdirAll(filepath.Join(bare, "objects", "info"), 0o750)
			_ = os.MkdirAll(filepath.Join(bare, "info", "attributes"), 0o750)
		}, want: "attributes"},
		{name: "archive", failOn: "archive", want: "git -c core.autocrlf=input"},
		{name: "unreadable archive", archive: []byte("not a zip"), want: "read git archive of c0ffee"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			g := &fakeGit{t: t, failOn: tt.failOn, initBad: tt.initBad, archive: tt.archive}
			_, err := ArchiveWithRunner(g.run, "/repo", "HEAD")
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want one containing %q", err, tt.want)
			}
		})
	}
}

func TestArchiveWithRunnerFailsWithoutATempDirectory(t *testing.T) {
	t.Setenv("TMPDIR", filepath.Join(t.TempDir(), "missing"))
	g := &fakeGit{t: t}
	if _, err := ArchiveWithRunner(g.run, "/repo", "HEAD"); err == nil {
		t.Fatal("err = nil, want one")
	}
}

// goCommand runs the go binary with args in dir under env and returns its standard output.
type goCommand func(dir string, env []string, args ...string) ([]byte, error)

// execGo returns the goCommand that runs the go binary on PATH, or false when there is none.
func execGo() (goCommand, bool) {
	bin, err := exec.LookPath("go")
	if err != nil {
		return nil, false
	}
	return func(dir string, env []string, args ...string) ([]byte, error) {
		var stdout, stderr bytes.Buffer
		cmd := &exec.Cmd{Path: bin, Args: append([]string{"go"}, args...), Dir: dir, Env: env,
			Stdout: &stdout, Stderr: &stderr}
		if err := cmd.Run(); err != nil {
			return nil, errors.New(err.Error() + ": " + stderr.String())
		}
		return stdout.Bytes(), nil
	}, true
}

// TestHashesMatchWhatTheGoCommandRecords releases libs/a, which carries every zip edge
// case, and libs/b from a real repository, then asks the go command for the hashes it
// records for each through GOPROXY=direct. Each must equal the hashes this package
// computes from the same commit. A change to how the go command builds module zips for a
// git origin fails here.
func TestHashesMatchWhatTheGoCommandRecords(t *testing.T) {
	goRun, ok := execGo()
	if !ok {
		t.Skip("no go binary on PATH")
	}
	const repoPath = "example.com/repo.git"
	r := gittest.NewRepo(t)
	r.Write("LICENSE", "root licence\n")
	r.Write(".gitattributes", "libs/a/export-ignored.txt export-ignore\n"+
		"libs/a/export-subst.txt export-subst\n"+
		"libs/a/crlf.txt text eol=crlf\n")
	r.Write("libs/other.txt", "outside every module\n")
	r.Write("libs/a/go.mod", "module "+repoPath+"/libs/a\n\ngo 1.22\n")
	r.Write("libs/a/a.go", "package a\n")
	r.Write("libs/a/.gitignore", "ignored.txt\n")
	r.Write("libs/a/testdata/fixture.txt", "fixture\n")
	r.Write("libs/a/vendor/example.com/v/v.go", "package v\n")
	r.Write("libs/a/nested/go.mod", "module "+repoPath+"/libs/a/nested\n\ngo 1.22\n")
	r.Write("libs/a/nested/n.go", "package nested\n")
	r.Write("libs/a/export-ignored.txt", "export-ignore\n")
	r.Write("libs/a/export-subst.txt", "commit $Format:%H$\n")
	r.Write("libs/a/crlf.txt", "one\ntwo\n")
	if err := os.Symlink("a.go", filepath.Join(r.Path(), "libs/a/link.go")); err != nil {
		t.Fatal(err)
	}
	r.Write("libs/b/go.mod", "module "+repoPath+"/libs/b\n\ngo 1.22\n")
	r.Write("libs/b/LICENSE", "b licence\n")
	r.Write("libs/b/b.go", "package b\n")
	r.Commit("feat: modules", ".")
	r.Write("libs/a/ignored.txt", "gitignored\n")
	r.Write("libs/a/untracked.txt", "untracked\n")
	r.Tag("libs/a/v0.2.0")
	r.Tag("libs/b/v0.2.0")
	remote := r.AddBareRemote("origin")
	r.Run("push", "-q", "origin", "main", "--tags")

	fsys, err := Archive(r.Path(), "HEAD")
	if err != nil {
		t.Fatal(err)
	}

	work := t.TempDir()
	gitconfig := filepath.Join(work, "gitconfig")
	if err := os.WriteFile(gitconfig, []byte("[protocol \"file\"]\n\tallow = always\n"+
		"[url \"file://"+remote+"\"]\n"+
		"\tinsteadOf = https://"+repoPath+"\n"+
		"\tinsteadOf = https://"+strings.TrimSuffix(repoPath, ".git")+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var env []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "GIT_") {
			env = append(env, kv)
		}
	}
	env = append(env,
		"GIT_CONFIG_GLOBAL="+gitconfig, "GIT_CONFIG_NOSYSTEM=1", "GIT_ALLOW_PROTOCOL=https:file",
		"GOENV=off", "GOTOOLCHAIN=local", "GOWORK=off", "GOFLAGS=-modcacherw",
		"GOPROXY=direct", "GOSUMDB=off", "GOPRIVATE=", "GONOPROXY=", "GONOSUMDB=", "GOINSECURE=",
		"GOMODCACHE="+filepath.Join(work, "modcache"))

	for _, dir := range []string{"libs/a", "libs/b"} {
		t.Run(dir, func(t *testing.T) {
			modPath := repoPath + "/" + dir
			zipPath := filepath.Join(work, strings.ReplaceAll(dir, "/", "-")+".zip")
			var buf bytes.Buffer
			if err := ModuleZip(fsys, dir, modPath, "v0.2.0", &buf); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(zipPath, buf.Bytes(), 0o600); err != nil {
				t.Fatal(err)
			}
			goMod, err := fs.ReadFile(fsys, dir+"/go.mod")
			if err != nil {
				t.Fatal(err)
			}
			zipHash, modHash, err := Hashes(zipPath, goMod)
			if err != nil {
				t.Fatal(err)
			}

			out, err := goRun(work, env, "mod", "download", "-json", modPath+"@v0.2.0")
			if err != nil {
				t.Fatalf("go mod download: %v", err)
			}
			var got struct{ Sum, GoModSum string }
			if err := json.Unmarshal(out, &got); err != nil {
				t.Fatalf("parse go mod download output %q: %v", out, err)
			}
			if got.Sum != zipHash {
				t.Errorf("zip hash = %s, the go command records %s", zipHash, got.Sum)
			}
			if got.GoModSum != modHash {
				t.Errorf("go.mod hash = %s, the go command records %s", modHash, got.GoModSum)
			}
		})
	}
}
