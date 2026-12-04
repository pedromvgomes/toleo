package git

import (
	"bytes"
	"io"
	"io/fs"
	"path"
	"strings"
	"time"
)

// FS is a read-only [fs.FS] over the files of repository g as of rev. A file is read
// with [Git.ShowFile] and a directory is listed with [Git.ListTree], so a revision's
// files are read through git and never from the working tree. A name that is neither
// opens as [fs.ErrNotExist]. Git has no modification times, so ModTime is zero; the
// size of a file is read with the file when its entry's Info is asked for.
func FS(g Git, rev string) fs.FS {
	return revFS{g: g, rev: rev}
}

type revFS struct {
	g   Git
	rev string
}

func (r revFS) Open(name string) (fs.File, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
	}
	if name != "." {
		if data, err := r.g.ShowFile(r.rev, name); err == nil {
			return &revFile{name: path.Base(name), size: int64(len(data)), Reader: bytes.NewReader(data)}, nil
		}
	}
	files, err := r.g.ListTree(r.rev, name)
	if err != nil {
		return nil, &fs.PathError{Op: "open", Path: name, Err: err}
	}
	if len(files) == 0 {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}
	return &revDir{name: path.Base(name), entries: r.children(name, files)}, nil
}

// children turns the files under dir into the entries of dir itself: a file directly in
// it, or the directory holding a deeper one, each once, in name order.
func (r revFS) children(dir string, files []string) []fs.DirEntry {
	prefix := ""
	if dir != "." {
		prefix = dir + "/"
	}
	var entries []fs.DirEntry
	seen := map[string]bool{}
	for _, f := range files {
		rest := strings.TrimPrefix(f, prefix)
		name, _, nested := strings.Cut(rest, "/")
		if seen[name] {
			continue
		}
		seen[name] = true
		entries = append(entries, revEntry{fsys: r, path: prefix + name, info: revInfo{name: name, dir: nested}})
	}
	return entries
}

// revInfo is the [fs.FileInfo] of a file or a directory.
type revInfo struct {
	name string
	size int64
	dir  bool
}

func (i revInfo) Name() string { return i.name }
func (i revInfo) Size() int64  { return i.size }
func (i revInfo) Mode() fs.FileMode {
	if i.dir {
		return fs.ModeDir | 0o555
	}
	return 0o444
}
func (i revInfo) ModTime() time.Time { return time.Time{} }
func (i revInfo) IsDir() bool        { return i.dir }
func (i revInfo) Sys() any           { return nil }

// revEntry is one entry of a directory listing. A file's size is not known until it is
// read, so Info reads it.
type revEntry struct {
	fsys revFS
	path string
	info revInfo
}

func (e revEntry) Name() string      { return e.info.name }
func (e revEntry) IsDir() bool       { return e.info.dir }
func (e revEntry) Type() fs.FileMode { return e.info.Mode().Type() }
func (e revEntry) Info() (fs.FileInfo, error) {
	if e.info.dir {
		return e.info, nil
	}
	data, err := e.fsys.g.ShowFile(e.fsys.rev, e.path)
	if err != nil {
		return nil, &fs.PathError{Op: "stat", Path: e.path, Err: err}
	}
	info := e.info
	info.size = int64(len(data))
	return info, nil
}

// revFile is an opened file.
type revFile struct {
	*bytes.Reader
	name string
	size int64
}

func (f *revFile) Stat() (fs.FileInfo, error) { return revInfo{name: f.name, size: f.size}, nil }
func (f *revFile) Close() error               { return nil }

// revDir is an opened directory.
type revDir struct {
	name    string
	entries []fs.DirEntry
}

func (d *revDir) Stat() (fs.FileInfo, error) { return revInfo{name: d.name, dir: true}, nil }
func (d *revDir) Close() error               { return nil }
func (d *revDir) Read([]byte) (int, error) {
	return 0, &fs.PathError{Op: "read", Path: d.name, Err: fs.ErrInvalid}
}

// ReadDir follows [fs.ReadDirFile]: n <= 0 returns every remaining entry, and n > 0 at
// most n, with io.EOF once none remain.
func (d *revDir) ReadDir(n int) ([]fs.DirEntry, error) {
	if n <= 0 {
		out := d.entries
		d.entries = nil
		return out, nil
	}
	if len(d.entries) == 0 {
		return nil, io.EOF
	}
	n = min(n, len(d.entries))
	out := d.entries[:n]
	d.entries = d.entries[n:]
	return out, nil
}
