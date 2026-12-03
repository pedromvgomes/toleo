// Command gosumspike computes go.sum hashes and seeds a file:// module proxy
// for module versions that are not tagged yet. run.sh drives it; it is not
// part of toleomoja.
//
//	gosumspike zip -src dir|vcs|mirror -path P -version V -o out.zip (-dir D | -repo R -rev REV -subdir S)
//	gosumspike sum -path P -version V -zip Z -mod M     prints the two go.sum lines
//	gosumspike seed -proxy D -path P -version V -zip Z -mod M
//	gosumspike ls -zip Z                                 prints the zip's file names, sorted
//	gosumspike cat -zip Z -name F                        prints one file of the zip
package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"golang.org/x/mod/module"
	"golang.org/x/mod/sumdb/dirhash"
	modzip "golang.org/x/mod/zip"
)

func main() {
	if len(os.Args) < 2 {
		fail(fmt.Errorf("usage: gosumspike zip|sum|seed|ls [flags]"))
	}
	var err error
	switch os.Args[1] {
	case "zip":
		err = cmdZip(os.Args[2:])
	case "sum":
		err = cmdSum(os.Args[2:])
	case "seed":
		err = cmdSeed(os.Args[2:])
	case "ls":
		err = cmdLs(os.Args[2:])
	case "cat":
		err = cmdCat(os.Args[2:])
	default:
		err = fmt.Errorf("unknown command %q", os.Args[1])
	}
	if err != nil {
		fail(err)
	}
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "gosumspike:", err)
	os.Exit(1)
}

// cmdZip builds a module zip either from a directory on disk (CreateFromDir)
// or from a git revision (CreateFromVCS, which runs `git archive` the way
// cmd/go does and adds the repository root's LICENSE when the module has none).
func cmdZip(args []string) error {
	fs := flag.NewFlagSet("zip", flag.ExitOnError)
	src := fs.String("src", "mirror", "dir, vcs or mirror")
	path := fs.String("path", "", "module path")
	version := fs.String("version", "", "module version")
	out := fs.String("o", "", "output zip")
	dir := fs.String("dir", "", "module directory (src=dir)")
	repo := fs.String("repo", "", "git worktree root (src=vcs)")
	rev := fs.String("rev", "HEAD", "git revision (src=vcs)")
	subdir := fs.String("subdir", "", "module directory relative to the repo root (src=vcs)")
	_ = fs.Parse(args)

	m := module.Version{Path: *path, Version: *version}
	var buf bytes.Buffer
	var err error
	switch *src {
	case "dir":
		err = modzip.CreateFromDir(&buf, m, *dir)
	case "vcs":
		err = modzip.CreateFromVCS(&buf, m, *repo, *rev, *subdir)
	case "mirror":
		err = createLikeGoCommand(&buf, m, *repo, *rev, *subdir)
	default:
		err = fmt.Errorf("unknown -src %q", *src)
	}
	if err != nil {
		return err
	}
	return os.WriteFile(*out, buf.Bytes(), 0o644)
}

