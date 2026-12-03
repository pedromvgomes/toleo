package repocmd

import (
	"bytes"
	"errors"
	"os"
	"path"
	"reflect"
	"slices"
	"strings"
	"testing"
	"text/template"

	"go.yaml.in/yaml/v3"

	"github.com/toleomoja/toleomoja/internal/config"
	"github.com/toleomoja/toleomoja/internal/output"
)

// workflowsDir holds this repository's reusable workflows, relative to this package.
const workflowsDir = "../../../../.github/workflows"

// stringList is a YAML value that is one string or a list of them.
type stringList []string

func (s *stringList) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind == yaml.ScalarNode {
		*s = []string{n.Value}
		return nil
	}
	var l []string
	if err := n.Decode(&l); err != nil {
		return err
	}
	*s = l
	return nil
}

type wfJob struct {
	Needs       stringList        `yaml:"needs"`
	If          string            `yaml:"if"`
	Uses        string            `yaml:"uses"`
	RunsOn      string            `yaml:"runs-on"`
	Permissions map[string]string `yaml:"permissions"`
	With        map[string]string `yaml:"with"`
	Secrets     yaml.Node         `yaml:"secrets"`
	Steps       []map[string]any  `yaml:"steps"`
}

type wfTrigger struct {
	Branches []string `yaml:"branches"`
	Paths    []string `yaml:"paths"`
}

type wfCall struct {
	Inputs  map[string]map[string]any `yaml:"inputs"`
	Secrets map[string]map[string]any `yaml:"secrets"`
}

type wfOn struct {
	PullRequest      *wfTrigger `yaml:"pull_request"`
	Push             *wfTrigger `yaml:"push"`
	WorkflowDispatch yaml.Node  `yaml:"workflow_dispatch"`
	WorkflowCall     *wfCall    `yaml:"workflow_call"`
}

type workflow struct {
	Name        string            `yaml:"name"`
	On          wfOn              `yaml:"on"`
	Permissions map[string]string `yaml:"permissions"`
	Concurrency any               `yaml:"concurrency"`
	Jobs        map[string]wfJob  `yaml:"jobs"`
}

// secrets returns the secrets a job passes by name, or "inherit".
func (j wfJob) secrets(t *testing.T) (map[string]string, bool) {
	t.Helper()
	switch j.Secrets.Kind {
	case 0:
		return nil, false
	case yaml.ScalarNode:
		if j.Secrets.Value != "inherit" {
			t.Fatalf("secrets: %q", j.Secrets.Value)
		}
		return nil, true
	}
	var m map[string]string
	if err := j.Secrets.Decode(&m); err != nil {
		t.Fatal(err)
	}
	return m, false
}

// parseWorkflow decodes a rendered workflow, which holds no key the test types leave out.
func parseWorkflow(t *testing.T, data []byte) workflow {
	t.Helper()
	return decodeWorkflow(t, data, true)
}

// parseCallee decodes a reusable workflow of this repository, keeping only the keys the test
// types name.
func parseCallee(t *testing.T, data []byte) workflow {
	t.Helper()
	return decodeWorkflow(t, data, false)
}

func decodeWorkflow(t *testing.T, data []byte, strict bool) workflow {
	t.Helper()
	var w workflow
	dec := yaml.NewDecoder(bytes.NewReader(data))
	dec.KnownFields(strict)
	if err := dec.Decode(&w); err != nil {
		t.Fatalf("not a workflow: %v\n%s", err, data)
	}
	return w
}

