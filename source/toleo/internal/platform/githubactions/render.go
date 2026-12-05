package githubactions

import (
	"bytes"
	"embed"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	// text/template, not html/template: the output is YAML, which HTML escaping would corrupt.
	// nosemgrep: go.lang.security.audit.xss.import-text-template.import-text-template
	"text/template"

	"go.yaml.in/yaml/v3"

	"github.com/pedromvgomes/toleo/internal/pipeline"
	"github.com/pedromvgomes/toleo/internal/platform"
)

//go:embed templates
var templatesFS embed.FS

const (
	// WorkflowDir is where GitHub reads workflows from.
	WorkflowDir = ".github/workflows"
	// ActionDir is the directory of the local action that installs toleo.
	ActionDir = ".github/actions/toleo"
	// WorkflowPath is the managed workflow that runs the release pipeline.
	WorkflowPath = WorkflowDir + "/toleo.yml"
	// ActionPath is the managed action that installs toleo.
	ActionPath = ActionDir + "/action.yml"
	// BuildPath is the scaffold of the build stage.
	BuildPath = WorkflowDir + "/toleo-build.yml"
	// ShipPath is the scaffold of the ship stage.
	ShipPath = WorkflowDir + "/toleo-ship.yml"
	// SourceRepository is the repository whose pipeline builds toleo from source instead of
	// downloading a release.
	SourceRepository = "pedromvgomes/toleo"
)

// Renderer renders the pipeline as the workflows and the action of GitHub Actions.
type Renderer struct{}

var _ platform.Renderer = Renderer{}

// fileSpec is one file Renderer renders: the single registry rendering reads.
type fileSpec struct {
	path string
	tmpl string
	mode platform.Mode
}

// registry is every file the renderer produces.
var registry = []fileSpec{
	{path: WorkflowPath, tmpl: "templates/toleo.yml.tmpl", mode: platform.ModeManaged},
	{path: ActionPath, tmpl: "templates/action.yml.tmpl", mode: platform.ModeManaged},
	{path: BuildPath, tmpl: "templates/scaffolds/toleo-build.yml.tmpl", mode: platform.ModeScaffold},
	{path: ShipPath, tmpl: "templates/scaffolds/toleo-ship.yml.tmpl", mode: platform.ModeScaffold},
}

// templates are the registry's templates, parsed once. Their delimiters are <% and %>, so the
// ${{ }} of a GitHub Actions expression is literal text.
var templates = func() map[string]*template.Template {
	out := map[string]*template.Template{}
	for _, f := range registry {
		name := f.tmpl[strings.LastIndex(f.tmpl, "/")+1:]
		out[f.tmpl] = template.Must(template.New(name).Delims("<%", "%>").ParseFS(templatesFS, f.tmpl))
	}
	return out
}()

// entry is one key of a YAML mapping and its value, a YAML scalar.
type entry struct {
	Key   string
	Value string
}

// moduleData is the view of one module the workflow template renders. Every value
// interpolated into YAML is already a YAML scalar.
type moduleData struct {
	ID            string
	Path          string
	Gate          string
	BuildNeeds    string
	TagNeeds      string
	ShipNeeds     string
	AnnounceNeeds string
}

// templateData is the view the templates render.
type templateData struct {
	Marker        string
	DefaultBranch string
	SigningKey    string
	// Chains is the JSON list of {id, path} of every module, as a YAML scalar.
	Chains  string
	Source  bool
	Build   []entry
	Ship    []entry
	Modules []moduleData
}

// Render returns the files of the pipeline of model, sorted by path. The install action builds
// toleo from source when in names [SourceRepository], and downloads and verifies a release
// otherwise.
func (Renderer) Render(model pipeline.Model, in platform.RenderInput) ([]platform.File, error) {
	data := buildData(model, in)
	files := make([]platform.File, 0, len(registry))
	for _, f := range registry {
		var buf bytes.Buffer
		// The templates and their data are fixed types, so Execute fails only on a template
		// that names a field the data lacks, which every rendering test would show.
		_ = templates[f.tmpl].Execute(&buf, data)
		content := append(bytes.TrimRight(buf.Bytes(), "\n"), '\n')
		files = append(files, platform.File{Path: f.path, Mode: f.mode, Content: content})
	}
	slices.SortFunc(files, func(a, b platform.File) int { return strings.Compare(a.Path, b.Path) })
	return files, nil
}

// chain is one entry of the list the plan step reads.
type chain struct {
	ID   string `json:"id"`
	Path string `json:"path"`
}

func buildData(model pipeline.Model, in platform.RenderInput) templateData {
	chains := make([]chain, len(model.Modules))
	mods := make([]moduleData, len(model.Modules))
	for i, m := range model.Modules {
		chains[i] = chain{ID: m.ID, Path: m.Path}
		gate := "${{ !cancelled() && needs.plan.result == 'success' && !contains(needs.*.result, 'failure') && contains(fromJSON(needs.plan.outputs.modules), " + exprString(m.Path) + ") }}"
		mods[i] = moduleData{
			ID:            m.ID,
			Path:          yamlScalar(m.Path),
			Gate:          yamlScalar(gate),
			BuildNeeds:    needs(m, "", "build"),
			TagNeeds:      needs(m, "build-"+m.ID, "tag"),
			ShipNeeds:     needs(m, "tag-"+m.ID, "ship"),
			AnnounceNeeds: needs(m, "ship-"+m.ID, "announce"),
		}
	}
	// A list of two string fields always marshals.
	list, _ := json.Marshal(chains)
	return templateData{
		Marker:        platform.ManagedMarker,
		DefaultBranch: yamlScalar(model.DefaultBranch),
		SigningKey:    yamlScalar(in.SigningKey),
		Chains:        yamlScalar(string(list)),
		Source:        strings.EqualFold(in.Repository, SourceRepository),
		Build:         permissions(model.Build),
		Ship:          permissions(model.Ship),
		Modules:       mods,
	}
}

// needs returns the needs list, as a YAML flow sequence, of the stage job of m: the plan job,
// the module's own previous stage when it has one, and the same stage of every module m requires.
func needs(m pipeline.Module, previous, stage string) string {
	list := []string{"plan"}
	if previous != "" {
		list = append(list, previous)
	}
	for _, r := range m.Requires {
		list = append(list, stage+"-"+r)
	}
	return "[" + strings.Join(list, ", ") + "]"
}

// permissions returns perms as entries sorted by name, with every value a YAML scalar.
func permissions(perms map[string]string) []entry {
	out := []entry{}
	for _, k := range slices.Sorted(maps.Keys(perms)) {
		out = append(out, entry{k, yamlScalar(perms[k])})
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
