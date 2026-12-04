package git_test

import (
	"errors"
	"io"
	"io/fs"
	"reflect"
	"testing"
	"testing/fstest"

	"github.com/pedromvgomes/toleo/internal/git"
	"github.com/pedromvgomes/toleo/internal/git/gittest"
)

// worlds builds the same two-commit history in a Fake and in a real repository, and
// returns each Git with the SHA of the first commit.
func worlds(t *testing.T) map[string]struct {
	g     git.Git
	first string
} {
	t.Helper()
	files := []map[string]string{
		{"libs/a/go.mod": "module a\n", "libs/a/pkg/a.go": "package pkg\n", "README.md": "hello\n"},
		{"libs/a/go.mod": "module a2\n", "libs/b/go.mod": "module b\n"},
	}
	f := gittest.NewFake()
	r := gittest.NewRepo(t)
	var fakeFirst, execFirst string
	for i, step := range files {
		var paths []string
		for p, c := range step {
			paths = append(paths, p)
			r.Write(p, c)
		}
		sha := f.AddCommit("c", "", paths...)
		for p, c := range step {
			f.SetFile(sha, p, []byte(c))
		}
		esha := r.Commit("c", paths...)
		if i == 0 {
			fakeFirst, execFirst = sha, esha
		}
	}
	return map[string]struct {
		g     git.Git
		first string
	}{"fake": {f, fakeFirst}, "exec": {r.Git(), execFirst}}
}

func TestFSIsAFileSystemOverARevision(t *testing.T) {
	for name, w := range worlds(t) {
		t.Run(name, func(t *testing.T) {
			if err := fstest.TestFS(git.FS(w.g, "HEAD"), "README.md", "libs/a/go.mod", "libs/a/pkg/a.go", "libs/b/go.mod"); err != nil {
				t.Error(err)
			}
		})
	}
}

func TestFSReadsTheFilesOfItsRevision(t *testing.T) {
	for name, w := range worlds(t) {
		t.Run(name, func(t *testing.T) {
			head, err := fs.ReadFile(git.FS(w.g, "HEAD"), "libs/a/go.mod")
			if err != nil || string(head) != "module a2\n" {
				t.Errorf("at HEAD: %q, %v", head, err)
			}
			first := git.FS(w.g, w.first)
			old, err := fs.ReadFile(first, "libs/a/go.mod")
			if err != nil || string(old) != "module a\n" {
				t.Errorf("at the first commit: %q, %v", old, err)
			}
			if _, err := fs.Stat(first, "libs/b/go.mod"); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("a file added later: %v, want ErrNotExist", err)
			}
			entries, err := fs.ReadDir(first, "libs")
			if err != nil || len(entries) != 1 || entries[0].Name() != "a" || !entries[0].IsDir() {
				t.Errorf("entries %v, %v", entries, err)
			}
		})
	}
}

func TestFSOpenFailures(t *testing.T) {
	for name, w := range worlds(t) {
		t.Run(name, func(t *testing.T) {
			fsys := git.FS(w.g, "HEAD")
			if _, err := fsys.Open("missing.txt"); !errors.Is(err, fs.ErrNotExist) {
				t.Errorf("missing file: %v, want ErrNotExist", err)
			}
			if _, err := fsys.Open("/abs"); !errors.Is(err, fs.ErrInvalid) {
				t.Errorf("invalid name: %v, want ErrInvalid", err)
			}
			_, err := git.FS(w.g, "nope").Open("README.md")
			if err == nil || errors.Is(err, fs.ErrNotExist) {
				t.Errorf("unknown revision: %v, want an error that is not ErrNotExist", err)
			}
		})
	}
}

func TestFSDirectoryReads(t *testing.T) {
	f := worlds(t)["fake"].g
	d, err := git.FS(f, "HEAD").Open("libs")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = d.Close() }()
	rd := d.(fs.ReadDirFile)
	if n, err := d.Read(make([]byte, 1)); err == nil || n != 0 {
		t.Errorf("Read of a directory = %d, %v, want 0 and an error", n, err)
	}
	first, err := rd.ReadDir(1)
	if err != nil || len(first) != 1 || first[0].Name() != "a" {
		t.Fatalf("first page %v, %v", first, err)
	}
	rest, err := rd.ReadDir(5)
	if err != nil || len(rest) != 1 || rest[0].Name() != "b" {
		t.Fatalf("second page %v, %v", rest, err)
	}
	if _, err := rd.ReadDir(1); err != io.EOF {
		t.Errorf("past the end: %v, want io.EOF", err)
	}
	if all, err := rd.ReadDir(-1); err != nil || len(all) != 0 {
		t.Errorf("ReadDir(-1) after the end: %v, %v", all, err)
	}
	again, err := git.FS(f, "HEAD").Open("libs")
	if err != nil {
		t.Fatal(err)
	}
	if all, err := again.(fs.ReadDirFile).ReadDir(0); err != nil || len(all) != 2 {
		t.Errorf("ReadDir(0) = %v, %v, want every entry", all, err)
	}
	info, err := d.Stat()
	if err != nil || !info.IsDir() || info.Name() != "libs" || info.Mode()&fs.ModeDir == 0 || info.Sys() != nil {
		t.Errorf("Stat = %v, %v", info, err)
	}
}

func TestFSEntryInfoReportsTheFilesSize(t *testing.T) {
	f := worlds(t)["fake"].g.(*gittest.Fake)
	fsys := git.FS(f, "HEAD")
	entries, err := fs.ReadDir(fsys, "libs/a")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range entries {
		info, err := e.Info()
		if err != nil {
			t.Fatal(err)
		}
		got = append(got, e.Name())
		if e.Name() == "go.mod" && (info.Size() != 10 || info.Mode() != 0o444 || e.Type() != 0) {
			t.Errorf("go.mod info %v (mode %v), type %v", info, info.Mode(), e.Type())
		}
		if e.Name() == "pkg" && info.Mode() != fs.ModeDir|0o555 {
			t.Errorf("pkg mode %v", info.Mode())
		}
	}
	if !reflect.DeepEqual(got, []string{"go.mod", "pkg"}) {
		t.Errorf("entries %v", got)
	}

	entries, _ = fs.ReadDir(fsys, "libs/a")
	f.FailNext("ShowFile", errors.New("gone"))
	if _, err := entries[0].Info(); err == nil {
		t.Error("Info succeeded though the file could not be read")
	}
}
