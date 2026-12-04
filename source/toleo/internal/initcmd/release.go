package initcmd

import (
	"cmp"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"go.vipengele.org/cli/spec"
	"golang.org/x/mod/module"

	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/git"
	"github.com/pedromvgomes/toleo/internal/gosum"
	"github.com/pedromvgomes/toleo/internal/output"
	"github.com/pedromvgomes/toleo/internal/planfile"
	"github.com/pedromvgomes/toleo/internal/workspace"
)

// ReleaseFlag is the --release flag: prepare the environment in which a module
// builds as its consumers will, against the planned versions of the release
// plan, instead of writing the workspace files.
var ReleaseFlag = spec.BoolFlag("release",
	"set up the environment that builds modules as consumers will: no workspace, planned versions served by a local module proxy")

// ProxyDirFlag is the --proxy-dir flag of --release: the directory seeded as
// the module proxy of the planned versions.
var ProxyDirFlag = spec.StringFlag("proxy-dir",
	"the module proxy directory --release seeds; $RUNNER_TEMP/toleo-proxy when RUNNER_TEMP is set, a new temporary directory otherwise")

// The modes of a --release run, as [ReleaseResult.Mode] reports them. They
// differ from the modes of [Result], so a consumer of the JSON envelope tells
// the two data shapes apart by the mode.
const (
	// ModeRelease seeds the proxy and emits the environment.
	ModeRelease = "release"
	// ModeReleaseDryRun creates nothing and reports the environment and the
	// proxy files a run would produce.
	ModeReleaseDryRun = "release-dry-run"
)

const (
	// CodeUsage is the error code of flags that cannot be acted on together.
	CodeUsage = "usage"
	// CodeInvalidPlan is the error code of a release plan that contradicts the
	// workspace.
	CodeInvalidPlan = "invalid-plan"
	// DefaultGOPROXY is the GOPROXY the planned versions are placed in front
	// of when the environment sets none, the go command's own default.
	DefaultGOPROXY = "https://proxy.golang.org,direct"
	// GitHubEnvVar names the file GitHub Actions reads the environment of the
	// following steps from.
	GitHubEnvVar = "GITHUB_ENV"
	// RunnerTempVar names the temporary directory of a GitHub Actions runner.
	RunnerTempVar = "RUNNER_TEMP"
	// proxyDirName is the proxy directory under RUNNER_TEMP, and the prefix of
	// a temporary one.
	proxyDirName = "toleo-proxy"
)

// ReleaseResult is the data of "toleo init --release" in its JSON envelope.
type ReleaseResult struct {
	// Mode is [ModeRelease] or [ModeReleaseDryRun].
	Mode string `json:"mode"`
	// Env is the environment, by variable: GOWORK always, and GOFLAGS,
	// GOPROXY and GONOSUMDB when the plan has planned versions. GOPROXY is
	// absent in [ModeReleaseDryRun] without --proxy-dir or RUNNER_TEMP: the
	// temporary proxy directory does not exist, so its value is unknown.
	Env map[string]string `json:"env"`
	// GitHubEnv is the file the environment is appended to, absent when
	// GITHUB_ENV is unset.
	GitHubEnv string `json:"github_env,omitempty"`
	// ProxyDir is the module proxy directory, absent when nothing is planned.
	// In [ModeReleaseDryRun] without --proxy-dir or RUNNER_TEMP it is the
	// pattern of the temporary directory a run would create.
	ProxyDir string `json:"proxy_dir,omitempty"`
	// Proxy are the planned versions the proxy serves, in plan order. It is
	// empty, never null, when nothing is planned.
	Proxy []ProxyVersion `json:"proxy"`
	// GoWorkIgnored is true when the repository has a go.work, which
	// GOWORK=off leaves unused.
	GoWorkIgnored bool `json:"go_work_ignored"`

	vars []envVar
}

// ProxyVersion is one planned version the proxy serves.
type ProxyVersion struct {
	// Module is the module path and Version the planned version.
	Module  string `json:"module"`
	Version string `json:"version"`
	// Dir is the module's directory, relative to the repository root.
	Dir string `json:"dir"`
	// Files are the proxy's files for the version, slash-separated and
	// relative to the proxy directory.
	Files []string `json:"files"`
}

