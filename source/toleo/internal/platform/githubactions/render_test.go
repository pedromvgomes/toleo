package githubactions

import (
	"bytes"
	"encoding/json"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"

	"github.com/pedromvgomes/toleo/internal/pipeline"
	"github.com/pedromvgomes/toleo/internal/platform"
	"github.com/pedromvgomes/toleo/internal/platform/platformtest"
)

func modules(ms ...pipeline.Module) pipeline.Model {
	return pipeline.Model{
		DefaultBranch: "main",
		Build:         map[string]string{"contents": "read"},
		Ship:          map[string]string{"contents": "read"},
		Modules:       ms,
	}
}

func mod(path, id string, requires ...string) pipeline.Module {
	if requires == nil {
		requires = []string{}
	}
	return pipeline.Module{Path: path, ID: id, Requires: requires}
}

// diamond is a requires b and c, which both require a.
func diamond() pipeline.Model {
	return modules(
		mod("libs/a", "libs-a"),
		mod("libs/b", "libs-b", "libs-a"),
		mod("libs/c", "libs-c", "libs-a"),
		mod("services/d", "services-d", "libs-a", "libs-b", "libs-c"),
	)
}

// withBot is model with a bot the cleanup job runs as.
func withBot(model pipeline.Model) pipeline.Model {
	model.Bot = &pipeline.Bot{Environment: "release-bot", IDVariable: "BOT_CLIENT_ID", KeySecret: "BOT_PRIVATE_KEY"}
	return model
}

func renderAll(t *testing.T, model pipeline.Model, repository string) map[string][]byte {
	t.Helper()
	files, err := Renderer{}.Render(model, platform.RenderInput{SigningKey: embeddedKey(t), Repository: repository})
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][]byte{}
	for _, f := range files {
		out[f.Path] = f.Content
	}
	return out
}

// workflow is the parts of a workflow the tests read.
type workflow struct {
	Name        string `yaml:"name"`
	On          map[string]any
	Permissions map[string]string `yaml:"permissions"`
	Concurrency struct {
		Group            string `yaml:"group"`
		CancelInProgress bool   `yaml:"cancel-in-progress"`
	} `yaml:"concurrency"`
	Jobs map[string]job `yaml:"jobs"`
}

type job struct {
	Needs       []string          `yaml:"needs"`
	If          string            `yaml:"if"`
	Environment string            `yaml:"environment"`
	RunsOn      string            `yaml:"runs-on"`
	Uses        string            `yaml:"uses"`
	With        map[string]string `yaml:"with"`
	Secrets     any               `yaml:"secrets"`
	Permissions map[string]string `yaml:"permissions"`
	Outputs     map[string]string `yaml:"outputs"`
	Steps       []step            `yaml:"steps"`
}

type step struct {
	ID   string            `yaml:"id"`
	Name string            `yaml:"name"`
	Uses string            `yaml:"uses"`
	If   string            `yaml:"if"`
	Run  string            `yaml:"run"`
	Env  map[string]string `yaml:"env"`
	With map[string]string `yaml:"with"`

	ContinueOnError bool `yaml:"continue-on-error"`
}

func parseWorkflow(t *testing.T, content []byte) workflow {
	t.Helper()
	var w workflow
	if err := yaml.Unmarshal(content, &w); err != nil {
		t.Fatalf("%v\n%s", err, content)
	}
	var raw struct {
		On map[string]any `yaml:"on"`
	}
	if err := yaml.Unmarshal(content, &raw); err != nil {
		t.Fatal(err)
	}
	w.On = raw.On
	return w
}

func workflowOf(t *testing.T, model pipeline.Model) workflow {
	t.Helper()
	return parseWorkflow(t, renderAll(t, model, "o/r")[WorkflowPath])
}

func TestRendererPassesTheRenderContract(t *testing.T) {
	platformtest.RunRender(t, Renderer{})
}

func TestRenderIsTheSameForTheSameModel(t *testing.T) {
	a, b := renderAll(t, diamond(), "o/r"), renderAll(t, diamond(), "o/r")
	if !reflect.DeepEqual(a, b) {
		t.Error("two renderings of one model differ")
	}
}

func TestRenderProducesTheWorkflowTheActionAndTheScaffolds(t *testing.T) {
	files, err := Renderer{}.Render(diamond(), platform.RenderInput{SigningKey: embeddedKey(t), Repository: "o/r"})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]platform.Mode{}
	var paths []string
	for _, f := range files {
		got[f.Path] = f.Mode
		paths = append(paths, f.Path)
	}
	want := map[string]platform.Mode{
		WorkflowPath: platform.ModeManaged,
		ActionPath:   platform.ModeManaged,
		BuildPath:    platform.ModeScaffold,
		ShipPath:     platform.ModeScaffold,
		ValidatePath: platform.ModeScaffold,
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("files = %v, want %v", got, want)
	}
	if !slices.IsSorted(paths) {
		t.Errorf("files are not sorted: %v", paths)
	}
}

func TestEveryUsesIsPinnedToACommitWithAVersionComment(t *testing.T) {
	pinned := regexp.MustCompile(`^\s*-?\s*uses: [\w./-]+@[0-9a-f]{40} # v\d+\.\d+\.\d+$`)
	for _, repository := range []string{"o/r", SourceRepository} {
		for path, content := range renderAll(t, withBot(diamond()), repository) {
			for _, line := range strings.Split(string(content), "\n") {
				trimmed := strings.TrimSpace(line)
				if !strings.Contains(trimmed, "uses:") || strings.HasPrefix(trimmed, "#") {
					continue
				}
				if strings.Contains(trimmed, "uses: ./") {
					continue
				}
				if !pinned.MatchString(line) {
					t.Errorf("%s: %q is not pinned to a commit with a version comment", path, line)
				}
			}
		}
	}
}

