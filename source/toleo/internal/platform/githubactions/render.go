package githubactions

import (
	"bytes"
	"embed"
	"encoding/json"
	"fmt"
	"maps"
	"regexp"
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
	// ValidatePath is the scaffold of the validate stage.
	ValidatePath = WorkflowDir + "/toleo-validate.yml"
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
	{path: ValidatePath, tmpl: "templates/scaffolds/toleo-validate.yml.tmpl", mode: platform.ModeScaffold},
}

// toolchainSetup is the step that installs one toolchain on a runner: the action, the input that
// takes the version, and the other inputs the step sets.
type toolchainSetup struct {
	Name         string
	Uses         string
	VersionInput string
	With         []entry
}

// toolchains maps the name of a toolchain, as a language reports it, to its setup step.
var toolchains = map[string]toolchainSetup{
	"go": {
		Name:         "Go",
		Uses:         "actions/setup-go@d8cbb8045d7f43706b9177cceb36c1f91a6644d5 # v7.1.0",
		VersionInput: "go-version",
		With:         []entry{{"cache", "false"}},
	},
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
	BuildGate     string
	TagGate       string
	ShipGate      string
	AnnounceGate  string
	BuildNeeds    string
	TagNeeds      string
	ShipNeeds     string
	AnnounceNeeds string
	// Toolchain is the setup step of the module's announce job, nil when the module needs none.
	Toolchain *toolchainSetup
}

// cleanupData is the view of the cleanup job the workflow template renders. Every value
// interpolated into YAML is already a YAML scalar.
type cleanupData struct {
	Needs       string
	Gate        string
	Environment string
	ClientID    string
	PrivateKey  string
}

// templateData is the view the templates render.
type templateData struct {
	Marker string
	// Contract is the line every scaffold carries to say which contract it follows.
	Contract      string
	DefaultBranch string
	SigningKey    string
	// Chains is the JSON list of {id, path} of every module, as a YAML scalar.
	Chains  string
	Source  bool
	Build   []entry
	Ship    []entry
	Modules []moduleData
	// Cleanup is the cleanup job, nil when the model names no bot.
	Cleanup *cleanupData
}

// Render returns the files of the pipeline of model, sorted by path. The install action builds
// toleo from source when in names [SourceRepository], and downloads and verifies a release
// otherwise. A module whose toolchain the renderer has no setup for is an error naming it.
func (Renderer) Render(model pipeline.Model, in platform.RenderInput) ([]platform.File, error) {
	data, err := buildData(model, in)
	if err != nil {
		return nil, err
	}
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

func buildData(model pipeline.Model, in platform.RenderInput) (templateData, error) {
	chains := make([]chain, len(model.Modules))
	mods := make([]moduleData, len(model.Modules))
	paths := map[string]string{}
	for _, m := range model.Modules {
		paths[m.ID] = m.Path
	}
	for i, m := range model.Modules {
		chains[i] = chain{ID: m.ID, Path: m.Path}
		var setup *toolchainSetup
		if m.Toolchain != "" {
			s, ok := toolchains[m.Toolchain]
			if !ok {
				return templateData{}, fmt.Errorf("module %s needs the toolchain %q, which the GitHub Actions renderer cannot set up", m.Path, m.Toolchain)
			}
			setup = &s
		}
		// gate is the condition of a stage: the plan succeeded, for every stage after build the
		// module's previous stage succeeded, every requirement the plan lists succeeded at the
		// same stage, no needed job failed, and the plan lists the module. A requirement the plan
		// does not list is skipped at every stage, which is indistinguishable from one whose stage
		// was skipped by its own gate, so the plan decides which of the two a skip is.
		gate := func(prev, stage string) string {
			own := ""
			if prev != "" {
				own = "needs." + prev + "-" + m.ID + ".result == 'success' && "
			}
			for _, r := range m.Requires {
				own += "(needs." + stage + "-" + r + ".result == 'success' || !contains(fromJSON(needs.plan.outputs.modules), " + exprString(paths[r]) + ")) && "
			}
			return "${{ !cancelled() && needs.plan.result == 'success' && " + own + "!contains(needs.*.result, 'failure') && contains(fromJSON(needs.plan.outputs.modules), " + exprString(m.Path) + ") }}"
		}
		mods[i] = moduleData{
			ID:            m.ID,
			Path:          yamlScalar(m.Path),
			BuildGate:     yamlScalar(gate("", "build")),
			TagGate:       yamlScalar(gate("build", "tag")),
			ShipGate:      yamlScalar(gate("tag", "ship")),
			AnnounceGate:  yamlScalar(gate("ship", "announce")),
			BuildNeeds:    needs(m, "", "build"),
			TagNeeds:      needs(m, "build-"+m.ID, "tag"),
			ShipNeeds:     needs(m, "tag-"+m.ID, "ship"),
			AnnounceNeeds: needs(m, "ship-"+m.ID, "announce"),
			Toolchain:     setup,
		}
	}
	cleanup, err := cleanupJob(model)
	if err != nil {
		return templateData{}, err
	}
	// A list of two string fields always marshals.
	list, _ := json.Marshal(chains)
	return templateData{
		Marker:        platform.ManagedMarker,
		Contract:      platform.ContractLine(),
		DefaultBranch: yamlScalar(model.DefaultBranch),
		SigningKey:    yamlScalar(in.SigningKey),
		Chains:        yamlScalar(string(list)),
		Source:        strings.EqualFold(in.Repository, SourceRepository),
		Build:         permissions(model.Build),
		Ship:          permissions(model.Ship),
		Modules:       mods,
		Cleanup:       cleanup,
	}, nil
}

// contextName is a name GitHub accepts for a variable or a secret, which is also one an expression
// reads as `vars.<name>` or `secrets.<name>` without any quoting.
var contextName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// cleanupJob returns the cleanup job of model, nil when the model names no bot. It needs the plan
// and the build, tag, ship and announce job of every module, and runs when the plan succeeded and
// none of them failed or was cancelled. A stage that fails leaves the later stages of its module
// skipped, so only the failed job itself shows it. A module the plan does not list has all its jobs
// skipped, so a run that releases some modules, or none, still cleans up. A variable or secret
// name GitHub would not accept is an error, as is an environment name holding an expression, since
// GitHub evaluates one there.
func cleanupJob(model pipeline.Model) (*cleanupData, error) {
	b := model.Bot
	if b == nil {
		return nil, nil
	}
	for _, name := range []string{b.IDVariable, b.KeySecret} {
		if !contextName.MatchString(name) {
			return nil, fmt.Errorf("the bot names the variable or secret %q, which is not a GitHub variable or secret name", name)
		}
	}
	if strings.Contains(b.Environment, "${{") {
		return nil, fmt.Errorf("the bot names the environment %q, which holds an expression", b.Environment)
	}
	list := []string{"plan"}
	for _, m := range model.Modules {
		for _, stage := range []string{"build", "tag", "ship", "announce"} {
			list = append(list, stage+"-"+m.ID)
		}
	}
	return &cleanupData{
		Needs:       "[" + strings.Join(list, ", ") + "]",
		Gate:        yamlScalar("${{ !cancelled() && needs.plan.result == 'success' && !contains(needs.*.result, 'failure') && !contains(needs.*.result, 'cancelled') }}"),
		Environment: yamlScalar(b.Environment),
		ClientID:    yamlScalar("${{ vars." + b.IDVariable + " }}"),
		PrivateKey:  yamlScalar("${{ secrets." + b.KeySecret + " }}"),
	}, nil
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
