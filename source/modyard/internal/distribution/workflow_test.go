package distribution

import (
	"slices"
	"strconv"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

const (
	workflowPath = "../../../../.github/workflows/release.yml"
	examplePath  = "../../../../docs/examples/modyard.yml"
	localAction  = "./.modyard-action"
)

type workflowStep struct {
	ID   string            `yaml:"id"`
	Uses string            `yaml:"uses"`
	Run  string            `yaml:"run"`
	With map[string]string `yaml:"with"`
}

type workflowJob struct {
	If          string            `yaml:"if"`
	Uses        string            `yaml:"uses"`
	Permissions map[string]string `yaml:"permissions"`
	Secrets     map[string]string `yaml:"secrets"`
	Concurrency struct {
		Group            string `yaml:"group"`
		CancelInProgress *bool  `yaml:"cancel-in-progress"`
	} `yaml:"concurrency"`
	Steps []workflowStep `yaml:"steps"`
}

type trigger struct {
	Branches []string `yaml:"branches"`
}

type callInput struct {
	Default *string `yaml:"default"`
}

type callSecret struct {
	Required bool `yaml:"required"`
}

type callTrigger struct {
	Inputs  map[string]callInput  `yaml:"inputs"`
	Secrets map[string]callSecret `yaml:"secrets"`
	Outputs map[string]any        `yaml:"outputs"`
}

type rawWorkflow struct {
	On          map[string]yaml.Node   `yaml:"on"`
	Permissions map[string]string      `yaml:"permissions"`
	Jobs        map[string]workflowJob `yaml:"jobs"`
}

func loadWorkflow(t *testing.T, path string) (rawWorkflow, string) {
	t.Helper()
	raw := readFile(t, path)
	var w rawWorkflow
	if err := yaml.Unmarshal([]byte(raw), &w); err != nil {
		t.Fatal(err)
	}
	return w, raw
}

func loadCall(t *testing.T, w rawWorkflow) callTrigger {
	t.Helper()
	node, ok := w.On["workflow_call"]
	if !ok {
		t.Fatal("the workflow has no workflow_call trigger")
	}
	var c callTrigger
	if err := node.Decode(&c); err != nil {
		t.Fatal(err)
	}
	return c
}

func triggerNames(w rawWorkflow) []string {
	var names []string
	for name := range w.On {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// checkUses counts the SHA-pinned `uses:` lines of a workflow and reports the lines that are not
// pinned. The local action is the one use that is not pinned.
func checkUses(raw string) (int, []error) {
	var pinned int
	var errs []error
	for _, line := range strings.Split(raw, "\n") {
		trimmed := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "- "))
		if !strings.HasPrefix(trimmed, "uses:") ||
			strings.TrimSpace(strings.TrimPrefix(trimmed, "uses:")) == localAction {
			continue
		}
		if err := checkUseLine(line); err != nil {
			errs = append(errs, err)
			continue
		}
		pinned++
	}
	return pinned, errs
}

// expressionsInRun lists the `job/step` of every step whose run script holds a `${{` expression,
// which would expand untrusted input into the shell.
func expressionsInRun(w rawWorkflow) []string {
	var found []string
	for name, job := range w.Jobs {
		for i, s := range job.Steps {
			if strings.Contains(s.Run, "${{") {
				found = append(found, name+"/"+s.ID+"#"+strconv.Itoa(i))
			}
		}
	}
	slices.Sort(found)
	return found
}

// commands lists the `with.command` of the steps that use the local action.
func commands(job workflowJob) []string {
	var out []string
	for _, s := range job.Steps {
		if s.Uses == localAction {
			out = append(out, s.With["command"])
		}
	}
	return out
}

func TestCheckUsesCountsPinsAndReportsTheRest(t *testing.T) {
	sha := strings.Repeat("b", 40)
	raw := strings.Join([]string{
		"steps:",
		"  - uses: actions/checkout@" + sha + " # v7.0.1",
		"    uses: ./.modyard-action",
		"  - uses: actions/checkout@v7",
		"    run: echo uses: nothing",
	}, "\n")
	pinned, errs := checkUses(raw)
	if pinned != 1 || len(errs) != 1 {
		t.Errorf("checkUses = %d, %v", pinned, errs)
	}
}

func TestExpressionsInRunFindsOnlyScriptExpressions(t *testing.T) {
	clean := rawWorkflow{Jobs: map[string]workflowJob{
		"a": {Steps: []workflowStep{{Run: "echo $X"}, {Uses: "x"}}},
	}}
	if got := expressionsInRun(clean); len(got) != 0 {
		t.Errorf("expressionsInRun = %v", got)
	}
	dirty := rawWorkflow{Jobs: map[string]workflowJob{
		"a": {Steps: []workflowStep{{Run: "echo $X"}, {ID: "bad", Run: "echo ${{ github.head_ref }}"}}},
	}}
	if got := expressionsInRun(dirty); len(got) != 1 || got[0] != "a/bad#1" {
		t.Errorf("expressionsInRun = %v", got)
	}
}

func TestCommandsListsTheLocalActionSteps(t *testing.T) {
	job := workflowJob{Steps: []workflowStep{
		{Uses: "actions/checkout@x"},
		{Uses: localAction, With: map[string]string{"command": "init"}},
		{Run: "true"},
		{Uses: localAction, With: map[string]string{"command": "check"}},
	}}
	if got := commands(job); !slices.Equal(got, []string{"init", "check"}) {
		t.Errorf("commands = %v", got)
	}
	if err := checkOrder(commands(job), "init", "check"); err != nil {
		t.Error(err)
	}
	if err := checkOrder(commands(job), "check", "init"); err == nil {
		t.Error("commandOrder accepted a reversed pair")
	}
}

func TestTriggerNamesAreSorted(t *testing.T) {
	w := rawWorkflow{On: map[string]yaml.Node{"push": {}, "pull_request": {}}}
	if got := triggerNames(w); !slices.Equal(got, []string{"pull_request", "push"}) {
		t.Errorf("triggerNames = %v", got)
	}
}

func TestLoadCallDecodesTheWorkflowCallTrigger(t *testing.T) {
	var w rawWorkflow
	src := "on:\n  workflow_call:\n    secrets:\n      s:\n        required: true\n"
	if err := yaml.Unmarshal([]byte(src), &w); err != nil {
		t.Fatal(err)
	}
	if c := loadCall(t, w); !c.Secrets["s"].Required {
		t.Errorf("loadCall = %+v", c)
	}
}

func TestWorkflowIsOnlyCallable(t *testing.T) {
	w, _ := loadWorkflow(t, workflowPath)
	if got := triggerNames(w); !slices.Equal(got, []string{"workflow_call"}) {
		t.Errorf("release.yml triggers = %v", got)
	}
}

func TestWorkflowDeclaresItsInputsWithTheirDefaults(t *testing.T) {
	w, _ := loadWorkflow(t, workflowPath)
	c := loadCall(t, w)

	want := map[string]string{
		"modyard-ref":    "v1",
		"version":        "",
		"go-version":     "",
		"build-command":  "go build ./...",
		"test-command":   "go test ./...",
		"default-branch": "main",
		"release-branch": "modyard/release",
	}
	if len(c.Inputs) != len(want) {
		t.Errorf("release.yml declares %d inputs, want %d", len(c.Inputs), len(want))
	}
	for name, def := range want {
		in, ok := c.Inputs[name]
		switch {
		case !ok:
			t.Errorf("input %q is not declared", name)
		case in.Default == nil || *in.Default != def:
			t.Errorf("input %q has default %v, want %q", name, in.Default, def)
		}
	}
}

func TestWorkflowRequiresTheAppSecretsAndDeclaresItsOutput(t *testing.T) {
	w, _ := loadWorkflow(t, workflowPath)
	c := loadCall(t, w)

	for _, name := range []string{"app-id", "app-private-key"} {
		if s, ok := c.Secrets[name]; !ok || !s.Required {
			t.Errorf("secret %q is not declared as required", name)
		}
	}
	if _, ok := c.Outputs["released"]; !ok {
		t.Error("output released is not declared")
	}
}

func TestWorkflowJobsRunOnTheEventsTheyOwn(t *testing.T) {
	w, _ := loadWorkflow(t, workflowPath)

	for job, parts := range map[string][]string{
		"check":      {"github.event_name == 'pull_request'", "github.head_ref != inputs.release-branch"},
		"release-pr": {"github.event_name == 'pull_request'", "github.head_ref == inputs.release-branch"},
		"publish":    {"github.event_name == 'push'", "inputs.default-branch"},
	} {
		for _, part := range parts {
			if !strings.Contains(w.Jobs[job].If, part) {
				t.Errorf("job %s is not conditioned on %q: %q", job, part, w.Jobs[job].If)
			}
		}
	}
}

func TestWorkflowGrantsWriteToPublishOnly(t *testing.T) {
	w, _ := loadWorkflow(t, workflowPath)

	if len(w.Permissions) != 0 {
		t.Errorf("workflow-level permissions = %v", w.Permissions)
	}
	if len(w.Jobs) != 3 {
		t.Errorf("release.yml has %d jobs, want 3", len(w.Jobs))
	}
	for name, job := range w.Jobs {
		want := "read"
		if name == "publish" {
			want = "write"
		}
		if len(job.Permissions) != 1 || job.Permissions["contents"] != want {
			t.Errorf("job %s permissions = %v, want contents: %s", name, job.Permissions, want)
		}
	}
}

func TestWorkflowRunsModyardCommandsInOrder(t *testing.T) {
	w, _ := loadWorkflow(t, workflowPath)

	check := commands(w.Jobs["check"])
	if !slices.Equal(check, []string{"init", "exec --", "exec --", "check"}) {
		t.Errorf("check runs %v", check)
	}
	for _, pair := range [][2]string{{"init", "exec --"}, {"exec --", "check"}} {
		if err := checkOrder(check, pair[0], pair[1]); err != nil {
			t.Error(err)
		}
	}

	pr := w.Jobs["release-pr"]
	if got := commands(pr); !slices.Equal(got, []string{"init --release", "exec --planned --", "exec --planned --", "check --release"}) {
		t.Errorf("release-pr runs %v", got)
	}
	var args []string
	for _, s := range pr.Steps {
		if s.With["command"] == "exec --planned --" {
			args = append(args, s.With["args"])
		}
	}
	if !slices.Equal(args, []string{"${{ inputs.build-command }}", "${{ inputs.test-command }}"}) {
		t.Errorf("release-pr exec steps run %v", args)
	}
}

func TestWorkflowChecksOutCallerAndModyardWithoutCredentials(t *testing.T) {
	w, _ := loadWorkflow(t, workflowPath)

	for name, job := range w.Jobs {
		var checkouts []workflowStep
		for _, s := range job.Steps {
			if strings.HasPrefix(s.Uses, "actions/checkout@") {
				checkouts = append(checkouts, s)
			}
		}
		if len(checkouts) != 2 {
			t.Errorf("job %s has %d checkouts, want 2", name, len(checkouts))
			continue
		}
		for _, c := range checkouts {
			if c.With["persist-credentials"] != "false" {
				t.Errorf("job %s has a checkout that persists credentials", name)
			}
		}
		if caller := checkouts[0].With; caller["fetch-depth"] != "0" || caller["repository"] != "" {
			t.Errorf("job %s caller checkout = %v", name, caller)
		}
		if action := checkouts[1].With; action["repository"] != "vipengele/modyard" || action["path"] != ".modyard-action" {
			t.Errorf("job %s action checkout = %v", name, action)
		}
	}
}

func TestWorkflowUsesArePinnedToACommitWithAVersionComment(t *testing.T) {
	w, raw := loadWorkflow(t, workflowPath)

	var parsed int
	for _, job := range w.Jobs {
		for _, s := range job.Steps {
			if s.Uses != "" && s.Uses != localAction {
				parsed++
			}
		}
	}
	pinned, errs := checkUses(raw)
	for _, err := range errs {
		t.Error(err)
	}
	if parsed == 0 || pinned != parsed {
		t.Errorf("found %d pinned uses lines but %d uses steps", pinned, parsed)
	}
}

func TestWorkflowAndExampleNeverRunOnPullRequestTarget(t *testing.T) {
	for _, path := range []string{workflowPath, examplePath} {
		if strings.Contains(readFile(t, path), "pull_request_target") {
			t.Errorf("%s mentions pull_request_target", path)
		}
	}
}

func TestWorkflowScriptsHoldNoExpressions(t *testing.T) {
	w, _ := loadWorkflow(t, workflowPath)
	if got := expressionsInRun(w); len(got) != 0 {
		t.Errorf("run scripts hold expressions: %v", got)
	}
}

func TestWorkflowSerialisesPublishWithoutCancelling(t *testing.T) {
	w, _ := loadWorkflow(t, workflowPath)

	c := w.Jobs["publish"].Concurrency
	if c.Group == "" {
		t.Error("publish has no concurrency group")
	}
	if c.CancelInProgress == nil || *c.CancelInProgress {
		t.Errorf("publish cancel-in-progress = %v, want false", c.CancelInProgress)
	}
}

func TestExampleCallsTheReleaseWorkflowOnPullRequestsAndMain(t *testing.T) {
	w, raw := loadWorkflow(t, examplePath)

	if got := triggerNames(w); !slices.Equal(got, []string{"pull_request", "push"}) {
		t.Errorf("example triggers = %v", got)
	}
	var push trigger
	node := w.On["push"]
	if err := node.Decode(&push); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(push.Branches, []string{"main"}) {
		t.Errorf("example push branches = %v", push.Branches)
	}

	if len(w.Jobs) != 1 {
		t.Fatalf("example has %d jobs, want 1", len(w.Jobs))
	}
	job := w.Jobs["release"]
	if job.Uses != "vipengele/modyard/.github/workflows/release.yml@v1" {
		t.Errorf("example calls %q", job.Uses)
	}
	if job.Permissions["contents"] != "write" {
		t.Errorf("example permissions = %v", job.Permissions)
	}
	if len(job.Secrets) != 2 ||
		job.Secrets["app-id"] != "${{ secrets.MODYARD_APP_ID }}" ||
		job.Secrets["app-private-key"] != "${{ secrets.MODYARD_APP_PRIVATE_KEY }}" {
		t.Errorf("example secrets = %v", job.Secrets)
	}
	for _, manual := range []string{"git tag", "gh release"} {
		if strings.Contains(raw, manual) {
			t.Errorf("example mentions %q", manual)
		}
	}
}