func TestNoExpressionReachesARunScript(t *testing.T) {
	for _, repository := range []string{"o/r", SourceRepository} {
		files := renderAll(t, withBot(diamond()), repository)
		w := parseWorkflow(t, files[WorkflowPath])
		for name, j := range w.Jobs {
			for _, s := range j.Steps {
				if strings.Contains(s.Run, "${{") {
					t.Errorf("%s: step %q expands an expression in its script:\n%s", name, s.Name, s.Run)
				}
			}
		}
		var action struct {
			Runs struct {
				Steps []step `yaml:"steps"`
			} `yaml:"runs"`
		}
		if err := yaml.Unmarshal(files[ActionPath], &action); err != nil {
			t.Fatal(err)
		}
		for _, s := range action.Runs.Steps {
			if strings.Contains(s.Run, "${{") {
				t.Errorf("action: step %q expands an expression in its script:\n%s", s.Name, s.Run)
			}
		}
		for _, s := range parseWorkflow(t, files[ValidatePath]).Jobs["validate"].Steps {
			if strings.Contains(s.Run, "${{") {
				t.Errorf("%s: step %q expands an expression in its script", ValidatePath, s.Name)
			}
		}
		for _, p := range []string{BuildPath, ShipPath} {
			for _, s := range parseWorkflow(t, files[p]).Jobs["build"].Steps {
				if strings.Contains(s.Run, "${{") {
					t.Errorf("%s: step %q expands an expression in its script", p, s.Name)
				}
			}
			for _, s := range parseWorkflow(t, files[p]).Jobs["ship"].Steps {
				if strings.Contains(s.Run, "${{") {
					t.Errorf("%s: step %q expands an expression in its script", p, s.Name)
				}
			}
		}
	}
}

func TestOnlyTagAndAnnounceWrite(t *testing.T) {
	w := workflowOf(t, diamond())
	if len(w.Permissions) != 0 {
		t.Errorf("workflow permissions = %v, want none", w.Permissions)
	}
	for name, j := range w.Jobs {
		writes := j.Permissions["contents"] == "write"
		stage, _, _ := strings.Cut(name, "-")
		want := stage == "tag" || stage == "announce"
		if writes != want {
			t.Errorf("%s: contents write = %v, want %v", name, writes, want)
		}
		if len(j.Permissions) == 0 {
			t.Errorf("%s: holds no permissions block", name)
		}
	}
}

func TestBuildAndShipAddTheStagePermissionsOfTheConfiguration(t *testing.T) {
	model := diamond()
	model.Build = map[string]string{"contents": "read", "id-token": "write"}
	model.Ship = map[string]string{"contents": "write", "packages": "read"}
	w := workflowOf(t, model)
	if got := w.Jobs["build-libs-a"].Permissions; !reflect.DeepEqual(got, model.Build) {
		t.Errorf("build permissions = %v, want %v", got, model.Build)
	}
	if got := w.Jobs["ship-services-d"].Permissions; !reflect.DeepEqual(got, model.Ship) {
		t.Errorf("ship permissions = %v, want %v", got, model.Ship)
	}
}

func TestEveryModuleHasAChainWaitingForItsRequirements(t *testing.T) {
	model := diamond()
	w := workflowOf(t, model)
	stages := []string{"build", "tag", "ship", "announce"}
	paths := map[string]string{}
	for _, m := range model.Modules {
		paths[m.ID] = m.Path
	}
	for _, m := range model.Modules {
		for i, stage := range stages {
			j, ok := w.Jobs[stage+"-"+m.ID]
			if !ok {
				t.Fatalf("no %s job for %s", stage, m.ID)
			}
			want := []string{"plan"}
			if i > 0 {
				want = append(want, stages[i-1]+"-"+m.ID)
			}
			for _, r := range m.Requires {
				want = append(want, stage+"-"+r)
			}
			if !reflect.DeepEqual(j.Needs, want) {
				t.Errorf("%s-%s needs %v, want %v", stage, m.ID, j.Needs, want)
			}
			own := ""
			if i > 0 {
				own = "needs." + stages[i-1] + "-" + m.ID + ".result == 'success' && "
			}
			for _, r := range m.Requires {
				own += "(needs." + stage + "-" + r + ".result == 'success' || !contains(fromJSON(needs.plan.outputs.modules), '" + paths[r] + "')) && "
			}
			wantIf := "${{ !cancelled() && needs.plan.result == 'success' && " + own + "!contains(needs.*.result, 'failure') && contains(fromJSON(needs.plan.outputs.modules), '" + m.Path + "') }}"
			if j.If != wantIf {
				t.Errorf("%s-%s if = %q, want %q", stage, m.ID, j.If, wantIf)
			}
		}
	}
	for name, j := range w.Jobs {
		if name == "plan" || name == "release-pr" || name == "validate" {
			continue
		}
		if !slices.Contains(j.Needs, "plan") {
			t.Errorf("%s does not need plan", name)
		}
	}
	if got, want := len(w.Jobs), 3+4*len(model.Modules); got != want {
		t.Errorf("%d jobs, want %d", got, want)
	}
}

func TestIndependentModulesDoNotWaitForEachOther(t *testing.T) {
	w := workflowOf(t, modules(mod("x", "x"), mod("y", "y")))
	if got, want := w.Jobs["tag-x"].Needs, []string{"plan", "build-x"}; !reflect.DeepEqual(got, want) {
		t.Errorf("tag-x needs %v, want %v", got, want)
	}
}