func parseConfig(t *testing.T, text string) config.Config {
	t.Helper()
	cfg, err := config.Parse([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

const minimalConfig = "version: 1\nmodules:\n  - path: .\n"

func render(t *testing.T, cfgText, version string) map[string]File {
	t.Helper()
	files, err := Render(Input{Config: parseConfig(t, cfgText), Version: version})
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]File{}
	for _, f := range files {
		out[f.Path] = f
	}
	return out
}

func orchestrator(t *testing.T, cfgText, version string) workflow {
	t.Helper()
	return parseWorkflow(t, render(t, cfgText, version)[OrchestratorPath].Content)
}

func TestRenderReturnsTheManagedWorkflowAndTwoScaffoldsSortedByPath(t *testing.T) {
	files, err := Render(Input{Config: parseConfig(t, minimalConfig), Version: "v0.1.0"})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, f := range files {
		got = append(got, f.Path+" "+string(f.Mode))
		parseWorkflow(t, f.Content)
		if !bytes.HasSuffix(f.Content, []byte("\n")) || bytes.HasSuffix(f.Content, []byte("\n\n")) {
			t.Errorf("%s does not end with exactly one newline", f.Path)
		}
	}
	want := []string{BuildPath + " scaffold", ShipPath + " scaffold", OrchestratorPath + " managed"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("files = %v, want %v", got, want)
	}
}

func TestRenderIsDeterministic(t *testing.T) {
	const cfg = minimalConfig + "pipeline:\n  stages:\n    ship:\n      permissions:\n        packages: write\n        id-token: write\n        attestations: write\n"
	first := render(t, cfg, "v1.2.3")
	for range 20 {
		again := render(t, cfg, "v1.2.3")
		if !reflect.DeepEqual(first, again) {
			t.Fatal("two renderings of one input differ")
		}
	}
}

func TestManagedWorkflowOpensWithTheMarker(t *testing.T) {
	content := string(render(t, minimalConfig, "v0.1.0")[OrchestratorPath].Content)
	first, _, _ := strings.Cut(content, "\n")
	if want := "# " + ManagedMarker + " — edit .toleomoja.yaml, then run `toleomoja repo sync`."; first != want {
		t.Errorf("first line = %q, want %q", first, want)
	}
	for _, s := range []string{"never make release-pr a required check", TokenSecret, "workflow_dispatch"} {
		if !strings.Contains(strings.ToLower(content), strings.ToLower(s)) {
			t.Errorf("the header does not mention %q", s)
		}
	}
}

func TestScaffoldsStateTheirContract(t *testing.T) {
	files := render(t, minimalConfig, "v0.1.0")
	for _, p := range []string{BuildPath, ShipPath} {
		content := string(files[p].Content)
		if strings.Contains(content, ManagedMarker) {
			t.Errorf("%s carries the managed marker", p)
		}
		stage := strings.TrimSuffix(path.Base(p), ".yml")
		if want := "# " + stage + " — this file is yours.\n# toleomoja created it once and will never modify or delete it again.\n"; !strings.HasPrefix(content, want) {
			t.Errorf("%s does not open with %q", p, want)
		}
		w := parseWorkflow(t, files[p].Content)
		if w.On.WorkflowCall == nil {
			t.Fatalf("%s is not a reusable workflow", p)
		}
		for _, in := range []string{"pending", "unfinished"} {
			if w.On.WorkflowCall.Inputs[in]["type"] != "string" || w.On.WorkflowCall.Inputs[in]["default"] != "[]" {
				t.Errorf("%s input %s = %v", p, in, w.On.WorkflowCall.Inputs[in])
			}
		}
		if w.Permissions != nil {
			t.Errorf("%s declares permissions %v, so it would narrow the grant of its caller", p, w.Permissions)
		}
		if len(w.Jobs) != 1 || len(w.Jobs[stage[len("toleomoja-"):]].Steps) != 1 {
			t.Errorf("%s jobs = %v", p, w.Jobs)
		}
	}
	build := string(files[BuildPath].Content)
	for _, s := range []string{"init --release", "toleomoja-assets", "<tag>/<files>", "commit", "without credentials", "uses: " + Upstream + "@v0.1.0"} {
		if !strings.Contains(build, s) {
			t.Errorf("the build scaffold does not mention %q", s)
		}
	}
	ship := string(files[ShipPath].Content)
	for _, s := range []string{"secrets: inherit", "idempotent", "gh release upload", "public only after it succeeds"} {
		if !strings.Contains(ship, s) {
			t.Errorf("the ship scaffold does not mention %q", s)
		}
	}
	local := string(render(t, minimalConfig+"pipeline:\n  source: local\n", "")[BuildPath].Content)
	if !strings.Contains(local, "#   - uses: ./\n#     with:\n#       command: init --release\n#       version: source\n") {
		t.Errorf("the local build scaffold does not build the action from source:\n%s", local)
	}
}

func TestOrchestratorTriggersOnlyOnTheReleasePlan(t *testing.T) {
	w := orchestrator(t, minimalConfig+"pipeline:\n  default_branch: trunk\n", "v0.1.0")
	paths := []string{".toleomoja/release.yaml"}
	if w.Name != "toleomoja" || w.On.PullRequest == nil || !reflect.DeepEqual(w.On.PullRequest.Paths, paths) || w.On.PullRequest.Branches != nil {
		t.Errorf("pull_request = %+v", w.On.PullRequest)
	}
	if w.On.Push == nil || !reflect.DeepEqual(w.On.Push.Paths, paths) || !reflect.DeepEqual(w.On.Push.Branches, []string{"trunk"}) {
		t.Errorf("push = %+v", w.On.Push)
	}
	if w.On.WorkflowDispatch.Kind == 0 {
		t.Error("no workflow_dispatch")
	}
	if len(w.Permissions) != 0 || w.Permissions == nil {
		t.Errorf("workflow permissions = %v, want {}", w.Permissions)
	}
	if w.Concurrency != nil {
		t.Errorf("concurrency = %v, want none", w.Concurrency)
	}
}

func TestOrchestratorJobsFormThePipeline(t *testing.T) {
	w := orchestrator(t, minimalConfig+"release:\n  branch: rel/it's\n", "v0.1.0")
	type shape struct {
		needs   []string
		cond    string
		secrets string
	}
	want := map[string]shape{
		"release-pr": {nil, "github.event_name == 'pull_request' && github.event.pull_request.head.ref == 'rel/it''s' && github.event.pull_request.head.repo.full_name == github.repository", ""},
		"plan":       {nil, "github.event_name != 'pull_request'", "token"},
		"build":      {[]string{"plan"}, "needs.plan.outputs.has-work == 'true'", ""},
		"tag":        {[]string{"plan", "build"}, "needs.build.result == 'success'", "token"},
		"ship":       {[]string{"plan", "tag"}, "needs.tag.result == 'success'", "inherit"},
		"announce":   {[]string{"ship"}, "needs.ship.result == 'success'", "token"},
	}
	if len(w.Jobs) != len(want) {
		t.Errorf("jobs = %v", slices.Sorted(func(yield func(string) bool) {
			for k := range w.Jobs {
				if !yield(k) {
					return
				}
			}
		}))
	}
	for name, s := range want {
		j, ok := w.Jobs[name]
		if !ok {
			t.Errorf("no job %s", name)
			continue
		}
		if !slices.Equal(j.Needs, s.needs) {
			t.Errorf("%s needs %v, want %v", name, j.Needs, s.needs)
		}
		if j.If != s.cond {
			t.Errorf("%s if = %q, want %q", name, j.If, s.cond)
		}
		secrets, inherit := j.secrets(t)
		got := ""
		switch {
		case inherit:
			got = "inherit"
		case secrets != nil:
			if secrets["token"] != "${{ secrets."+TokenSecret+" }}" || len(secrets) != 1 {
				t.Errorf("%s secrets = %v", name, secrets)
			}
			got = "token"
		}
		if got != s.secrets {
			t.Errorf("%s secrets = %q, want %q", name, got, s.secrets)
		}
	}
	stage := map[string]string{
		"pending":    "${{ needs.plan.outputs.pending }}",
		"unfinished": "${{ needs.plan.outputs.unfinished }}",
	}
	for _, name := range []string{"build", "ship"} {
		if !reflect.DeepEqual(w.Jobs[name].With, stage) {
			t.Errorf("%s with = %v, want %v", name, w.Jobs[name].With, stage)
		}
	}
	if w.Jobs["build"].Uses != "./"+BuildPath || w.Jobs["ship"].Uses != "./"+ShipPath {
		t.Errorf("stage uses = %q, %q", w.Jobs["build"].Uses, w.Jobs["ship"].Uses)
	}
}

func TestOrchestratorPassesThePipelineSettings(t *testing.T) {
	w := orchestrator(t, minimalConfig+"pipeline:\n  default_branch: trunk\n  go_version: '1.25'\n  build_command: make build\n  test_command: make test\n", "v0.1.0")
	ref := map[string]string{"toleomoja-ref": "v0.1.0"}
	with := func(extra map[string]string) map[string]string {
		out := map[string]string{"go-version": "1.25"}
		for k, v := range ref {
			out[k] = v
		}
		for k, v := range extra {
			out[k] = v
		}
		return out
	}
	want := map[string]map[string]string{
		"release-pr": with(map[string]string{"build-command": "make build", "test-command": "make test"}),
		"plan":       with(map[string]string{"default-branch": "trunk"}),
		"tag":        with(map[string]string{"default-branch": "trunk"}),
		"announce":   with(map[string]string{"default-branch": "trunk"}),
	}
	for name, wantWith := range want {
		if got := w.Jobs[name].With; !reflect.DeepEqual(got, wantWith) {
			t.Errorf("%s with = %v, want %v", name, got, wantWith)
		}
	}

	// Without go_version, the callee's default, the highest go directive, applies.
	w = orchestrator(t, minimalConfig, "v0.1.0")
	for _, name := range []string{"release-pr", "plan", "tag", "announce"} {
		if _, ok := w.Jobs[name].With["go-version"]; ok {
			t.Errorf("%s passes go-version without pipeline.go_version", name)
		}
	}
}

func TestPinFollowsTheMajorFromV1AndTheExactTagBefore(t *testing.T) {
	tests := []struct {
		version, want string
	}{
		{"v0.1.0", "v0.1.0"},
		{"v0.12.3", "v0.12.3"},
		{"v1.2.3", "v1"},
		{"v2.0.0", "v2"},
		// No floating major tag points at a pre-release, so it pins its own tag.
		{"v0.2.0-rc.1", "v0.2.0-rc.1"},
		{"v1.3.0-rc.1", "v1.3.0-rc.1"},
	}
	for _, tc := range tests {
		got, err := Pin(tc.version)
		if err != nil || got != tc.want {
			t.Errorf("Pin(%q) = %q, %v, want %q", tc.version, got, err, tc.want)
		}
	}
}

func TestPinRefusesADevelopmentBuild(t *testing.T) {
	for _, v := range []string{"", "(devel)", "dev", "v1.2.3+dirty", "v0.0.0-20260101000000-0123456789ab", "1.2.3", "v1"} {
		pin, err := Pin(v)
		if pin != "" {
			t.Errorf("Pin(%q) = %q with an error, want no pin", v, pin)
		}
		var coded *output.Error
		if !errors.As(err, &coded) || coded.Code != CodeDevBuild || !strings.Contains(err.Error(), "pipeline.source: local") {
			t.Errorf("Pin(%q) = %v, want a %s error naming pipeline.source", v, err, CodeDevBuild)
		}
	}
	if _, err := Render(Input{Config: parseConfig(t, minimalConfig), Version: "dev"}); err == nil {
		t.Error("Render pinned a development build")
	}
}

func TestReleaseSourceCallsTheUpstreamWorkflowsAtThePin(t *testing.T) {
	for version, pin := range map[string]string{"v0.3.1": "v0.3.1", "v1.4.0": "v1", "v1.5.0-rc.2": "v1.5.0-rc.2"} {
		files := render(t, minimalConfig, version)
		w := parseWorkflow(t, files[OrchestratorPath].Content)
		for name, file := range map[string]string{"release-pr": "release-pr.yml", "plan": "plan.yml", "tag": "tag.yml", "announce": "announce.yml"} {
			j := w.Jobs[name]
			if want := Upstream + "/.github/workflows/" + file + "@" + pin; j.Uses != want {
				t.Errorf("%s: %s uses %q, want %q", version, name, j.Uses, want)
			}
			if j.With["toleomoja-ref"] != pin {
				t.Errorf("%s: %s toleomoja-ref = %q, want %q", version, name, j.With["toleomoja-ref"], pin)
			}
			if _, ok := j.With["version"]; ok {
				t.Errorf("%s: %s sets version", version, name)
			}
		}
		if !strings.Contains(string(files[BuildPath].Content), "uses: "+Upstream+"@"+pin+"\n") {
			t.Errorf("%s: the build scaffold does not use the action at %s", version, pin)
		}
	}
}

func TestLocalSourceCallsThisRepositorysWorkflowsBuiltFromSource(t *testing.T) {
	// A local source needs no release of the running toleomoja.
	w := orchestrator(t, minimalConfig+"pipeline:\n  source: local\n", "(devel)")
	for name, file := range map[string]string{"release-pr": "release-pr.yml", "plan": "plan.yml", "tag": "tag.yml", "announce": "announce.yml"} {
		j := w.Jobs[name]
		if want := "./.github/workflows/" + file; j.Uses != want {
			t.Errorf("%s uses %q, want %q", name, j.Uses, want)
		}
		if j.With["toleomoja-ref"] != "${{ github.sha }}" || j.With["version"] != "source" {
			t.Errorf("%s with = %v", name, j.With)
		}
	}
}

func TestPermissionsAreTheResolvedStagesAndTheCalleesNeeds(t *testing.T) {
	w := orchestrator(t, minimalConfig+"pipeline:\n  stages:\n    build:\n      permissions:\n        packages: read\n    ship:\n      permissions:\n        packages: write\n        id-token: write\n        contents: write\n", "v0.1.0")
	want := map[string]map[string]string{
		"release-pr": {"contents": "read"},
		"plan":       {"contents": "read"},
		"build":      {"contents": "read", "packages": "read"},
		"tag":        {"contents": "write"},
		"ship":       {"contents": "write", "id-token": "write", "packages": "write"},
		"announce":   {"contents": "write"},
	}
	for name, perms := range want {
		if got := w.Jobs[name].Permissions; !reflect.DeepEqual(got, perms) {
			t.Errorf("%s permissions = %v, want %v", name, got, perms)
		}
	}
	content := string(render(t, minimalConfig+"pipeline:\n  stages:\n    ship:\n      permissions:\n        packages: write\n        id-token: write\n", "v0.1.0")[OrchestratorPath].Content)
	if want := "    permissions:\n      contents: read\n      id-token: write\n      packages: write\n"; !strings.Contains(content, want) {
		t.Errorf("the ship permissions are not sorted:\n%s", content)
	}
	if want := "    permissions:\n      contents: read\n    with:\n      pending:"; !strings.Contains(content, want) {
		t.Errorf("the build stage does not hold the baseline alone:\n%s", content)
	}
}

// TestOrchestratorMatchesTheReusableWorkflows holds the generated workflow to the reusable
// workflows of this repository: every workflow it calls exists, every input and secret it passes
// is declared there, and every job grants what the jobs of its callee ask for.
func TestOrchestratorMatchesTheReusableWorkflows(t *testing.T) {
	for _, source := range []string{config.PipelineSourceRelease, config.PipelineSourceLocal} {
		cfg := minimalConfig + "pipeline:\n  source: " + source + "\n  go_version: '1.25'\n  stages:\n    ship:\n      permissions:\n        id-token: write\n"
		files := render(t, cfg, "v0.1.0")
		w := parseWorkflow(t, files[OrchestratorPath].Content)
		for name, j := range w.Jobs {
			file := strings.TrimPrefix(j.Uses, "./")
			file, _, _ = strings.Cut(strings.TrimPrefix(file, Upstream+"/"), "@")
			var data []byte
			if f, ok := files[file]; ok {
				data = f.Content
			} else {
				var err error
				if data, err = os.ReadFile(path.Join(workflowsDir, path.Base(file))); err != nil {
					t.Fatalf("%s: %s calls a workflow this repository lacks: %v", source, name, err)
				}
			}
			callee := parseCallee(t, data)
			if callee.On.WorkflowCall == nil {
				t.Fatalf("%s: %s calls %s, which is not reusable", source, name, file)
			}
			for k := range j.With {
				if _, ok := callee.On.WorkflowCall.Inputs[k]; !ok {
					t.Errorf("%s: %s passes input %s, which %s does not declare", source, name, k, file)
				}
			}
			for k, in := range callee.On.WorkflowCall.Inputs {
				if _, ok := j.With[k]; !ok && in["required"] == true {
					t.Errorf("%s: %s does not pass the required input %s of %s", source, name, k, file)
				}
			}
			secrets, _ := j.secrets(t)
			for k := range secrets {
				if _, ok := callee.On.WorkflowCall.Secrets[k]; !ok {
					t.Errorf("%s: %s passes secret %s, which %s does not declare", source, name, k, file)
				}
			}
			needs := []map[string]string{callee.Permissions}
			for _, cj := range callee.Jobs {
				needs = append(needs, cj.Permissions)
			}
			for _, perms := range needs {
				for k, v := range perms {
					if g := j.Permissions[k]; g != v && g != config.PermissionWrite {
						t.Errorf("%s: %s grants %s: %q, and %s asks for %q", source, name, k, g, file, v)
					}
				}
			}
		}
	}
}

func TestYAMLScalarKeepsEveryValueOnOneLine(t *testing.T) {
	for in, want := range map[string]string{
		"main":         "main",
		"1.25":         `"1.25"`,
		"a #b":         "'a #b'",
		"make\nbuild":  `"make\nbuild"`,
		"${{ x.y }}":   "${{ x.y }}",
		"go test ./..": "go test ./..",
	} {
		if got := yamlScalar(in); got != want {
			t.Errorf("yamlScalar(%q) = %s, want %s", in, got, want)
		}
	}
}

func TestExecuteReportsATemplateThatFails(t *testing.T) {
	tmpl := template.Must(template.New("broken").Parse("{{.Missing}}"))
	if _, err := renderFile(tmpl, struct{}{}); err == nil || !strings.Contains(err.Error(), "render broken") {
		t.Errorf("renderFile = %v, want a render error", err)
	}
	key := registry()[0].tmpl
	saved := templates[key]
	t.Cleanup(func() { templates[key] = saved })
	templates[key] = tmpl
	if _, err := Render(Input{Config: parseConfig(t, minimalConfig), Version: "v0.1.0"}); err == nil {
		t.Error("Render returned no error for a template that fails")
	}
}

func TestShipInheritsSecretsWithTheReasonSemgrepIsAnswered(t *testing.T) {
	got := string(render(t, minimalConfig, "v1.2.3")[OrchestratorPath].Content)
	want := "    # nosemgrep: yaml.github-actions.security.secrets-inherit.secrets-inherit\n    secrets: inherit\n"
	if strings.Count(got, "secrets: inherit") != 1 || !strings.Contains(got, want) {
		t.Errorf("the orchestrator does not answer the secrets-inherit rule where it inherits:\n%s", got)
	}
}
