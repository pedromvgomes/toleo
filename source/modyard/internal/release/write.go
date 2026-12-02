package release

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"golang.org/x/mod/module"

	"github.com/vipengele/modyard/internal/git"
	"github.com/vipengele/modyard/internal/gosum"
	"github.com/vipengele/modyard/internal/guard"
	"github.com/vipengele/modyard/internal/modrewrite"
	"github.com/vipengele/modyard/internal/notes"
	"github.com/vipengele/modyard/internal/output"
	"github.com/vipengele/modyard/internal/planfile"
	"github.com/vipengele/modyard/internal/workspace"
)

const (
	// changelogName is the file in each module directory that carries its release notes.
	changelogName = "CHANGELOG.md"
	// tempSuffix names the file a change is written to before it is renamed into place.
	tempSuffix = ".modyard-tmp"
	// filePerm and dirPerm are the permissions of the files and directories a release creates.
	filePerm fs.FileMode = 0o644
	dirPerm  fs.FileMode = 0o750
	// regularMode is the index mode of a regular file, given to a file the tree does not hold yet.
	regularMode = "100644"
)

// Change is one file a release writes.
type Change struct {
	// File is the path, slash-separated and relative to the repository root.
	File string
	// Before is the file's content in the working tree, nil when the file does not exist.
	// After is the content the release writes.
	Before, After []byte
}

// GuardError reports that a go.mod of a releasing module, with its requires pinned to the
// planned versions, is not fit to be tagged. Nothing is written when it is returned.
type GuardError struct {
	Violations []guard.Violation
}

// Error lists every violation, one per line.
func (e *GuardError) Error() string {
	var b strings.Builder
	b.WriteString("the release is not fit to be tagged:")
	for _, v := range e.Violations {
		fmt.Fprintf(&b, "\n  %s: %s: %s", v.Module, v.ID, v.Detail)
	}
	return b.String()
}

// files is the operating system as a [Writer] uses it. Every path is an OS path.
type files interface {
	WriteFile(name string, data []byte, perm fs.FileMode) error
	Rename(oldpath, newpath string) error
	Remove(name string) error
	Mkdir(name string, perm fs.FileMode) error
	MkdirTemp(dir, pattern string) (string, error)
	RemoveAll(path string) error
}

// osFiles is the files of the operating system.
type osFiles struct{}

func (osFiles) WriteFile(name string, data []byte, perm fs.FileMode) error {
	return os.WriteFile(name, data, perm)
}
func (osFiles) Rename(oldpath, newpath string) error          { return os.Rename(oldpath, newpath) }
func (osFiles) Remove(name string) error                      { return os.Remove(name) }
func (osFiles) Mkdir(name string, perm fs.FileMode) error     { return os.Mkdir(name, perm) }
func (osFiles) MkdirTemp(dir, pattern string) (string, error) { return os.MkdirTemp(dir, pattern) }
func (osFiles) RemoveAll(path string) error                   { return os.RemoveAll(path) }

// Writer applies a [Prepared] release to a repository's working tree. Its Write method is
// a [Deps.Write].
//
// For every release it adds the module's notes to <dir>/CHANGELOG.md, applies the
// major-version migrations, pins the requires of the releasing modules to the planned
// versions, adds the go.sum lines of every planned
// version a releasing module reaches through releasing modules, and writes
// [planfile.FileName] with the git tree hash of each released directory. The go.sum hashes
// are those of the module zips the go command will build from the release commit, and the
// tree hashes are those of that commit, so both are computed from trees that hold the
// written files, before anything is written.
//
// A go.mod the guard rejects ([GuardError]) or any failure leaves the working tree as it
// was. Files are written beside their targets and renamed into place only once every one
// is written; a failed rename puts back the files already renamed.
type Writer struct {
	root    string
	fsys    fs.FS
	run     git.Runner
	files   files
	fx      output.Effects
	changes []Change
}

// NewWriter returns a Writer for the repository whose root directory is root, running git
// through run and writing each file as a step of fx described as "write <file>". With an
// [output.DryRun] nothing is written, and [Writer.Changes] still reports every file.
func NewWriter(root string, run git.Runner, fx output.Effects) *Writer {
	return &Writer{root: root, fsys: os.DirFS(root), run: run, files: osFiles{}, fx: fx}
}