func TestAPathWithAQuoteStaysALiteralInTheGate(t *testing.T) {
	w := workflowOf(t, modules(mod("it's", "it-s")))
	if got := w.Jobs["tag-it-s"].If; !strings.Contains(got, "'it''s'") {
		t.Errorf("gate = %q, want the path as an expression string with the quote doubled", got)
	}
	if got := w.Jobs["tag-it-s"].Steps[len(w.Jobs["tag-it-s"].Steps)-1].Env["MODULE"]; got != "it's" {
		t.Errorf("MODULE = %q", got)
	}
}

func TestTheStagesCallTheScaffoldsWithTheModulesInputs(t *testing.T) {
	w := workflowOf(t, diamond())
	build := w.Jobs["build-libs-b"]
	wantBuild := map[string]string{
		"module":     "libs/b",
		"pending":    "${{ needs.plan.outputs.pending-libs-b }}",
		"unfinished": "${{ needs.plan.outputs.unfinished-libs-b }}",
		"artifact":   "toleo-assets-libs-b",
	}
	if build.Uses != "./"+BuildPath || !reflect.DeepEqual(build.With, wantBuild) {
		t.Errorf("build = %q with %v, want %q with %v", build.Uses, build.With, "./"+BuildPath, wantBuild)
	}
	ship := w.Jobs["ship-libs-b"]
	wantShip := map[string]string{
		"module":     "libs/b",
		"pending":    "${{ needs.plan.outputs.pending-libs-b }}",
		"unfinished": "${{ needs.plan.outputs.unfinished-libs-b }}",
	}
	if ship.Uses != "./"+ShipPath || !reflect.DeepEqual(ship.With, wantShip) || ship.Secrets != "inherit" {
		t.Errorf("ship = %q with %v secrets %v, want %q with %v and inherited secrets", ship.Uses, ship.With, ship.Secrets, "./"+ShipPath, wantShip)
	}
	tag := w.Jobs["tag-libs-b"]
	var downloads bool
	for _, s := range tag.Steps {
		if strings.HasPrefix(s.Uses, "actions/download-artifact@") && s.With["pattern"] == "toleo-assets-libs-b" {
			downloads = true
		}
	}
	if !downloads {
		t.Error("tag-libs-b does not download the artifact the build uploads")
	}
}

func TestTheScaffoldsDeclareEveryInputTheWorkflowPasses(t *testing.T) {
	files := renderAll(t, diamond(), "o/r")
	w := parseWorkflow(t, files[WorkflowPath])
	for path, jobName := range map[string]string{BuildPath: "build-libs-a", ShipPath: "ship-libs-a"} {
		scaffold := parseWorkflow(t, files[path])
		call, ok := scaffold.On["workflow_call"].(map[string]any)
		if !ok {
			t.Fatalf("%s has no workflow_call trigger", path)
		}
		declared := call["inputs"].(map[string]any)
		passed := w.Jobs[jobName].With
		for name := range passed {
			if _, ok := declared[name]; !ok {
				t.Errorf("%s passes %s, which %s does not declare", jobName, name, path)
			}
		}
		for name := range declared {
			if _, ok := passed[name]; !ok {
				t.Errorf("%s declares %s, which %s does not pass", path, name, jobName)
			}
		}
	}
}

func TestTheBuildScaffoldDeclaresTheAssetsOutputAtBothLevels(t *testing.T) {
	files := renderAll(t, diamond(), "o/r")
	build := parseWorkflow(t, files[BuildPath])
	call := build.On["workflow_call"].(map[string]any)
	outputs, ok := call["outputs"].(map[string]any)
	if !ok {
		t.Fatalf("%s declares no workflow outputs", BuildPath)
	}
	assets, ok := outputs["assets"].(map[string]any)
	if !ok || assets["value"] != "${{ jobs.build.outputs.assets }}" {
		t.Errorf("workflow output assets = %v, want the value of the output of the build job", outputs["assets"])
	}
	j := build.Jobs["build"]
	if j.Outputs["assets"] == "" {
		t.Errorf("the build job declares no assets output: %v", j.Outputs)
	}
	var sets bool
	for _, s := range j.Steps {
		if strings.Contains(s.Run, "assets=[]") && strings.Contains(s.Run, "$GITHUB_OUTPUT") && j.Outputs["assets"] == "${{ steps."+s.ID+".outputs.assets }}" {
			sets = true
		}
	}
	if !sets {
		t.Error("the default build job does not output assets=[] from a step it names")
	}
}

func tagStep(t *testing.T, w workflow, name string) (job, step) {
	t.Helper()
	j := w.Jobs[name]
	for _, s := range j.Steps {
		if s.Name == "Check the built files arrived" {
			return j, s
		}
	}
	t.Fatalf("%s has no check of the built files", name)
	return j, step{}
}

func TestTheTagJobChecksTheBuiltFilesThroughEnvBeforePublishing(t *testing.T) {
	j, check := tagStep(t, workflowOf(t, diamond()), "tag-libs-b")
	want := map[string]string{
		"ASSETS_DIR":   "${{ steps.assets.outputs.dir }}",
		"BUILD_RESULT": "${{ needs.build-libs-b.result }}",
		"BUILT_ASSETS": "${{ needs.build-libs-b.outputs.assets }}",
		"MODULE":       "libs/b",
	}
	if !reflect.DeepEqual(check.Env, want) {
		t.Errorf("env = %v, want %v", check.Env, want)
	}
	if strings.Contains(check.Run, "${{") {
		t.Errorf("the check expands an expression in its script:\n%s", check.Run)
	}
	index := func(match func(step) bool) int {
		for i, s := range j.Steps {
			if match(s) {
				return i
			}
		}
		return -1
	}
	download := index(func(s step) bool { return strings.HasPrefix(s.Uses, "actions/download-artifact@") })
	checked := index(func(s step) bool { return s.Name == check.Name })
	publish := index(func(s step) bool { return strings.Contains(s.Run, "toleo publish --assets") })
	if download < 0 || publish < 0 || download >= checked || checked >= publish {
		t.Errorf("download %d, check %d, publish %d: the check belongs between the download and publish", download, checked, publish)
	}
}

