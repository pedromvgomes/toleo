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
	"strings"

	"go.vipengele.org/cli/spec"

	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/git"
	"github.com/pedromvgomes/toleo/internal/language"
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
	// GitHubEnvVar names the file GitHub Actions reads the environment of the
	// following steps from.
	GitHubEnvVar = "GITHUB_ENV"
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

	res.vars = []envVar{}
	for _, g := range language.GroupBy(ws.Modules, func(m *workspace.Module) string { return m.Language() }) {
		stages, err := language.RequireStages(g.Language)
		if err != nil {
			return res, err
		}
		vars, err := stages.Resolve(language.ResolveRequest{
			FS: fsys, Config: cfg, Units: plannedUnits(ws, plan, g.Language), Root: root,
			Getenv: getenv, Dir: ProxyDirFlag.Get(inv), Effects: eff, Deps: d.resolveDeps(),
			Serve: func(s language.Served, dir string) {
				res.Proxy = append(res.Proxy, ProxyVersion{Module: s.Name, Version: s.Version, Dir: s.Dir, Files: s.Files})
				res.ProxyDir = dir
			},
		})
		if err != nil {
			return res, err
		}
		for _, v := range vars {
			res.vars = append(res.vars, envVar{v.Key, v.Value})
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

// plannedUnits returns the modules of plan whose language is lang, in plan order.
func plannedUnits(ws *workspace.Workspace, plan planfile.File, lang string) []language.Unit {
	var out []language.Unit
	for _, rel := range plan.Releases {
		m := ws.Module(rel.Path)
		if m.Language() != lang {
			continue
		}
		u := m.Unit(rel.Version)
		u.Name, u.Level = rel.Module, rel.Level
		out = append(out, u)
	}
	return out
}

// resolveDeps are the process boundaries a language's resolve stage reaches through.
func (d releaseDeps) resolveDeps() language.ResolveDeps {
	return language.ResolveDeps{Run: d.run, MkdirAll: d.mkdirAll, MkdirTemp: d.mkdirTemp, TempDir: d.tempDir, Abs: d.abs}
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