// Changes returns the files the last Write wrote, or would write in a dry run, in the
// order they were computed. It is empty when that Write failed before writing.
func (w *Writer) Changes() []Change {
	return append([]Change(nil), w.changes...)
}

// Write applies p to the working tree. The working tree is assumed to match p.Result.Head,
// as [Prepare] ensures: the go.sum and tree hashes are computed from Head's tree with the
// changes applied.
func (w *Writer) Write(p Prepared) error {
	w.changes = nil
	changes, err := w.compute(p)
	if err != nil {
		return err
	}
	w.changes = changes
	return w.apply(changes)
}

// compute returns every change p makes, in the order: changelogs, migrated files, go.mod
// files, go.sum files, the plan file. A go.mod both migrated and pinned is one change.
func (w *Writer) compute(p Prepared) (_ []Change, err error) {
	s := &staging{base: w.fsys, at: map[string]int{}}
	planned := map[string]string{}
	releasing := map[string]string{}
	for _, rel := range p.Result.Releases {
		planned[rel.Module] = rel.Version
		releasing[rel.Dir] = rel.Version
	}
	for _, rel := range p.Result.Releases {
		name := path.Join(rel.Dir, changelogName)
		before, err := s.before(name)
		if err != nil {
			return nil, err
		}
		s.add(Change{File: name, Before: before, After: prependNotes(before, rel)})
	}
	for _, c := range p.Migrations {
		s.add(Change(c))
	}
	// The requires are pinned in the migrated go.mod files, against the migrated workspace,
	// so a migrated module and the requires of its new path are found.
	// A module the go command cannot fetch has no go.sum lines, so a require of it stays at
	// its version to keep go.mod and go.sum agreeing.
	unpinned := map[string]bool{}
	for _, m := range p.Workspace.Modules {
		if !m.Config.Fetchable {
			unpinned[m.Path] = true
		}
	}
	rewrites, err := modrewrite.Rewrite(s, p.Workspace, planned, unpinned)
	if err != nil {
		return nil, err
	}
	for _, c := range rewrites {
		s.add(Change(c))
	}

	ws, err := workspace.Load(s, p.Config)
	if err != nil {
		return nil, err
	}
	tags, err := w.tags(ws)
	if err != nil {
		return nil, err
	}
	// A require left at the existing version of an unpinned module is not stale, so the
	// module is not judged as releasing.
	for _, m := range p.Workspace.Modules {
		if !m.Config.Fetchable {
			delete(releasing, m.Dir)
		}
	}
	if v := guard.Check(*ws, releasing, tags); len(v) > 0 {
		return nil, &GuardError{Violations: v}
	}

	sc, err := w.openScratch(p.Result.Head)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, w.files.RemoveAll(sc.dir)) }()

	licence, err := sc.hasRootLicense(p.Result.Head)
	if err != nil {
		return nil, err
	}
	required := requiredVersions(ws)
	entries := map[string]gosum.Entry{}
	commit := p.Result.Head
	releases := p.Result.Releases
	for len(releases) > 0 {
		n := 1
		for n < len(releases) && releases[n].Level == releases[0].Level {
			n++
		}
		level := releases[:n]
		releases = releases[n:]
		for _, rel := range level {
			if err := updateSums(s, ws, rel, entries, required); err != nil {
				return nil, err
			}
		}
		if commit, err = sc.commit(s.changes); err != nil {
			return nil, err
		}
		// A module zip holds only files under the module's directory and the root LICENSE,
		// so the archive is limited to those.
		var paths []string
		for _, rel := range level {
			paths = append(paths, rel.Dir)
		}
		if licence {
			paths = append(paths, rootLicense)
		}
		tree, err := gosum.ArchiveWithRunner(w.run, sc.dir, commit, paths...)
		if err != nil {
			return nil, err
		}
		for _, rel := range level {
			// A module the go command cannot fetch has no go.sum lines to compute.
			if !ws.Module(rel.Dir).Config.Fetchable {
				continue
			}
			if entries[rel.Dir], err = sc.entry(tree, commit, rel); err != nil {
				return nil, err
			}
		}
	}

	f := p.Result.File()
	for i := range f.Releases {
		if f.Releases[i].Tree, err = sc.repo.TreeHash(commit, f.Releases[i].Path); err != nil {
			return nil, err
		}
	}
	var plan bytes.Buffer
	// Encoding a File into a bytes.Buffer cannot fail: every field is a string, an int or
	// a slice of structs of them.
	_ = planfile.Write(&plan, f)
	before, err := s.before(planfile.FileName)
	if err != nil {
		return nil, err
	}
	s.add(Change{File: planfile.FileName, Before: before, After: plan.Bytes()})
	return s.changes, nil
}

