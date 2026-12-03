// Package repocmd implements "toleomoja repo sync" and "toleomoja repo check", which keep the
// workflows of a repository's release pipeline in line with its .toleomoja.yaml.
//
// toleomoja renders one managed workflow, .github/workflows/toleomoja.yml, whose content it owns: any
// difference on disk is drift, and sync rewrites it. It also creates two scaffolds,
// toleomoja-build.yml and toleomoja-ship.yml, once: they are the repository's own stages, so toleomoja
// never compares, rewrites or deletes them, and a scaffold that exists has met its contract.
//
// Templates are embedded in the binary. A rendered file depends on .toleomoja.yaml and on the ref the
// running toleomoja pins its reusable workflows at, and on nothing else, so the same configuration
// and release render the same bytes.
package repocmd

import (
	"bytes"
	"embed"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	// text/template, not html/template: the output is YAML, which HTML escaping would corrupt.
	// nosemgrep: go.lang.security.audit.xss.import-text-template.import-text-template
	"text/template"

	specversion "go.vipengele.org/cli/spec/version"
	"go.yaml.in/yaml/v3"
	"golang.org/x/mod/semver"

	"github.com/toleomoja/toleomoja/internal/config"
	"github.com/toleomoja/toleomoja/internal/output"
)

//go:embed templates
var templatesFS embed.FS

const (
	// WorkflowDir is where GitHub reads workflows from.
	WorkflowDir = ".github/workflows"
	// OrchestratorPath is the managed workflow that runs the release pipeline.
	OrchestratorPath = WorkflowDir + "/toleomoja.yml"
	// BuildPath is the scaffold of the build stage.
	BuildPath = WorkflowDir + "/toleomoja-build.yml"
	// ShipPath is the scaffold of the ship stage.
	ShipPath = WorkflowDir + "/toleomoja-ship.yml"
	// Upstream is the repository of toleomoja's reusable workflows and action.
	Upstream = "toleomoja/toleomoja"
	// ManagedMarker opens the first line of every managed file, saying that toleomoja owns it.
	ManagedMarker = "Managed by toleomoja"
	// TokenSecret is the optional repository secret the generated workflow hands plan, tag and
	// announce as their token.
	TokenSecret = "TOLEOMOJA_TOKEN" // #nosec G101 -- the name of a secret, not a credential
	// CodeDevBuild is the error code of a run that must pin toleomoja's reusable workflows at a
	// release while the running toleomoja is not one.
	CodeDevBuild = "dev-build"
)

// Mode is who owns a rendered file's content once it exists.
type Mode string

const (
	// ModeManaged is a file toleomoja owns: any difference from the rendering is drift, and sync
	// rewrites it.
	ModeManaged Mode = "managed"
	// ModeScaffold is a file toleomoja creates once and the repository owns from then on. toleomoja
	// never compares, rewrites or deletes it.
	ModeScaffold Mode = "scaffold"
)

// File is one rendered file.
type File struct {
	// Path is relative to the repository root and slash-separated.
	Path string
	// Content is the rendered bytes. For a scaffold it is the stub written when the file does
	// not exist.
	Content []byte
	Mode    Mode
}

// Input is what the files are rendered from.
type Input struct {
	// Config is the repository's .toleomoja.yaml.
	Config config.Config
	// Version is the version of the running toleomoja, which decides the ref the reusable
	// workflows are pinned at when Config.Pipeline.Source is [config.PipelineSourceRelease].
	Version string
}

// fileSpec is one file toleomoja renders: the single registry rendering and diffing read.
type fileSpec struct {
	path string
	tmpl string
	mode Mode
}

// registry is every file toleomoja renders.
func registry() []fileSpec {
	return []fileSpec{
		{path: OrchestratorPath, tmpl: "templates/toleomoja.yml.tmpl", mode: ModeManaged},
		{path: BuildPath, tmpl: "templates/scaffolds/toleomoja-build.yml.tmpl", mode: ModeScaffold},
		{path: ShipPath, tmpl: "templates/scaffolds/toleomoja-ship.yml.tmpl", mode: ModeScaffold},
	}
}

// templates are the registry's templates, parsed once. Their delimiters are [[ and ]], so the
// ${{ }} of a GitHub Actions expression is literal text.
var templates = func() map[string]*template.Template {
	out := map[string]*template.Template{}
	for _, f := range registry() {
		out[f.tmpl] = template.Must(template.New(lastElem(f.tmpl)).Delims("[[", "]]").ParseFS(templatesFS, f.tmpl))
	}
	return out
}()

// lastElem returns the last element of a slash-separated path.
func lastElem(p string) string {
	return p[strings.LastIndex(p, "/")+1:]
}

// templateData is the view the templates render. Every value interpolated into YAML is already a
// YAML scalar.
type templateData struct {
	Marker        string
	DefaultBranch string
	ReleasePRIf   string
	// Action is the toleomoja action the scaffolds' examples use, and Local reports that it is
	// built from source.
	Action    string
	Local     bool
	ReleasePR job
	Plan      job
	Build     job
	Tag       job
	Ship      job
	Announce  job
}

// job is one job of the generated workflow that calls a reusable workflow.
type job struct {
	Uses        string
	Permissions []entry
	With        []entry
}

// entry is one key of a YAML mapping and its value, a YAML scalar.
type entry struct {
	Key   string
	Value string
}