// envVar is one variable of the environment, kept in emission order.
type envVar struct{ key, value string }

// releaseDeps are the process boundaries --release crosses.
type releaseDeps struct {
	// run runs git.
	run git.Runner
	// mkdirAll creates a directory and its parents, as os.MkdirAll does.
	mkdirAll func(name string, perm fs.FileMode) error
	// mkdirTemp creates a temporary directory, as os.MkdirTemp does.
	mkdirTemp func(dir, pattern string) (string, error)
	// tempDir is the directory mkdirTemp creates in when given "".
	tempDir func() string
	// abs makes a path absolute, as filepath.Abs does.
	abs func(name string) (string, error)
	// appendFile appends data to the file name, creating it when it does not
	// exist.
	appendFile func(name string, data []byte) error
}

// osReleaseDeps are the process boundaries of the operating system.
func osReleaseDeps() releaseDeps {
	return releaseDeps{
		run:        git.RunGit,
		mkdirAll:   os.MkdirAll,
		mkdirTemp:  os.MkdirTemp,
		tempDir:    os.TempDir,
		abs:        filepath.Abs,
		appendFile: appendFile,
	}
}

// appendFile appends data to name, creating it readable and writable by its
// owner only when it does not exist.
func appendFile(name string, data []byte) error {
	f, err := os.OpenFile(filepath.Clean(name), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	return errors.Join(err, f.Close())
}

// runRelease prepares the release environment of the repository at the
// invocation's working directory and prints the result.
func runRelease(inv *spec.Invocation, d releaseDeps) error {
	p := output.PrinterFor(inv)
	if !ReleaseFlag.Get(inv) {
		return p.PrintError(Name, &output.Error{Code: CodeUsage, Message: "--" + ProxyDirFlag.Name() + " needs --" + ReleaseFlag.Name()})
	}
	res, err := prepareRelease(inv, d, output.EffectsFor(inv))
	if err != nil {
		return p.PrintError(Name, err)
	}
	return p.Print(Name, res, func(w io.Writer) error { return res.human(w, inv.Env.Stderr) })
}

// prepareRelease reads the configuration, the workspace and the release plan,
// seeds the proxy with every planned version through eff and returns the
// environment, appended through eff to the GITHUB_ENV file when that is set.
//
// The planned versions are built from HEAD: the zip from its tree as git
// archives it, the .mod from its go.mod blob and the .info time from its
// commit time. Without a plan, or with a plan releasing nothing, the
// environment is GOWORK=off alone and no proxy is created.
func prepareRelease(inv *spec.Invocation, d releaseDeps, eff output.Effects) (ReleaseResult, error) {
	getenv := func(key string) string {
		v, _ := inv.Env.LookupEnv(key)
		return v
	}
	root := cmp.Or(inv.Env.WorkDir, ".")
	res := ReleaseResult{Mode: ModeRelease, Proxy: []ProxyVersion{}}
	if output.DryRunFlag.Get(inv) {
		res.Mode = ModeReleaseDryRun
	}
	fsys := os.DirFS(root)
	cfg, err := config.Load(fsys)
	if err != nil {
		return res, err
	}
	ws, err := workspace.Load(fsys, cfg)
	if err != nil {
		return res, err
	}
	if _, res.GoWorkIgnored, err = readOptional(fsys, WorkFileName); err != nil {
		return res, err
	}
	plan, err := planfile.Read(fsys)
	switch {
	case planfile.IsNoPlan(err):
	case err != nil:
		return res, err
	default:
		if err := planfile.Validate(plan, ws); err != nil {
			return res, &output.Error{Code: CodeInvalidPlan, Message: fmt.Sprintf("%s: %v", planfile.FileName, err)}
		}
	}

	// The go command does not resolve a module distributed as assets, so no
	// version of it is served.
	plan.Releases = slices.DeleteFunc(plan.Releases, func(rel planfile.Release) bool {
		return ws.Module(rel.Path).Config.Distribution == config.DistributionAssets
	})

	res.vars = []envVar{{"GOWORK", "off"}}
	if len(plan.Releases) > 0 {
		if err := res.seed(root, inv, d, eff, plan, getenv); err != nil {
			return res, err
		}
	}
	res.Env = map[string]string{}
	for _, v := range res.vars {
		res.Env[v.key] = v.value
	}

	file := getenv(GitHubEnvVar)
	if file == "" {
		return res, nil
	}
	res.GitHubEnv = file
	var lines strings.Builder
	keys := make([]string, len(res.vars))
	for i, v := range res.vars {
		if strings.ContainsAny(v.value, "\r\n") {
			return res, fmt.Errorf("%s holds a line break, which %s cannot carry: %q", v.key, GitHubEnvVar, v.value)
		}
		keys[i] = v.key
		fmt.Fprintf(&lines, "%s=%s\n", v.key, v.value)
	}
	err = eff.Do(fmt.Sprintf("append %s to %s", strings.Join(keys, ", "), file), func() error {
		if err := d.appendFile(file, []byte(lines.String())); err != nil {
			return fmt.Errorf("append to %s: %w", file, err)
		}
		return nil
	})
	return res, err
}

// seed creates the proxy directory, seeds it with the planned versions of plan
// and adds GOFLAGS, GOPROXY and GONOSUMDB to the environment.
func (r *ReleaseResult) seed(root string, inv *spec.Invocation, d releaseDeps, eff output.Effects, plan planfile.File, getenv func(string) string) error {
	g := git.NewWithRunner(root, d.run)
	head, err := g.ResolveRev("HEAD")
	if err != nil {
		return err
	}
	planned, err := plannedVersions(g, root, d.run, head, plan)
	if err != nil {
		return err
	}
	var mods, names []string
	for _, p := range planned {
		files, err := proxyFiles(p.Path, p.Version)
		if err != nil {
			return fmt.Errorf("proxy files of %s@%s: %w", p.Path, p.Version, err)
		}
		r.Proxy = append(r.Proxy, ProxyVersion{Module: p.Path, Version: p.Version, Dir: p.Dir, Files: files})
		mods = append(mods, p.Path)
		names = append(names, p.Path+"@"+p.Version)
	}

	target, err := d.proxyDir(ProxyDirFlag.Get(inv), inv.Env.WorkDir, getenv(RunnerTempVar))
	if err != nil {
		return err
	}
	dir := target.dir
	if strings.ContainsAny(dir, ",|") {
		return &output.Error{Code: CodeUsage, Message: fmt.Sprintf("proxy directory %s: a comma or a pipe cannot appear in a GOPROXY entry", dir)}
	}
	created := false
	if err := eff.Do("create "+dir, func() error {
		dir, err = target.create()
		created = err == nil
		return err
	}); err != nil {
		return fmt.Errorf("create proxy directory: %w", err)
	}
	err = eff.Do(fmt.Sprintf("seed %s with %s", dir, strings.Join(names, ", ")), func() error {
		tree, err := gosum.ArchiveWithRunner(d.run, root, head)
		if err != nil {
			return err
		}
		return gosum.SeedProxy(dir, planned, tree)
	})
	if err != nil {
		return err
	}
	r.ProxyDir = dir

	slices.Sort(mods)
	r.vars = append(r.vars, envVar{"GOFLAGS", "-mod=mod"})
	if created || ProxyDirFlag.Get(inv) != "" || getenv(RunnerTempVar) != "" {
		r.vars = append(r.vars, envVar{"GOPROXY", fileURL(dir) + "," + cmp.Or(getenv("GOPROXY"), DefaultGOPROXY)})
	}
	r.vars = append(r.vars, envVar{"GONOSUMDB", strings.Join(slices.Compact(mods), ",")})
	return nil
}

// plannedVersions returns the planned versions of plan as the commit head of
// the repository g at root holds them.
func plannedVersions(g git.Git, root string, run git.Runner, head string, plan planfile.File) ([]gosum.Planned, error) {
	out, err := run(root, "show", "-s", "--format=%ct", "--end-of-options", head)
	if err != nil {
		return nil, fmt.Errorf("commit time of %s: %w", head, err)
	}
	secs, err := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64)
	if err != nil {
		return nil, fmt.Errorf("commit time of %s: %w", head, err)
	}
	at := time.Unix(secs, 0).UTC()
	planned := make([]gosum.Planned, len(plan.Releases))
	for i, rel := range plan.Releases {
		goMod, err := g.ShowFile(head, path.Join(rel.Path, "go.mod"))
		if err != nil {
			return nil, err
		}
		planned[i] = gosum.Planned{Path: rel.Module, Version: rel.Version, Dir: rel.Path, Time: at, GoMod: goMod}
	}
	return planned, nil
}