// createLikeGoCommand builds the zip the way cmd/go does for a git origin
// (cmd/go/internal/modfetch/codehost/git.go ReadZip and coderepo.go Zip):
//
//   - `git archive` runs in a bare repository whose info/attributes holds
//     "* -export-subst -export-ignore", so neither attribute alters the files;
//     every other attribute in the tree's .gitattributes (eol, text) applies.
//   - core.autocrlf=input and core.eol=lf, so the output does not depend on
//     the host's line-ending settings.
//   - When the module directory has no LICENSE, the repository root's LICENSE
//     at the same revision is added.
//
// The bare repository borrows the source repository's objects through
// objects/info/alternates, so nothing is copied and the source repository's
// own configuration and attributes play no part.
func createLikeGoCommand(w io.Writer, m module.Version, repoRoot, rev, subdir string) error {
	commit, err := gitOutput(repoRoot, "rev-parse", "--verify", "--end-of-options", rev+"^{commit}")
	if err != nil {
		return err
	}
	commitID := strings.TrimSpace(string(commit))
	objects, err := gitOutput(repoRoot, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return err
	}

	bare, err := os.MkdirTemp("", "gosumspike-mirror-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(bare)
	if _, err := gitOutput(bare, "init", "-q", "--bare", "."); err != nil {
		return err
	}
	alternates := filepath.Join(strings.TrimSpace(string(objects)), "objects") + "\n"
	if err := os.WriteFile(filepath.Join(bare, "objects", "info", "alternates"), []byte(alternates), 0o644); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Join(bare, "info"), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(bare, "info", "attributes"), []byte("\n* -export-subst -export-ignore\n"), 0o644); err != nil {
		return err
	}

	args := []string{"-c", "core.autocrlf=input", "-c", "core.eol=lf", "archive", "--format=zip", "--prefix=prefix/", "--end-of-options", commitID}
	if subdir != "" {
		args = append(args, subdir)
	}
	archive, err := gitOutput(bare, args...)
	if err != nil {
		return err
	}
	zr, err := zip.NewReader(bytes.NewReader(archive), int64(len(archive)))
	if err != nil {
		return err
	}

	prefix := "prefix/"
	if subdir != "" {
		prefix += subdir + "/"
	}
	var files []modzip.File
	haveLICENSE := false
	for _, zf := range zr.File {
		name, ok := strings.CutPrefix(zf.Name, prefix)
		if !ok || name == "" || strings.HasSuffix(name, "/") {
			continue
		}
		files = append(files, archiveFile{name: name, f: zf})
		if name == "LICENSE" {
			haveLICENSE = true
		}
	}
	if !haveLICENSE && subdir != "" {
		if data, err := gitOutput(bare, "cat-file", "blob", commitID+":LICENSE"); err == nil {
			files = append(files, dataFile{name: "LICENSE", data: data})
		}
	}
	return modzip.Create(w, m, files)
}

func gitOutput(dir string, args ...string) ([]byte, error) {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, stderr.String())
	}
	return out, nil
}

// archiveFile is a file inside the `git archive` zip. Its mode comes from
// the archive, so symlinks keep their symlink mode and modzip.Create leaves
// them out, as it does for cmd/go.
type archiveFile struct {
	name string
	f    *zip.File
}

func (f archiveFile) Path() string                 { return f.name }
func (f archiveFile) Lstat() (os.FileInfo, error)  { return f.f.FileInfo(), nil }
func (f archiveFile) Open() (io.ReadCloser, error) { return f.f.Open() }

type dataFile struct {
	name string
	data []byte
}

func (f dataFile) Path() string                 { return f.name }
func (f dataFile) Lstat() (os.FileInfo, error)  { return dataFileInfo{f}, nil }
func (f dataFile) Open() (io.ReadCloser, error) { return io.NopCloser(bytes.NewReader(f.data)), nil }

type dataFileInfo struct{ f dataFile }

func (fi dataFileInfo) Name() string       { return filepath.Base(fi.f.name) }
func (fi dataFileInfo) Size() int64        { return int64(len(fi.f.data)) }
func (fi dataFileInfo) Mode() os.FileMode  { return 0o644 }
func (fi dataFileInfo) ModTime() time.Time { return time.Time{} }
func (fi dataFileInfo) IsDir() bool        { return false }
func (fi dataFileInfo) Sys() any           { return nil }

// goModHash is the `/go.mod` hash cmd/go records: Hash1 over a single file
// named "go.mod" holding the module's go.mod bytes.
func goModHash(data []byte) (string, error) {
	return dirhash.Hash1([]string{"go.mod"}, func(string) (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(data)), nil
	})
}