// prependNotes returns changelog with rel's notes as the section of rel's version.
// notes.Prepend places a section by its version and renders it from its groups, while the
// notes are free text edited by hand, so the section is placed as a heading-only stand-in
// that the notes then replace.
func prependNotes(changelog []byte, rel Release) []byte {
	standIn := notes.Section{Version: rel.Version, Date: "\x00"}
	text := strings.TrimRight(rel.Notes, "\n") + "\n"
	placed := string(notes.Prepend(changelog, standIn))
	return []byte(strings.Replace(placed, standIn.String(), text, 1))
}

// tags returns, per module directory, the versions the module is tagged at.
func (w *Writer) tags(ws *workspace.Workspace) (map[string][]string, error) {
	g := git.NewWithRunner(w.root, w.run)
	out := map[string][]string{}
	for _, m := range ws.Modules {
		found, err := g.Tags(m.Config.TagPrefix)
		if err != nil {
			return nil, err
		}
		for _, t := range found {
			out[m.Dir] = append(out[m.Dir], strings.TrimPrefix(t.Name, m.Config.TagPrefix))
		}
	}
	return out, nil
}

// requiredVersions returns every version of a module that a go.mod of ws requires. A go.sum
// line of a workspace module at any of them is kept, since the module graph of a release
// can reach it through another workspace module.
func requiredVersions(ws *workspace.Workspace) []module.Version {
	var out []module.Version
	for _, m := range ws.Modules {
		for _, r := range m.Requires {
			out = append(out, module.Version{Path: r.Path, Version: r.Version})
		}
	}
	return out
}

// updateSums stages the go.sum of rel with the lines of every planned version rel reaches
// through releasing modules, whose entries are already computed because they sit at lower
// levels. A releasing module's requires of releasing modules are pinned to their planned
// versions, so each of those versions is in its module graph. Lines of the replaced versions
// of those modules are dropped unless a go.mod of ws still requires them.
func updateSums(s *staging, ws *workspace.Workspace, rel Release, entries map[string]gosum.Entry, required []module.Version) error {
	m := ws.Module(rel.Dir)
	if m == nil {
		return fmt.Errorf("release %s: not a workspace module", rel.Dir)
	}
	var reached []gosum.Entry
	var paths []string
	seen := map[string]bool{}
	var walk func(*workspace.Module)
	walk = func(m *workspace.Module) {
		for _, dep := range ws.Dependencies(m) {
			e, ok := entries[dep.Dir]
			if !ok || seen[dep.Dir] {
				continue
			}
			seen[dep.Dir] = true
			reached = append(reached, e)
			paths = append(paths, e.Module)
			walk(dep)
		}
	}
	walk(m)
	if len(reached) == 0 {
		return nil
	}
	name := path.Join(rel.Dir, "go.sum")
	before, err := s.before(name)
	if err != nil {
		return err
	}
	after := gosum.PruneSums(gosum.UpdateSums(before, reached), paths, required)
	s.add(Change{File: name, Before: before, After: after})
	return nil
}

// staging is the working tree with the changes computed so far applied. Each file has one
// change. A file staged again changes in place, which the scratch repository only sees
// when it happens before the scratch's first commit: migrations and pinned requires are
// staged before it, and each go.sum once.
type staging struct {
	base    fs.FS
	changes []Change
	at      map[string]int
}

// Open opens name in the working tree, without the staged changes. [fs.ReadFile] reads
// through ReadFile, which has them.
func (s *staging) Open(name string) (fs.File, error) { return s.base.Open(name) }