// proxyTarget is the proxy directory and the function that creates it,
// returning the directory it created.
type proxyTarget struct {
	dir    string
	create func() (string, error)
}

// proxyDir returns the proxy directory. It is flag when that is set, resolved
// against workDir, then <runnerTemp>/toleo-proxy when runnerTemp is set, and
// otherwise a new temporary directory, reported before its creation by its
// pattern.
func (d releaseDeps) proxyDir(flag, workDir, runnerTemp string) (proxyTarget, error) {
	var dir string
	switch {
	case flag != "":
		dir = flag
		if !filepath.IsAbs(dir) {
			var err error
			if dir, err = d.abs(filepath.Join(workDir, dir)); err != nil {
				return proxyTarget{}, fmt.Errorf("proxy directory %s: %w", flag, err)
			}
		}
	case runnerTemp != "":
		dir = filepath.Join(runnerTemp, proxyDirName)
	default:
		return proxyTarget{
			dir:    filepath.Join(d.tempDir(), proxyDirName+"-*"),
			create: func() (string, error) { return d.mkdirTemp("", proxyDirName+"-") },
		}, nil
	}
	return proxyTarget{dir: dir, create: func() (string, error) { return dir, d.mkdirAll(dir, 0o750) }}, nil
}

// proxyFiles returns the files a file-based module proxy serves the module
// path at version from, relative to the proxy directory, in the order
// [gosum.SeedProxy] writes them.
func proxyFiles(path, version string) ([]string, error) {
	escPath, err := module.EscapePath(path)
	if err != nil {
		return nil, err
	}
	escVersion, err := module.EscapeVersion(version)
	if err != nil {
		return nil, err
	}
	at := escPath + "/@v/"
	return []string{at + escVersion + ".info", at + escVersion + ".mod", at + escVersion + ".zip", at + "list"}, nil
}

