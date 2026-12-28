package release

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/git"
	"github.com/pedromvgomes/toleo/internal/gosum"
	"github.com/pedromvgomes/toleo/internal/language"
	"github.com/pedromvgomes/toleo/internal/notes"
	"github.com/pedromvgomes/toleo/internal/output"
	"github.com/pedromvgomes/toleo/internal/plan"
	"github.com/pedromvgomes/toleo/internal/planfile"
	"github.com/pedromvgomes/toleo/internal/workspace"
)

const (
	// changelogName is the file in each module directory that carries its release notes.
	changelogName = "CHANGELOG.md"
	// tempSuffix names the file a change is written to before it is renamed into place.
	tempSuffix = ".toleo-tmp"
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

// GuardError reports that a manifest of a releasing module, with its requires pinned to the
// planned versions, is not fit to be tagged. Nothing is written when it is returned.
type GuardError struct {
	Violations []language.Violation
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
	// CreateFile writes data to a new file, and fails when name exists, a symlink included.
	CreateFile(name string, data []byte, perm fs.FileMode) error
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

func (osFiles) CreateFile(name string, data []byte, perm fs.FileMode) error {
	f, err := os.OpenFile(filepath.Clean(name), os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return err
	}
	return fill(f, name, data)
}

// fill writes data to f, the new file at name, and closes it, removing the file when
// either fails.
func fill(f io.WriteCloser, name string, data []byte) error {
	_, err := f.Write(data)
	if err = errors.Join(err, f.Close()); err != nil {
		return errors.Join(err, os.Remove(name))
	}
	return nil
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
// versions, rewrites the hashes of the go.sum lines
// of planned versions that go mod tidy keeps, inserting none, and writes
// [planfile.FileName] with the git tree hash of each released directory and the files the
// release writes outside the modules it releases. The go.sum hashes
// are those of the module zips the go command will build from the release commit, and the
// tree hashes are those of that commit, so both are computed from trees that hold the
// written files, before anything is written.
//
// A file that is a symbolic link, or lies under one, is refused: nothing is written through a
// link. That refusal, a go.mod the guard rejects ([GuardError]) or any failure leaves the working tree as it
// was. Files are written beside their targets and renamed into place only once every one
// is written; a failed rename puts back the files already renamed.
type Writer struct {
	root    string
	fsys    fs.FS
	run     git.Runner
	gorun   language.CmdRunner
	files   files
	fx      output.Effects
	changes []Change
	// Getenv reads the environment the languages' tools run in and TempDir is the CI
	// runner's temporary directory, empty when the run has none.
	Getenv  func(string) string
	TempDir string
}

// NewWriter returns a Writer for the repository whose root directory is root, running git
// through run, running each language's tool through gorun and writing each file as a step of
// fx described as "write <file>". A nil gorun fails every run, and Getenv starts as the
// environment of the process. With an [output.DryRun] nothing is written, and
// [Writer.Changes] still reports every file.
func NewWriter(root string, run git.Runner, gorun language.CmdRunner, fx output.Effects) *Writer {
	if gorun == nil {
		gorun = noTool
	}
	return &Writer{root: root, fsys: os.DirFS(root), run: run, gorun: gorun, files: osFiles{}, fx: fx, Getenv: os.Getenv}
}

// noTool is the runner of a Writer given none: every run fails.
func noTool(context.Context, language.Cmd) ([]byte, error) {
	return nil, errors.New("no runner for the language's tool")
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

// compute returns every change p makes, in the order: changelogs, migrated files, the
// manifests the languages pin, the files they seal, the plan file. A manifest both migrated
// and pinned is one change, and a file that ends as it began is none.
//
// Each language that releases prepares its modules through the stages registered for it:
// it pins the requires of its releasing modules in the migrated tree, which is then
// reloaded as a workspace and judged by every language's guardrails. Then, one language at
// a time in the order of [sealOrder], it seals each of its release levels with the integrity
// data of the level's modules, computed from a commit of a scratch repository that holds the
// data sealed so far.
func (w *Writer) compute(p Prepared) (_ []Change, err error) {
	s := &staging{base: w.fsys, at: map[string]int{}}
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

	// The requires are pinned in the migrated manifests, against the migrated tree, so a
	// migrated module and the requires of its new path are found.
	langs, err := w.prepare(s, p)
	if err != nil {
		return nil, err
	}
	for _, l := range langs {
		changes, err := l.session.Pin(s)
		if err != nil {
			return nil, err
		}
		for _, c := range changes {
			s.add(Change(c))
		}
	}

	ws, err := workspace.Load(s, p.Config)
	if err != nil {
		return nil, err
	}
	tags, err := w.tags(ws)
	if err != nil {
		return nil, err
	}
	var violations []language.Violation
	for _, l := range langs {
		violations = append(violations, l.stages.Check(language.CheckRequest{FS: s, Config: p.Config, Units: l.units, Tags: tags})...)
	}
	if len(violations) > 0 {
		return nil, &GuardError{Violations: violations}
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
	// The files first staged from here on are lock data; those staged before are not.
	manifests := len(s.changes)
	tree := &releaseTree{w: w, s: s, sc: sc, licence: licence}
	for _, l := range sealOrder(langs) {
		if err := l.seal(s, tree); err != nil {
			return nil, err
		}
	}

	commit, err := sc.commit(s.changes)
	if err != nil {
		return nil, err
	}
	f := p.Result.File()
	for i := range f.Releases {
		if f.Releases[i].Tree, err = sc.repo.TreeHash(commit, f.Releases[i].Path); err != nil {
			return nil, err
		}
	}
	if f.Written, err = sc.writtenOutside(ws, f.Releases, commit, s.changes, manifests); err != nil {
		return nil, err
	}
	var data bytes.Buffer
	// Encoding a File into a bytes.Buffer cannot fail: every field is a string, an int or
	// a slice of structs of them.
	_ = planfile.Write(&data, f)
	before, err := s.before(planfile.FileName)
	if err != nil {
		return nil, err
	}
	s.add(Change{File: planfile.FileName, Before: before, After: data.Bytes()})
	// A stage can change a file that a later one puts back, such as a go.sum whose hashes
	// Seal restores. The commits need that change, since the index holds the earlier content.
	return slices.DeleteFunc(s.changes, func(c Change) bool { return bytes.Equal(c.Before, c.After) }), nil
}

// writtenOutside lists the files of changes that belong to no module of releases, with the
// blob each has in commit. The changes from the index manifests on are lockfiles and get no
// blob: a package manager may rewrite one on the release branch.
func (sc *scratch) writtenOutside(ws *workspace.Workspace, releases []planfile.Release, commit string, changes []Change, manifests int) ([]planfile.Written, error) {
	var dirs []string
	for _, m := range ws.Modules {
		dirs = append(dirs, m.Dir)
	}
	var out []planfile.Written
	for i, c := range changes {
		owner := plan.Owner(c.File, dirs)
		if slices.ContainsFunc(releases, func(r planfile.Release) bool { return r.Path == owner }) {
			continue
		}
		w := planfile.Written{Path: c.File}
		if i < manifests {
			var err error
			if w.Blob, err = sc.repo.TreeHash(commit, c.File); err != nil {
				return nil, err
			}
		}
		out = append(out, w)
	}
	return out, nil
}

// preparation is the release of the modules of one language.
type preparation struct {
	stages  language.Stages
	session language.Session
	// units are the language's modules that release, in release order.
	units []language.Unit
}

// sealOrder returns langs with Go last. A Go module's zip can hold any file under its
// directory, so every file another language seals is staged before a Go module is hashed;
// otherwise the go.sum of its dependents holds the hash of a tree no commit has. The levels
// of different languages are independent, since a requirement links modules of one language.
func sealOrder(langs []preparation) []preparation {
	var others, golang []preparation
	for _, l := range langs {
		if l.units[0].Language == config.LanguageGo {
			golang = append(golang, l)
		} else {
			others = append(others, l)
		}
	}
	return append(others, golang...)
}

// seal stages the changes that seal each release level of l, lowest first.
func (l preparation) seal(s *staging, tree language.Tree) error {
	for units := l.units; len(units) > 0; {
		n := 1
		for n < len(units) && units[n].Level == units[0].Level {
			n++
		}
		changes, err := l.session.Seal(units[:n], tree)
		if err != nil {
			return err
		}
		for _, c := range changes {
			s.add(Change(c))
		}
		units = units[n:]
	}
	return nil
}

// prepare starts the preparation of every language that releases a module of p, ordered by
// language.
func (w *Writer) prepare(s *staging, p Prepared) ([]preparation, error) {
	var units []language.Unit
	for _, rel := range p.Result.Releases {
		m := p.Workspace.Module(rel.Dir)
		if m == nil {
			return nil, fmt.Errorf("release %s: not a workspace module", rel.Dir)
		}
		u := m.Unit(rel.Version)
		u.Name, u.Level = rel.Module, rel.Level
		units = append(units, u)
	}
	tracked, err := trackedAt(git.NewWithRunner(w.root, w.run), p.Result.Head)
	if err != nil {
		return nil, err
	}
	var out []preparation
	for _, g := range language.GroupBy(units, func(u language.Unit) string { return u.Language }) {
		stages, err := language.RequireStages(g.Language)
		if err != nil {
			return nil, err
		}
		session, err := stages.Prepare(language.PrepareRequest{FS: s, Config: p.Config, Units: g.Items, Run: w.gorun, Getenv: w.Getenv, TempDir: w.TempDir,
			Files:   func(dir string) ([]string, error) { return w.releaseFiles(s, p.Result.Head, dir) },
			Tracked: tracked})
		if err != nil {
			return nil, err
		}
		out = append(out, preparation{stages: stages, session: session, units: g.Items})
	}
	return out, nil
}

// releaseFiles lists the files under dir that the release commit holds: those head tracks
// plus those staged in s.
func (w *Writer) releaseFiles(s *staging, head, dir string) ([]string, error) {
	files, err := git.NewWithRunner(w.root, w.run).ListTree(head, dir)
	if err != nil {
		return nil, err
	}
	for _, c := range s.changes {
		if dir == "." || strings.HasPrefix(c.File, dir+"/") {
			files = append(files, c.File)
		}
	}
	return files, nil
}

// trackedAt returns the predicate of the files the commit rev tracks.
func trackedAt(g git.Git, rev string) (func(string) bool, error) {
	files, err := g.ListTree(rev, ".")
	if err != nil {
		return nil, err
	}
	set := map[string]bool{}
	for _, f := range files {
		set[f] = true
	}
	return func(path string) bool { return set[path] }, nil
}

// releaseTree is the [language.Tree] of a release: the scratch repository with the staged
// changes.
type releaseTree struct {
	w       *Writer
	s       *staging
	sc      *scratch
	licence bool
}

// Snapshot stages changes, commits everything staged and archives the commit. A module zip
// holds only files under the module's directory and the root LICENSE, so the archive is
// limited to paths and the LICENSE.
func (t *releaseTree) Snapshot(changes []language.Change, paths []string) (language.Snapshot, error) {
	for _, c := range changes {
		t.s.add(Change(c))
	}
	commit, err := t.sc.commit(t.s.changes)
	if err != nil {
		return nil, err
	}
	paths = slices.Clone(paths)
	if t.licence {
		paths = append(paths, rootLicense)
	}
	archive, err := gosum.ArchiveWithRunner(t.w.run, t.sc.dir, commit, paths...)
	if err != nil {
		return nil, err
	}
	return &snapshot{sc: t.sc, commit: commit, archive: archive}, nil
}

// snapshot is a commit of the scratch repository.
type snapshot struct {
	sc      *scratch
	commit  string
	archive fs.FS
}

func (s *snapshot) Archive() fs.FS { return s.archive }

func (s *snapshot) ReadFile(name string) ([]byte, error) {
	return s.sc.repo.ShowFile(s.commit, name)
}

func (s *snapshot) WriteScratch(name string, data []byte) (string, error) {
	file := filepath.Join(s.sc.dir, name)
	return file, s.sc.w.files.WriteFile(file, data, filePerm)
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

// staging is the working tree with the changes computed so far applied. Each file has one
// change, and a file staged again changes in place.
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

// before returns the content of name in the working tree, nil when it does not exist. It
// refuses a name that goes through a symbolic link, whose target it does not read.
func (s *staging) before(name string) ([]byte, error) {
	if err := refuseSymlink(s.base, name); err != nil {
		return nil, err
	}
	data, err := fs.ReadFile(s.base, name)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return data, err
}

// refuseSymlink fails when name, or a directory above it, is a symbolic link in fsys. A link
// can lead outside the checkout, where a release would publish the content it reads and
// overwrite the file it writes. The error names the link and never its target. A name that
// does not exist, or whose directory does not, is accepted.
func refuseSymlink(fsys fs.FS, name string) error {
	parts := strings.Split(name, "/")
	for i := range parts {
		component := path.Join(parts[:i+1]...)
		info, err := fs.Lstat(fsys, component)
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			return fmt.Errorf("%s: %s is a symbolic link, which a release does not write through; replace it with a regular file or directory", name, component)
		}
	}
	return nil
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
	w    *Writer
	dir  string
	repo *git.Exec
	// staged is the content of each file in the index, by name.
	staged map[string][]byte
}

// openScratch creates the scratch repository with base's tree in its index.
func (w *Writer) openScratch(base string) (*scratch, error) {
	out, err := gitIn(w.run, w.root, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return nil, err
	}
	objects := filepath.Join(strings.TrimSpace(string(out)), "objects")
	dir, err := w.files.MkdirTemp("", "toleo-release-")
	if err != nil {
		return nil, err
	}
	sc := &scratch{w: w, dir: dir, repo: git.NewWithRunner(dir, w.run), staged: map[string][]byte{}}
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

// commit stages every change whose content the index does not hold yet, a file staged
// again with new content included, and returns a commit of the index's tree.
func (sc *scratch) commit(changes []Change) (string, error) {
	for _, c := range changes {
		if staged, ok := sc.staged[c.File]; ok && bytes.Equal(staged, c.After) {
			continue
		}
		if err := sc.stage(c); err != nil {
			return "", err
		}
		sc.staged[c.File] = c.After
	}
	tree, err := gitIn(sc.w.run, sc.dir, "write-tree")
	if err != nil {
		return "", err
	}
	out, err := gitIn(sc.w.run, sc.dir, "-c", "user.name=toleo", "-c", "user.email=toleo@localhost",
		"commit-tree", "--no-gpg-sign", "-m", "release", strings.TrimSpace(string(tree)))
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// stage puts c's content in the index at c.File, filtered by the repository's attributes and
// configuration as `git add` would, keeping the mode of a file the index already holds. It
// refuses a file that goes through a symbolic link in the working tree, before its content
// reaches the object store.
func (sc *scratch) stage(c Change) error {
	if err := refuseSymlink(sc.w.fsys, c.File); err != nil {
		return err
	}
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
			// An existing file keeps its permissions, so `git add` records the mode the tree
			// hashes were computed with.
			perm := filePerm
			if info, err := fs.Lstat(w.fsys, c.File); err == nil && c.Before != nil {
				perm = info.Mode().Perm()
			}
			if err := w.files.CreateFile(w.abs(c.File)+tempSuffix, c.After, perm); err != nil {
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
