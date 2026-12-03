package distribution

import (
	"slices"
	"strconv"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

const localAction = "./.toleomoja-action"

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
		"    uses: ./.toleomoja-action",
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
