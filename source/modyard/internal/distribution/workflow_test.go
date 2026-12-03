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
	ID              string            `yaml:"id"`
	Uses            string            `yaml:"uses"`
	Run             string            `yaml:"run"`
	With            map[string]string `yaml:"with"`
	Env             map[string]string `yaml:"env"`
	ContinueOnError bool              `yaml:"continue-on-error"`
}

type concurrency struct {
	Group            string `yaml:"group"`
	CancelInProgress *bool  `yaml:"cancel-in-progress"`
}

type workflowJob struct {
	If          string            `yaml:"if"`
	Uses        string            `yaml:"uses"`
	Permissions map[string]string `yaml:"permissions"`
	Secrets     map[string]string `yaml:"secrets"`
	Concurrency concurrency       `yaml:"concurrency"`
	Outputs     map[string]string `yaml:"outputs"`
	Steps       []workflowStep    `yaml:"steps"`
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
	Concurrency concurrency            `yaml:"concurrency"`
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

// argsOf lists the `with.args` of the steps that run command, in order.
func argsOf(job workflowJob, command string) []string {
	var out []string
	for _, s := range job.Steps {
		if s.With["command"] == command {
			out = append(out, s.With["args"])
		}
	}
	return out
}

// stepKeys lists each step of a job: a step that uses the local action by the action, and any
// other by its id, or by what it uses when it has none.
func stepKeys(job workflowJob) []string {
	var keys []string
	for _, s := range job.Steps {
		key := s.ID
		if key == "" || s.Uses == localAction {
			key = s.Uses
		}
		keys = append(keys, key)
	}
	return keys
}

// normaliseIf collapses every run of whitespace in a job condition to one space, so a condition
// compares the same however its YAML scalar is folded.
func normaliseIf(cond string) string {
	return strings.Join(strings.Fields(cond), " ")
}

func TestStepKeysNameTheLocalActionAndOtherwisePreferTheID(t *testing.T) {
	job := workflowJob{Steps: []workflowStep{
		{ID: "a", Uses: "x"}, {Uses: "y"}, {ID: "p", Uses: localAction}, {Run: "true"},
	}}
	if got := stepKeys(job); !slices.Equal(got, []string{"a", "y", localAction, ""}) {
		t.Errorf("stepKeys = %v", got)
	}
}

func TestNormaliseIfCollapsesWhitespace(t *testing.T) {
	if got := normaliseIf("a &&\n  !(b &&\n    c)\n"); got != "a && !(b && c)" {
		t.Errorf("normaliseIf = %q", got)
	}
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

func TestArgsOfListsTheArgsOfOneCommandInOrder(t *testing.T) {
	job := workflowJob{Steps: []workflowStep{
		{Uses: localAction, With: map[string]string{"command": "exec --", "args": "b"}},
		{Uses: localAction, With: map[string]string{"command": "check", "args": "x"}},
		{Run: "true"},
		{Uses: localAction, With: map[string]string{"command": "exec --", "args": "t"}},
	}}
	if got := argsOf(job, "exec --"); !slices.Equal(got, []string{"b", "t"}) {
		t.Errorf("argsOf = %v", got)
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

func TestWorkflowTakesAnOptionalTokenAndDeclaresItsOutput(t *testing.T) {
	w, _ := loadWorkflow(t, workflowPath)
	c := loadCall(t, w)

	if s, ok := c.Secrets["token"]; !ok || s.Required {
		t.Errorf("secret token is declared = %v, required = %v, want declared and optional", ok, s.Required)
	}
	if len(c.Secrets) != 1 {
		t.Errorf("workflow declares secrets %v, want only token", c.Secrets)
	}
	var passed []string
	for _, s := range w.Jobs["publish"].Steps {
		if s.ID == "publish" {
			passed = append(passed, s.With["token"])
		}
	}
	if want := []string{"${{ secrets.token || github.token }}"}; !slices.Equal(passed, want) {
		t.Errorf("publish passes token %q, want %q", passed, want)
	}
	if _, ok := c.Outputs["released"]; !ok {
		t.Error("output released is not declared")
	}
}

func TestWorkflowJobsRunOnTheEventsTheyOwn(t *testing.T) {
	w, _ := loadWorkflow(t, workflowPath)

	pr := "github.event_name == 'pull_request'"
	release := "github.head_ref == inputs.release-branch && " +
		"github.event.pull_request.head.repo.full_name == github.repository"
	if got, want := normaliseIf(w.Jobs["release-pr"].If), pr+" && "+release; got != want {
		t.Errorf("release-pr if = %q, want %q", got, want)
	}
	if got, want := normaliseIf(w.Jobs["check"].If), pr+" && !("+release+")"; got != want {
		t.Errorf("check if = %q, want %q", got, want)
	}
	for _, part := range []string{"github.event_name == 'push'", "inputs.default-branch"} {
		if !strings.Contains(w.Jobs["publish"].If, part) {
			t.Errorf("job publish is not conditioned on %q: %q", part, w.Jobs["publish"].If)
		}
	}
}

func TestWorkflowResolvesTheModyardVersionBeforeRunningIt(t *testing.T) {
	w, _ := loadWorkflow(t, workflowPath)

	for name, job := range w.Jobs {
		if err := checkOrder(stepKeys(job), "modyard", localAction); err != nil {
			t.Errorf("job %s: %v", name, err)
		}
		for _, s := range job.Steps {
			switch {
			case s.With["repository"] == "vipengele/modyard" && s.With["fetch-tags"] != "true":
				t.Errorf("job %s checks out modyard without its tags", name)
			case s.ID == "modyard" && (s.Run == "" || strings.Contains(s.Run, "${{")):
				t.Errorf("job %s resolve step runs %q", name, s.Run)
			case s.Uses == localAction && s.With["version"] != "${{ steps.modyard.outputs.version }}":
				t.Errorf("job %s runs %q with version %q", name, s.With["command"], s.With["version"])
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

	buildThenTest := []string{"${{ inputs.build-command }}", "${{ inputs.test-command }}"}

	check := commands(w.Jobs["check"])
	if !slices.Equal(check, []string{"init", "exec --", "exec --", "check"}) {
		t.Errorf("check runs %v", check)
	}
	for _, pair := range [][2]string{{"init", "exec --"}, {"exec --", "check"}} {
		if err := checkOrder(check, pair[0], pair[1]); err != nil {
			t.Error(err)
		}
	}
	if got := argsOf(w.Jobs["check"], "exec --"); !slices.Equal(got, buildThenTest) {
		t.Errorf("check exec steps run %v", got)
	}

	pr := w.Jobs["release-pr"]
	if got := commands(pr); !slices.Equal(got, []string{"init --release", "exec --planned --", "exec --planned --", "check --release"}) {
		t.Errorf("release-pr runs %v", got)
	}
	if got := argsOf(pr, "exec --planned --"); !slices.Equal(got, buildThenTest) {
		t.Errorf("release-pr exec steps run %v", got)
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

func TestWorkflowTellsAPinnedCallerToPinModyardRefToo(t *testing.T) {
	raw := readFile(t, workflowPath)
	for _, part := range []string{
		"A tag such as v1 is\n# a mutable ref",
		"pins release.yml by commit SHA\n# also sets modyard-ref to that same SHA",
	} {
		if !strings.Contains(raw, part) {
			t.Errorf("release.yml header does not say %q", part)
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
	if len(job.Secrets) != 0 {
		t.Errorf("example secrets = %v, want none", job.Secrets)
	}
	for _, manual := range []string{"git tag", "gh release"} {
		if strings.Contains(raw, manual) {
			t.Errorf("example mentions %q", manual)
		}
	}
}