func cmdSum(args []string) error {
	fs := flag.NewFlagSet("sum", flag.ExitOnError)
	path := fs.String("path", "", "module path")
	version := fs.String("version", "", "module version")
	zipFile := fs.String("zip", "", "module zip")
	modFile := fs.String("mod", "", "module go.mod")
	_ = fs.Parse(args)

	zh, err := dirhash.HashZip(*zipFile, dirhash.DefaultHash)
	if err != nil {
		return err
	}
	data, err := os.ReadFile(*modFile)
	if err != nil {
		return err
	}
	mh, err := goModHash(data)
	if err != nil {
		return err
	}
	fmt.Printf("%s %s %s\n", *path, *version, zh)
	fmt.Printf("%s %s/go.mod %s\n", *path, *version, mh)
	return nil
}

// cmdSeed writes <proxy>/<escaped path>/@v/{list,<v>.info,<v>.mod,<v>.zip},
// the layout GOPROXY=file://<proxy> serves.
func cmdSeed(args []string) error {
	fs := flag.NewFlagSet("seed", flag.ExitOnError)
	proxy := fs.String("proxy", "", "proxy directory")
	path := fs.String("path", "", "module path")
	version := fs.String("version", "", "module version")
	zipFile := fs.String("zip", "", "module zip")
	modFile := fs.String("mod", "", "module go.mod")
	_ = fs.Parse(args)

	ep, err := module.EscapePath(*path)
	if err != nil {
		return err
	}
	ev, err := module.EscapeVersion(*version)
	if err != nil {
		return err
	}
	dir := filepath.Join(*proxy, filepath.FromSlash(ep), "@v")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	info, err := json.Marshal(struct {
		Version string
		Time    time.Time
	}{*version, time.Now().UTC().Truncate(time.Second)})
	if err != nil {
		return err
	}
	mod, err := os.ReadFile(*modFile)
	if err != nil {
		return err
	}
	zipData, err := os.ReadFile(*zipFile)
	if err != nil {
		return err
	}
	list, _ := os.ReadFile(filepath.Join(dir, "list"))
	if !bytes.Contains(list, []byte(*version+"\n")) {
		list = append(list, []byte(*version+"\n")...)
	}
	for name, data := range map[string][]byte{
		"list":       list,
		ev + ".info": info,
		ev + ".mod":  mod,
		ev + ".zip":  zipData,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// cmdCat prints one file of a module zip, named relative to the module root,
// or "(absent)" when the zip does not hold it.
func cmdCat(args []string) error {
	fs := flag.NewFlagSet("cat", flag.ExitOnError)
	zipFile := fs.String("zip", "", "module zip")
	name := fs.String("name", "", "file name relative to the module root")
	_ = fs.Parse(args)

	r, err := zip.OpenReader(*zipFile)
	if err != nil {
		return err
	}
	defer r.Close()
	for _, f := range r.File {
		_, rest, _ := strings.Cut(f.Name, "@")
		if _, n, _ := strings.Cut(rest, "/"); n == *name {
			rc, err := f.Open()
			if err != nil {
				return err
			}
			defer rc.Close()
			// A module zip holds at most MaxZipFile bytes, so no file in one
			// is larger; the cap bounds what a crafted zip can expand to.
			// Reaching EOF first is the normal case.
			if _, err := io.CopyN(os.Stdout, rc, modzip.MaxZipFile); err != nil && err != io.EOF {
				return err
			}
			return nil
		}
	}
	fmt.Print("(absent)")
	return nil
}

func cmdLs(args []string) error {
	fs := flag.NewFlagSet("ls", flag.ExitOnError)
	zipFile := fs.String("zip", "", "module zip")
	_ = fs.Parse(args)

	r, err := zip.OpenReader(*zipFile)
	if err != nil {
		return err
	}
	defer r.Close()
	var names []string
	for _, f := range r.File {
		// Strip the "<module>@<version>/" prefix every entry carries; the
		// module path has slashes of its own, the version has none.
		_, rest, _ := strings.Cut(f.Name, "@")
		_, name, _ := strings.Cut(rest, "/")
		names = append(names, name)
	}
	sort.Strings(names)
	for _, n := range names {
		fmt.Println(n)
	}
	return nil
}