// fileURL returns the file URL of the absolute directory dir, as GOPROXY takes
// it. A Windows path such as C:\proxy gains the slash that roots it in the URL.
func fileURL(dir string) string {
	p := filepath.ToSlash(dir)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return "file://" + p
}

// shellQuote returns s as a single-quoted POSIX shell word.
func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// human prints the environment to w: as export lines a shell evaluates when
// GITHUB_ENV is unset, and otherwise as the lines given to that file. A dry
// run also lists the proxy files it would write. What is not the environment
// goes to errw, so w stays fit for a shell to evaluate.
func (r ReleaseResult) human(w, errw io.Writer) error {
	dry := r.Mode == ModeReleaseDryRun
	var out, info strings.Builder
	switch r.GitHubEnv {
	case "":
		for _, v := range r.vars {
			fmt.Fprintf(&out, "export %s=%s\n", v.key, shellQuote(v.value))
		}
	default:
		verb := "appended to"
		if dry {
			verb = "to append to"
		}
		fmt.Fprintf(&out, "environment %s %s:\n", verb, r.GitHubEnv)
		for _, v := range r.vars {
			fmt.Fprintf(&out, "  %s=%s\n", v.key, v.value)
		}
	}
	for _, p := range r.Proxy {
		if dry {
			for _, f := range p.Files {
				fmt.Fprintf(&out, "proxy file %s\n", path.Join(filepath.ToSlash(r.ProxyDir), f))
			}
			continue
		}
		fmt.Fprintf(&info, "%s serves %s@%s\n", r.ProxyDir, p.Module, p.Version)
	}
	if r.GoWorkIgnored {
		fmt.Fprintf(&info, "note: %s is ignored because GOWORK=off\n", WorkFileName)
	}
	if _, err := io.WriteString(w, out.String()); err != nil {
		return err
	}
	_, err := io.WriteString(errw, info.String())
	return err
}