func TestTheTagJobDownloadsByPatternSoAnAbsentArtifactIsNotAnError(t *testing.T) {
	j := workflowOf(t, diamond()).Jobs["tag-libs-b"]
	for _, s := range j.Steps {
		if !strings.HasPrefix(s.Uses, "actions/download-artifact@") {
			continue
		}
		if s.If != "" || s.ContinueOnError {
			t.Errorf("the download is conditional or tolerates failure (if %q, continue-on-error %v)", s.If, s.ContinueOnError)
		}
		if s.With["pattern"] != "toleo-assets-libs-b" || s.With["merge-multiple"] != "true" || s.With["name"] != "" {
			t.Errorf("with = %v, want the artifact selected by pattern and merged", s.With)
		}
		return
	}
	t.Fatal("tag-libs-b has no download step")
}

// runTagCheck runs the check script of the tag job of libs/b with the build result, the build's
// assets output and the files that arrived, and returns its combined output and its error.
func runTagCheck(t *testing.T, result, assets string, arrived ...string) (string, error) {
	t.Helper()
	_, check := tagStep(t, workflowOf(t, diamond()), "tag-libs-b")
	dir := t.TempDir()
	for _, f := range arrived {
		p := filepath.Join(dir, filepath.FromSlash(f))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command("bash", "-e", "-c", check.Run)
	cmd.Env = append(os.Environ(), "ASSETS_DIR="+dir, "BUILD_RESULT="+result, "BUILT_ASSETS="+assets, "MODULE=libs/b")
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func TestTheTagCheckPassesOnlyWhenExactlyTheBuiltFilesArrived(t *testing.T) {
	if _, err := exec.LookPath("jq"); err != nil {
		return
	}
	tests := []struct {
		name    string
		result  string
		assets  string
		arrived []string
		fail    string
	}{
		{"match", "success", `["libs/b/v1.0.0/b.tar.gz","libs/b/v1.0.0/checksums.txt"]`, []string{"libs/b/v1.0.0/checksums.txt", "libs/b/v1.0.0/b.tar.gz"}, ""},
		{"nothing built, nothing arrived", "success", `[]`, nil, ""},
		{"a file is missing", "success", `["libs/b/v1.0.0/a","libs/b/v1.0.0/b"]`, []string{"libs/b/v1.0.0/a"}, "differ"},
		{"a file is extra", "success", `["libs/b/v1.0.0/a"]`, []string{"libs/b/v1.0.0/a", "libs/b/v1.0.0/b"}, "differ"},
		{"nothing arrived", "success", `["libs/b/v1.0.0/a"]`, nil, "differ"},
		{"files arrived for an empty list", "success", `[]`, []string{"libs/b/v1.0.0/a"}, "differ"},
		{"an empty output", "success", ``, nil, "assets output"},
		{"malformed output", "success", `[not json`, nil, "assets output"},
		{"output that is not a list of strings", "success", `[1,2]`, nil, "assets output"},
		{"an object output", "success", `{"a":"b"}`, nil, "assets output"},
		{"a skipped build", "skipped", `[]`, nil, "did not succeed"},
		{"a missing build result", "", `[]`, nil, "result: none"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			out, err := runTagCheck(t, tt.result, tt.assets, tt.arrived...)
			if tt.fail == "" {
				if err != nil {
					t.Fatalf("%v\n%s", err, out)
				}
				return
			}
			if err == nil {
				t.Fatalf("the check passed:\n%s", out)
			}
			if !strings.Contains(out, tt.fail) {
				t.Errorf("output = %q, want it to contain %q", out, tt.fail)
			}
		})
	}
}

func TestTheTriggersAndTheConcurrencyGroups(t *testing.T) {
	w := workflowOf(t, diamond())
	for _, trigger := range []string{"pull_request", "push", "workflow_dispatch"} {
		if _, ok := w.On[trigger]; !ok {
			t.Errorf("no %s trigger", trigger)
		}
	}
	for _, trigger := range []string{"pull_request", "push"} {
		paths := w.On[trigger].(map[string]any)["paths"]
		if !reflect.DeepEqual(paths, []any{".toleo/release.yaml"}) {
			t.Errorf("%s paths = %v", trigger, paths)
		}
	}
	if w.Concurrency.CancelInProgress {
		t.Error("a release run is cancelled by the next one")
	}
	group := w.Concurrency.Group
	release := "format('toleo-release-{0}', github.repository)"
	pr := "format('toleo-pr-{0}', github.event.pull_request.number)"
	if !strings.Contains(group, release) || !strings.Contains(group, pr) ||
		!strings.HasPrefix(group, "${{ github.event_name == 'pull_request' && "+pr) {
		t.Errorf("group = %q, want release runs in toleo-release-<repository> and pull requests in a group of their own", group)
	}
}

func TestTheReleasePRJobChecksTheReleaseOnPullRequestsFromTheRepository(t *testing.T) {
	j := workflowOf(t, diamond()).Jobs["release-pr"]
	if !strings.Contains(j.If, "github.event_name == 'pull_request'") || !strings.Contains(j.If, "head.repo.full_name == github.repository") {
		t.Errorf("if = %q", j.If)
	}
	last := j.Steps[len(j.Steps)-1]
	if last.Run != "toleo check --release" {
		t.Errorf("last step runs %q", last.Run)
	}
	if j.Steps[1].Uses != "./.github/actions/toleo" {
		t.Errorf("toleo is installed through %q", j.Steps[1].Uses)
	}
}

func TestEveryJobThatInstallsToleoChecksThePipelineRightAfter(t *testing.T) {
	w := workflowOf(t, diamond())
	checked := 0
	for name, j := range w.Jobs {
		for i, s := range j.Steps {
			if s.Uses != "./.github/actions/toleo" {
				continue
			}
			checked++
			if i+1 >= len(j.Steps) || j.Steps[i+1].Run != "toleo repo check" {
				t.Errorf("%s: the step after the install is not `toleo repo check`", name)
			}
		}
	}
	// release-pr, plan, and a tag and an announce job for each of the four modules.
	if want := 2 + 2*4; checked != want {
		t.Errorf("%d jobs install toleo, want %d", checked, want)
	}
}

func TestTheValidateJobCallsTheScaffoldOnceAfterReleasePR(t *testing.T) {
	j := workflowOf(t, diamond()).Jobs["validate"]
	if j.Uses != "./"+ValidatePath || !reflect.DeepEqual(j.Needs, []string{"release-pr"}) || len(j.With) != 0 {
		t.Errorf("validate = %q needs %v with %v", j.Uses, j.Needs, j.With)
	}
	if !strings.Contains(j.If, "github.event_name == 'pull_request'") || !strings.Contains(j.If, "head.repo.full_name == github.repository") {
		t.Errorf("if = %q", j.If)
	}
	if !reflect.DeepEqual(j.Permissions, map[string]string{"contents": "read"}) {
		t.Errorf("permissions = %v", j.Permissions)
	}
	if one := workflowOf(t, modules(mod("x", "x"))).Jobs["validate"]; one.Uses != j.Uses {
		t.Errorf("validate differs with the modules: %q", one.Uses)
	}
}

func TestEveryScaffoldNamesTheContractAndTheValidateScaffoldIsCallable(t *testing.T) {
	files := renderAll(t, diamond(), "o/r")
	for _, p := range []string{BuildPath, ShipPath, ValidatePath} {
		if got, ok := platform.ReadContract(files[p]); !ok || got != platform.ScaffoldContract {
			t.Errorf("%s names contract %d (named: %v)", p, got, ok)
		}
	}
	w := parseWorkflow(t, files[ValidatePath])
	if _, ok := w.On["workflow_call"]; !ok {
		t.Errorf("toleo-validate.yml has no workflow_call trigger: %v", w.On)
	}
	if len(w.Jobs["validate"].Steps) == 0 {
		t.Error("toleo-validate.yml has no validate job")
	}
}

func goModel() pipeline.Model {
	m := modules(mod("libs/a", "libs-a"), mod("docs", "docs"))
	m.Modules[0].Toolchain = "go"
	return m
}

func TestOnlyTheAnnounceJobOfAModuleWithAToolchainSetsItUp(t *testing.T) {
	w := workflowOf(t, goModel())
	for name, j := range w.Jobs {
		var setup, read *step
		for i, s := range j.Steps {
			switch {
			case strings.HasPrefix(s.Uses, "actions/setup-go@"):
				setup = &j.Steps[i]
			case s.ID == "toolchain":
				read = &j.Steps[i]
			}
		}
		want := name == "announce-libs-a"
		if (setup != nil) != want || (read != nil) != want {
			t.Errorf("%s: setup %v, version step %v, want both %v", name, setup != nil, read != nil, want)
		}
	}
	steps := w.Jobs["announce-libs-a"].Steps
	var read, setup, publish = -1, -1, -1
	for i, s := range steps {
		switch {
		case s.ID == "toolchain":
			read = i
		case strings.HasPrefix(s.Uses, "actions/setup-go@"):
			setup = i
		case strings.HasPrefix(s.Run, "toleo publish --finalize"):
			publish = i
		}
	}
	if read >= setup || setup >= publish {
		t.Fatalf("steps are out of order: read %d, setup %d, publish %d", read, setup, publish)
	}
	if got := steps[read].Env["MODULE"]; got != "libs/a" {
		t.Errorf("the version step reads module %q", got)
	}
	if !strings.Contains(steps[read].Run, "toleo graph --json | jq") || strings.Contains(steps[read].Run, "${{") {
		t.Errorf("version step runs %q", steps[read].Run)
	}
	with := steps[setup].With
	if with["go-version"] != "${{ steps.toolchain.outputs.version }}" || with["cache"] != "false" {
		t.Errorf("setup-go with %v", with)
	}
}

func TestARepositoryOfModulesWithoutToolchainsSetsUpNothing(t *testing.T) {
	for path, content := range renderAll(t, modules(mod("docs", "docs"), mod("web", "web")), "o/r") {
		if strings.Contains(string(content), "setup-go") || strings.Contains(string(content), "id: toolchain") {
			t.Errorf("%s sets up a toolchain nobody asked for", path)
		}
	}
}

func TestAToolchainWithoutASetupIsARenderErrorNamingIt(t *testing.T) {
	m := modules(mod("x", "x"))
	m.Modules[0].Toolchain = "zig"
	_, err := Renderer{}.Render(m, platform.RenderInput{SigningKey: embeddedKey(t), Repository: "o/r"})
	if err == nil || !strings.Contains(err.Error(), `"zig"`) || !strings.Contains(err.Error(), "x") {
		t.Errorf("err = %v, want one naming module x and the toolchain zig", err)
	}
}

func TestTheDefaultBranchTriggersPushesAndTheDispatchGuard(t *testing.T) {
	model := diamond()
	model.DefaultBranch = "trunk"
	w := workflowOf(t, model)
	branches := w.On["push"].(map[string]any)["branches"]
	if !reflect.DeepEqual(branches, []any{"trunk"}) {
		t.Errorf("push branches = %v", branches)
	}
	plan := w.Jobs["plan"]
	for _, id := range []string{"Require the default branch", "Read the release plan"} {
		var found bool
		for _, s := range plan.Steps {
			if s.Name == id && s.Env["DEFAULT_BRANCH"] == "trunk" {
				found = true
			}
		}
		if !found {
			t.Errorf("step %q does not take the default branch trunk", id)
		}
	}
}

func TestEveryRenderedFileIsValidYAMLThatEndsInOneNewline(t *testing.T) {
	for path, content := range renderAll(t, diamond(), "o/r") {
		var v any
		if err := yaml.Unmarshal(content, &v); err != nil {
			t.Errorf("%s: %v", path, err)
		}
		if !bytes.HasSuffix(content, []byte("\n")) || bytes.HasSuffix(content, []byte("\n\n")) {
			t.Errorf("%s does not end in exactly one newline", path)
		}
	}
}

// planStep is the step of the plan job that splits the plan, and its environment.
func planStep(t *testing.T, model pipeline.Model) step {
	t.Helper()
	for _, s := range workflowOf(t, model).Jobs["plan"].Steps {
		if s.ID == "plan" {
			return s
		}
	}
	t.Fatal("the plan job has no plan step")
	return step{}
}

func TestThePlanJobExposesOneOutputPerModule(t *testing.T) {
	model := diamond()
	outputs := workflowOf(t, model).Jobs["plan"].Outputs
	if _, ok := outputs["modules"]; !ok {
		t.Error("no modules output")
	}
	for _, m := range model.Modules {
		for _, kind := range []string{"pending-", "unfinished-"} {
			want := "${{ steps.plan.outputs." + kind + m.ID + " }}"
			if got := outputs[kind+m.ID]; got != want {
				t.Errorf("output %s%s = %q, want %q", kind, m.ID, got, want)
			}
		}
	}
}

func TestThePlanStepKnowsEveryChainByIDAndPath(t *testing.T) {
	model := diamond()
	var chains []chain
	if err := json.Unmarshal([]byte(planStep(t, model).Env["CHAINS"]), &chains); err != nil {
		t.Fatal(err)
	}
	var want []chain
	for _, m := range model.Modules {
		want = append(want, chain{ID: m.ID, Path: m.Path})
	}
	if !reflect.DeepEqual(chains, want) {
		t.Errorf("chains = %v, want %v", chains, want)
	}
}

// samplePlan is the output of `toleo publish --plan --json` for two modules.
const samplePlan = `{"schema_version":1,"command":"publish","data":{
 "pending":[{"tag":"libs/a/v1.1.0","module":"example.com/a","path":"libs/a","version":"v1.1.0","level":0,"commit":"1111111111111111111111111111111111111111"}],
 "unfinished":[{"tag":"libs/b/v1.0.1","module":"example.com/b","path":"libs/b","version":"v1.0.1","level":1,"commit":"2222222222222222222222222222222222222222"}]}}`

// runPlanStep runs the script of the plan step on plan, as GitHub does, and returns the lines it
// appended to GITHUB_OUTPUT, its combined output and its error.
func runPlanStep(t *testing.T, model pipeline.Model, plan string) (map[string]string, string, error) {
	t.Helper()
	s := planStep(t, model)
	dir := t.TempDir()
	planFile := filepath.Join(dir, "plan.json")
	outFile := filepath.Join(dir, "output")
	if err := os.WriteFile(planFile, []byte(plan), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("bash", "-e", "-c", s.Run)
	cmd.Env = append(os.Environ(), "PLAN_FILE="+planFile, "GITHUB_OUTPUT="+outFile, "CHAINS="+s.Env["CHAINS"])
	out, err := cmd.CombinedOutput()
	written, _ := os.ReadFile(outFile)
	lines := map[string]string{}
	for _, l := range strings.Split(strings.TrimSpace(string(written)), "\n") {
		if l == "" {
			continue
		}
		k, v, _ := strings.Cut(l, "=")
		lines[k] = v
	}
	return lines, string(out), err
}

func TestThePlanStepIsStructurallyComplete(t *testing.T) {
	s := planStep(t, diamond())
	for _, want := range []string{"unique", "index($p) | not", "exit 1", "GITHUB_OUTPUT", "tojson", "toleo repo sync"} {
		if !strings.Contains(s.Run, want) {
			t.Errorf("the plan step does not contain %q:\n%s", want, s.Run)
		}
	}
	if s.Env["PLAN_FILE"] != "${{ steps.publish.outputs.file }}" {
		t.Errorf("PLAN_FILE = %q", s.Env["PLAN_FILE"])
	}
}

func TestThePlanStepSplitsAPlanPerModule(t *testing.T) {
	if _, err := exec.LookPath("jq"); err == nil {
		got, out, err := runPlanStep(t, diamond(), samplePlan)
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		a := `[{"tag":"libs/a/v1.1.0","module":"example.com/a","path":"libs/a","version":"v1.1.0","level":0,"commit":"1111111111111111111111111111111111111111"}]`
		b := `[{"tag":"libs/b/v1.0.1","module":"example.com/b","path":"libs/b","version":"v1.0.1","level":1,"commit":"2222222222222222222222222222222222222222"}]`
		want := map[string]string{
			"modules":               `["libs/a","libs/b"]`,
			"pending-libs-a":        a,
			"unfinished-libs-a":     `[]`,
			"pending-libs-b":        `[]`,
			"unfinished-libs-b":     b,
			"pending-libs-c":        `[]`,
			"unfinished-libs-c":     `[]`,
			"pending-services-d":    `[]`,
			"unfinished-services-d": `[]`,
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("outputs = %v, want %v", got, want)
		}
	}
}

func TestThePlanStepOutputsNothingForAnEmptyPlan(t *testing.T) {
	if _, err := exec.LookPath("jq"); err == nil {
		got, out, err := runPlanStep(t, diamond(), `{"data":{"pending":[],"unfinished":[]}}`)
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		if got["modules"] != "[]" || got["pending-libs-a"] != "[]" {
			t.Errorf("outputs = %v", got)
		}
		got, out, err = runPlanStep(t, diamond(), `{"data":{}}`)
		if err != nil || got["modules"] != "[]" {
			t.Errorf("a plan with no lists: %v %v\n%s", got, err, out)
		}
	}
}

func TestThePlanStepFailsNamingAPlannedModuleWithoutAChain(t *testing.T) {
	if _, err := exec.LookPath("jq"); err == nil {
		plan := `{"data":{"pending":[{"path":"libs/zzz"}],"unfinished":[{"path":"libs/yyy"},{"path":"libs/a"}]}}`
		got, out, err := runPlanStep(t, diamond(), plan)
		if err == nil {
			t.Fatalf("the step succeeded: %v", got)
		}
		if !strings.Contains(out, "libs/yyy, libs/zzz") || !strings.Contains(out, "toleo repo sync") {
			t.Errorf("output = %q, want it to name the modules and the remedy", out)
		}
		if len(got) != 0 {
			t.Errorf("a failing step wrote outputs: %v", got)
		}
	}
}

func TestYAMLScalarReadsBackAsTheSameString(t *testing.T) {
	for _, in := range []string{"main", "true", "12", "a: b", "line1\nline2", "it's"} {
		got := yamlScalar(in)
		if strings.Contains(got, "\n") {
			t.Errorf("yamlScalar(%q) = %q spreads over several lines", in, got)
		}
		var back string
		if err := yaml.Unmarshal([]byte(got), &back); err != nil || back != in {
			t.Errorf("yamlScalar(%q) = %s reads back as %q, %v", in, got, back, err)
		}
	}
}

func TestAModuleWaitsForItsRequirementsAtEveryStageWhateverThePaths(t *testing.T) {
	w := workflowOf(t, modules(mod("go", "go"), mod("runner", "runner", "go")))
	for _, stage := range []string{"build", "tag", "ship", "announce"} {
		if got := w.Jobs[stage+"-runner"].Needs; !slices.Contains(got, stage+"-go") {
			t.Errorf("%s-runner needs %v, want it to include %s-go", stage, got, stage)
		}
	}
}

func TestThereIsNoCleanupJobWithoutABot(t *testing.T) {
	content := renderAll(t, diamond(), "o/r")[WorkflowPath]
	if _, ok := parseWorkflow(t, content).Jobs["cleanup"]; ok {
		t.Error("a model with no bot renders a cleanup job")
	}
	for _, s := range []string{"cleanup", "create-github-app-token", "environment:"} {
		if bytes.Contains(content, []byte(s)) {
			t.Errorf("a model with no bot renders %q", s)
		}
	}
}

func TestTheCleanupJobRunsAsTheBotAfterEveryStage(t *testing.T) {
	model := withBot(diamond())
	model.DefaultBranch = "trunk"
	j, ok := workflowOf(t, model).Jobs["cleanup"]
	if !ok {
		t.Fatal("no cleanup job")
	}
	if want := []string{"plan",
		"build-libs-a", "tag-libs-a", "ship-libs-a", "announce-libs-a",
		"build-libs-b", "tag-libs-b", "ship-libs-b", "announce-libs-b",
		"build-libs-c", "tag-libs-c", "ship-libs-c", "announce-libs-c",
		"build-services-d", "tag-services-d", "ship-services-d", "announce-services-d"}; !reflect.DeepEqual(j.Needs, want) {
		t.Errorf("cleanup needs %v, want %v", j.Needs, want)
	}
	if want := "${{ !cancelled() && needs.plan.result == 'success' && !contains(needs.*.result, 'failure') && !contains(needs.*.result, 'cancelled') }}"; j.If != want {
		t.Errorf("cleanup if = %q, want %q", j.If, want)
	}
	if j.Environment != "release-bot" || j.RunsOn != "ubuntu-latest" {
		t.Errorf("cleanup runs on %q in environment %q", j.RunsOn, j.Environment)
	}
	if want := map[string]string{"contents": "read"}; !reflect.DeepEqual(j.Permissions, want) {
		t.Errorf("cleanup permissions = %v, want %v", j.Permissions, want)
	}
	if len(j.Steps) != 6 {
		t.Fatalf("cleanup has %d steps, want 6: %+v", len(j.Steps), j.Steps)
	}
	token := j.Steps[0]
	wantWith := map[string]string{
		"client-id":                "${{ vars.BOT_CLIENT_ID }}",
		"private-key":              "${{ secrets.BOT_PRIVATE_KEY }}",
		"permission-contents":      "write",
		"permission-pull-requests": "write",
	}
	if token.ID != "app-token" || token.Uses != "actions/create-github-app-token@f418cff399f7aef4c2f0ad47e25ca7a6abbdd6fc" || !reflect.DeepEqual(token.With, wantWith) {
		t.Errorf("token step = %+v, want app-token minted with %v", token, wantWith)
	}
	checkout := j.Steps[1]
	wantCheckout := map[string]string{
		"ref":                 "trunk",
		"fetch-depth":         "0",
		"persist-credentials": "false",
		"token":               "${{ steps.app-token.outputs.token }}",
	}
	if !strings.HasPrefix(checkout.Uses, "actions/checkout@") || !reflect.DeepEqual(checkout.With, wantCheckout) {
		t.Errorf("checkout step = %+v, want %v", checkout, wantCheckout)
	}
	if j.Steps[2].Uses != "./.github/actions/toleo" || j.Steps[3].Run != "toleo repo check" {
		t.Errorf("cleanup does not install toleo and check the pipeline: %+v", j.Steps[2:4])
	}
	if !strings.Contains(j.Steps[4].Run, "'!gh auth git-credential'") {
		t.Errorf("cleanup does not configure git for publishing: %q", j.Steps[4].Run)
	}
	cleanup := j.Steps[5]
	wantEnv := map[string]string{"GH_TOKEN": "${{ steps.app-token.outputs.token }}", "DEFAULT_BRANCH": "trunk"}
	if cleanup.Run != `toleo publish --cleanup --branch "$DEFAULT_BRANCH"` || !reflect.DeepEqual(cleanup.Env, wantEnv) {
		t.Errorf("cleanup step = %+v, want publish --cleanup with %v", cleanup, wantEnv)
	}
	raw := renderAll(t, model, "o/r")[WorkflowPath]
	_, job, _ := bytes.Cut(raw, []byte("\n  cleanup:\n"))
	if bytes.Contains(job, []byte("TOLEO_TOKEN")) {
		t.Error("the cleanup job reads TOLEO_TOKEN")
	}
}

// evalCleanupGate evaluates gate, which must be a conjunction of the terms it knows, for a run
// whose needed jobs ended with results and which was cancelled or not.
func evalCleanupGate(t *testing.T, gate string, cancelled bool, results map[string]string) bool {
	t.Helper()
	all := slices.Collect(maps.Values(results))
	terms := map[string]bool{
		"!cancelled()":                           !cancelled,
		"needs.plan.result == 'success'":         results["plan"] == "success",
		"!contains(needs.*.result, 'failure')":   !slices.Contains(all, "failure"),
		"!contains(needs.*.result, 'cancelled')": !slices.Contains(all, "cancelled"),
	}
	body := strings.TrimSuffix(strings.TrimPrefix(gate, "${{ "), " }}")
	for _, term := range strings.Split(body, " && ") {
		v, ok := terms[term]
		if !ok {
			t.Fatalf("the cleanup gate holds the term %q, which this test cannot evaluate", term)
		}
		if !v {
			return false
		}
	}
	return true
}

// A module the plan does not list has its jobs skipped, so the cleanup runs after a plan that
// lists some modules or none, and never after a stage job that failed or was cancelled, a
// cancelled run, or a pull request, on which plan is skipped. The plan's result is read before
// anything else, so the gate never reads a plan output a skipped plan leaves empty.
func TestTheCleanupGateRunsAfterEveryModuleThatDidNotFail(t *testing.T) {
	gate := workflowOf(t, withBot(modules(mod("x", "x"), mod("y", "y")))).Jobs["cleanup"].If
	if strings.Contains(gate, "fromJSON") {
		t.Errorf("the cleanup gate reads a plan output: %q", gate)
	}
	if !strings.HasPrefix(gate, "${{ !cancelled() && needs.plan.result == 'success' && ") {
		t.Errorf("the cleanup gate does not start with the plan's result: %q", gate)
	}
	run := func(plan, build, tag, ship, announce string) map[string]string {
		return map[string]string{"plan": plan, "build-x": build, "tag-x": tag, "ship-x": ship, "announce-x": announce, "build-y": "success", "tag-y": "success", "ship-y": "success", "announce-y": "success"}
	}
	skipY := func(m map[string]string) map[string]string {
		for _, stage := range []string{"build", "tag", "ship", "announce"} {
			m[stage+"-y"] = "skipped"
		}
		return m
	}
	for name, tc := range map[string]struct {
		cancelled bool
		results   map[string]string
		want      bool
	}{
		"every module":       {false, run("success", "success", "success", "success", "success"), true},
		"some modules":       {false, skipY(run("success", "success", "success", "success", "success")), true},
		"empty plan":         {false, skipY(run("success", "skipped", "skipped", "skipped", "skipped")), true},
		"failed announce":    {false, run("success", "success", "success", "success", "failure"), false},
		"cancelled announce": {false, run("success", "success", "success", "success", "cancelled"), false},
		"failed ship":        {false, run("success", "success", "success", "failure", "skipped"), false},
		"failed tag":         {false, run("success", "success", "failure", "skipped", "skipped"), false},
		"failed build":       {false, run("success", "failure", "skipped", "skipped", "skipped"), false},
		"failed plan":        {false, skipY(run("failure", "skipped", "skipped", "skipped", "skipped")), false},
		"pull request":       {false, skipY(run("skipped", "skipped", "skipped", "skipped", "skipped")), false},
		"cancelled run":      {true, run("success", "success", "success", "success", "success"), false},
	} {
		if got := evalCleanupGate(t, gate, tc.cancelled, tc.results); got != tc.want {
			t.Errorf("%s: cleanup runs = %v, want %v", name, got, tc.want)
		}
	}
}

func TestABotTheWorkflowCannotNameIsARenderError(t *testing.T) {
	for name, tc := range map[string]struct {
		bot  pipeline.Bot
		want string
	}{
		"variable":    {pipeline.Bot{Environment: "e", IDVariable: "ID }}${{ github.token", KeySecret: "K"}, `"ID }}${{ github.token"`},
		"secret":      {pipeline.Bot{Environment: "e", IDVariable: "ID", KeySecret: "1KEY"}, `"1KEY"`},
		"environment": {pipeline.Bot{Environment: "${{ github.ref }}", IDVariable: "ID", KeySecret: "K"}, "holds an expression"},
	} {
		model := diamond()
		model.Bot = &tc.bot
		_, err := Renderer{}.Render(model, platform.RenderInput{SigningKey: "k", Repository: "o/r"})
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: Render = %v, want an error containing %s", name, err, tc.want)
		}
	}
}

func TestTheBotEnvironmentIsAYAMLScalar(t *testing.T) {
	model := withBot(diamond())
	model.Bot.Environment = "release: bot"
	if got := workflowOf(t, model).Jobs["cleanup"].Environment; got != "release: bot" {
		t.Errorf("environment = %q", got)
	}
}