// Render returns every file of the pipeline in, sorted by path.
func Render(in Input) ([]File, error) {
	data, err := buildData(in)
	if err != nil {
		return nil, err
	}
	var files []File
	for _, f := range registry() {
		content, err := renderFile(templates[f.tmpl], data)
		if err != nil {
			return nil, err
		}
		files = append(files, File{Path: f.path, Content: content, Mode: f.mode})
	}
	slices.SortFunc(files, func(a, b File) int { return strings.Compare(a.Path, b.Path) })
	return files, nil
}

// renderFile renders t with data, ending the output with exactly one newline.
func renderFile(t *template.Template, data any) ([]byte, error) {
	var buf bytes.Buffer
	if err := t.Execute(&buf, data); err != nil {
		return nil, fmt.Errorf("render %s: %w", t.Name(), err)
	}
	return append(bytes.TrimRight(buf.Bytes(), "\n"), '\n'), nil
}

// Pin returns the ref of [Upstream] a repository pins toleomoja's reusable workflows at for the
// running version: the moving major tag (v1, v2, ...) for a release from v1.0.0 on, and the exact
// tag for a v0 release and for every pre-release, because no floating major tag points at either.
// A version that is not a release, such as a development build, is an error with code
// [CodeDevBuild].
func Pin(version string) (string, error) {
	if !specversion.IsRelease(version) {
		return "", &output.Error{Code: CodeDevBuild, Message: fmt.Sprintf(
			"toleomoja %q is not a release, so it has no reusable workflows to pin: run a released toleomoja, or set pipeline.source: %s in %s",
			version, config.PipelineSourceLocal, config.FileName)}
	}
	major := semver.Major(version)
	if major == "v0" || semver.Prerelease(version) != "" {
		return version, nil
	}
	return major, nil
}

// buildData computes the template data of in.
func buildData(in Input) (templateData, error) {
	pl := in.Config.Pipeline
	local := pl.Source == config.PipelineSourceLocal
	var uses func(file string) string
	var source []entry
	action := "./"
	if local {
		uses = func(file string) string { return "./" + WorkflowDir + "/" + file }
		source = []entry{{"toleomoja-ref", "${{ github.sha }}"}, {"version", "source"}}
	} else {
		pin, err := Pin(in.Version)
		if err != nil {
			return templateData{}, err
		}
		uses = func(file string) string { return Upstream + "/" + WorkflowDir + "/" + file + "@" + pin }
		// The reusable workflows check out the action at toleomoja-ref, which must be the ref
		// they run at.
		source = []entry{{"toleomoja-ref", pin}}
		action = Upstream + "@" + pin
	}
	goVersion := []entry{}
	if pl.GoVersion != "" {
		goVersion = append(goVersion, entry{"go-version", pl.GoVersion})
	}
	branch := []entry{{"default-branch", pl.DefaultBranch}}
	stageInputs := []entry{
		{"pending", "${{ needs.plan.outputs.pending }}"},
		{"unfinished", "${{ needs.plan.outputs.unfinished }}"},
	}
	read := map[string]string{"contents": config.PermissionRead}
	write := map[string]string{"contents": config.PermissionWrite}
	call := func(file string, perms map[string]string, with ...[]entry) job {
		return job{Uses: uses(file), Permissions: permissions(perms), With: scalars(slices.Concat(with...))}
	}
	return templateData{
		Marker:        ManagedMarker,
		DefaultBranch: yamlScalar(pl.DefaultBranch),
		ReleasePRIf: yamlScalar("github.event_name == 'pull_request' && github.event.pull_request.head.ref == " +
			exprString(in.Config.Release.Branch) + " && github.event.pull_request.head.repo.full_name == github.repository"),
		Action: action,
		Local:  local,
		ReleasePR: call("release-pr.yml", read, source, goVersion, []entry{
			{"build-command", pl.BuildCommand}, {"test-command", pl.TestCommand},
		}),
		Plan:     call("plan.yml", read, source, branch, goVersion),
		Build:    job{Uses: "./" + BuildPath, Permissions: permissions(pl.Build.Resolved()), With: scalars(stageInputs)},
		Tag:      call("tag.yml", write, source, branch, goVersion),
		Ship:     job{Uses: "./" + ShipPath, Permissions: permissions(pl.Ship.Resolved()), With: scalars(stageInputs)},
		Announce: call("announce.yml", write, source, branch, goVersion),
	}, nil
}

// permissions returns perms as entries sorted by name.
func permissions(perms map[string]string) []entry {
	out := []entry{}
	for _, k := range slices.Sorted(maps.Keys(perms)) {
		out = append(out, entry{k, yamlScalar(perms[k])})
	}
	return out
}

// scalars returns entries with every value as a YAML scalar.
func scalars(entries []entry) []entry {
	out := make([]entry, len(entries))
	for i, e := range entries {
		out[i] = entry{e.Key, yamlScalar(e.Value)}
	}
	return out
}

// exprString returns s as a string literal of a GitHub Actions expression, in single quotes with
// each single quote doubled.
func exprString(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

// yamlScalar returns s as a YAML scalar on one line: plain when YAML reads it back as the same
// string, quoted when it would read as another type, and double-quoted with escapes when YAML
// would spread it over several lines.
func yamlScalar(s string) string {
	// A string always marshals.
	out, _ := yaml.Marshal(s)
	if text := strings.TrimSuffix(string(out), "\n"); !strings.Contains(text, "\n") {
		return text
	}
	// A JSON string is a YAML double-quoted scalar, and a string always marshals.
	q, _ := json.Marshal(s)
	return string(q)
}