// ReadFile returns the staged content of name, or its content in the working tree.
func (s *staging) ReadFile(name string) ([]byte, error) {
	if i, ok := s.at[name]; ok {
		return bytes.Clone(s.changes[i].After), nil
	}
	return fs.ReadFile(s.base, name)
}

// before returns the content of name in the working tree, nil when it does not exist.
func (s *staging) before(name string) ([]byte, error) {
	data, err := fs.ReadFile(s.base, name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return data, err
}

// add stages c, unless it leaves the file as it is. A file already staged keeps its
// working-tree content as Before and takes c's content as After.
func (s *staging) add(c Change) {
	if i, ok := s.at[c.File]; ok {
		s.changes[i].After = c.After
		return
	}
	if bytes.Equal(c.Before, c.After) {
		return
	}
	s.at[c.File] = len(s.changes)
	s.changes = append(s.changes, c)
}

// scratch is a throwaway bare repository that borrows the objects of the repository being
// released. Its index starts as the release's base tree and gains the staged changes, so
// the trees and commits built from it are the release commit's, and nothing of the
// repository's own index, refs or working tree is touched. The blobs of the staged files are
// written to the repository's object store, as `git add` would write them.
type scratch struct {
	w      *Writer
	dir    string
	repo   *git.Exec
	staged int
}

// openScratch creates the scratch repository with base's tree in its index.
func (w *Writer) openScratch(base string) (*scratch, error) {
	out, err := gitIn(w.run, w.root, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return nil, err
	}
	objects := filepath.Join(strings.TrimSpace(string(out)), "objects")
	dir, err := w.files.MkdirTemp("", "modyard-release-")
	if err != nil {
		return nil, err
	}
	sc := &scratch{w: w, dir: dir, repo: git.NewWithRunner(dir, w.run)}
	if err := sc.init(objects, base); err != nil {
		return nil, errors.Join(err, w.files.RemoveAll(dir))
	}
	return sc, nil
}

func (sc *scratch) init(objects, base string) error {
	if _, err := gitIn(sc.w.run, sc.dir, "init", "-q", "--bare"); err != nil {
		return err
	}
	alternates := filepath.Join(sc.dir, "objects", "info", "alternates")
	if err := sc.w.files.WriteFile(alternates, []byte(objects+"\n"), filePerm); err != nil {
		return err
	}
	_, err := gitIn(sc.w.run, sc.dir, "read-tree", "--end-of-options", base)
	return err
}

// commit stages every change not staged yet and returns a commit of the index's tree.
func (sc *scratch) commit(changes []Change) (string, error) {
	for _, c := range changes[sc.staged:] {
		if err := sc.stage(c); err != nil {
			return "", err
		}
		sc.staged++
	}
	tree, err := gitIn(sc.w.run, sc.dir, "write-tree")
	if err != nil {
		return "", err
	}
	out, err := gitIn(sc.w.run, sc.dir, "-c", "user.name=modyard", "-c", "user.email=modyard@localhost",
		"commit-tree", "--no-gpg-sign", "-m", "release", strings.TrimSpace(string(tree)))
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// stage puts c's content in the index at c.File, filtered by the repository's attributes and
// configuration as `git add` would, keeping the mode of a file the index already holds.
func (sc *scratch) stage(c Change) error {
	blob := filepath.Join(sc.dir, "blob")
	if err := sc.w.files.WriteFile(blob, c.After, filePerm); err != nil {
		return err
	}
	sha, err := gitIn(sc.w.run, sc.w.root, "hash-object", "-w", "--path="+c.File, "--", blob)
	if err != nil {
		return err
	}
	out, err := gitIn(sc.w.run, sc.dir, "--literal-pathspecs", "ls-files", "--stage", "--", c.File)
	if err != nil {
		return err
	}
	mode := regularMode
	if f := strings.Fields(string(out)); len(f) > 0 {
		mode = f[0]
	}
	_, err = gitIn(sc.w.run, sc.dir, "update-index", "--add", "--cacheinfo",
		mode+","+strings.TrimSpace(string(sha))+","+c.File)
	return err
}

// rootLicense is the root file a module zip falls back to for a module without a LICENSE.
const rootLicense = "LICENSE"

// hasRootLicense reports whether the tree of rev has an entry at rootLicense. An archive
// limited to a path that names nothing fails, so the path is given only when it exists.
func (sc *scratch) hasRootLicense(rev string) (bool, error) {
	out, err := gitIn(sc.w.run, sc.dir, "ls-tree", "--name-only", "--end-of-options", rev, rootLicense)
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(string(out)) == rootLicense, nil
}

// entry returns the go.sum hashes of rel's planned version as the go command computes them
// from commit, whose archived tree is tree.
func (sc *scratch) entry(tree fs.FS, commit string, rel Release) (gosum.Entry, error) {
	var zip bytes.Buffer
	if err := gosum.ModuleZip(tree, rel.Dir, rel.Module, rel.Version, &zip); err != nil {
		return gosum.Entry{}, err
	}
	zipPath := filepath.Join(sc.dir, "module.zip")
	if err := sc.w.files.WriteFile(zipPath, zip.Bytes(), filePerm); err != nil {
		return gosum.Entry{}, err
	}
	goMod, err := sc.repo.ShowFile(commit, path.Join(rel.Dir, "go.mod"))
	if err != nil {
		return gosum.Entry{}, err
	}
	zipHash, modHash, err := gosum.Hashes(zipPath, goMod)
	if err != nil {
		return gosum.Entry{}, err
	}
	return gosum.Entry{Module: rel.Module, Version: rel.Version, ZipHash: zipHash, ModHash: modHash}, nil
}

// gitIn runs one git command in dir and names its arguments in any failure.
func gitIn(run git.Runner, dir string, args ...string) ([]byte, error) {
	out, err := run(dir, args...)
	if err != nil {
		return nil, fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
	}
	return out, nil
}

// apply writes changes through w.fx: each file is written beside its target, and once every
// one is, all are renamed into place.
func (w *Writer) apply(changes []Change) error {
	var written []Change
	var created []string
	for _, c := range changes {
		err := w.fx.Do("write "+c.File, func() error {
			if c.Before == nil {
				dir := w.abs(path.Dir(c.File))
				switch err := w.files.Mkdir(dir, dirPerm); {
				case err == nil:
					created = append(created, dir)
				case !errors.Is(err, fs.ErrExist):
					return err
				}
			}
			// A file keeps its permissions, so `git add` records the mode the tree hashes
			// were computed with.
			perm := filePerm
			if info, err := fs.Stat(w.fsys, c.File); err == nil && c.Before != nil {
				perm = info.Mode().Perm()
			}
			if err := w.files.WriteFile(w.abs(c.File)+tempSuffix, c.After, perm); err != nil {
				return err
			}
			written = append(written, c)
			return nil
		})
		if err != nil {
			return errors.Join(err, w.discard(written, created))
		}
	}
	for i, c := range written {
		if err := w.files.Rename(w.abs(c.File)+tempSuffix, w.abs(c.File)); err != nil {
			return errors.Join(err, w.restore(written[:i]), w.discard(written[i:], created))
		}
	}
	return nil
}

// discard removes the temporary files of changes, then the directories created for them,
// deepest first.
func (w *Writer) discard(changes []Change, created []string) error {
	var errs []error
	for _, c := range changes {
		errs = append(errs, w.files.Remove(w.abs(c.File)+tempSuffix))
	}
	for i := len(created) - 1; i >= 0; i-- {
		errs = append(errs, w.files.Remove(created[i]))
	}
	return errors.Join(errs...)
}

// restore puts back the working-tree content of changes already renamed into place.
func (w *Writer) restore(changes []Change) error {
	var errs []error
	for _, c := range changes {
		if c.Before == nil {
			errs = append(errs, w.files.Remove(w.abs(c.File)))
		} else {
			errs = append(errs, w.files.WriteFile(w.abs(c.File), c.Before, filePerm))
		}
	}
	return errors.Join(errs...)
}

// abs returns the OS path of name, slash-separated and relative to the repository root.
func (w *Writer) abs(name string) string {
	return filepath.Join(w.root, filepath.FromSlash(name))
}
