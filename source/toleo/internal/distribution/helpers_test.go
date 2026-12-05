package distribution

import (
	"fmt"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

const (
	actionPath = "../../../../.github/actions/toleo/action.yml"
	keyPath    = "../app/minisign.pub"
)

type step struct {
	ID   string            `yaml:"id"`
	If   string            `yaml:"if"`
	Uses string            `yaml:"uses"`
	Run  string            `yaml:"run"`
	Env  map[string]string `yaml:"env"`
}

type action struct {
	Runs struct {
		Steps []step `yaml:"steps"`
	} `yaml:"runs"`
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// parseAction parses the text of a composite action.
func parseAction(t *testing.T, raw string) action {
	t.Helper()
	var a action
	if err := yaml.Unmarshal([]byte(raw), &a); err != nil {
		t.Fatal(err)
	}
	return a
}

// loadAction loads the install action this repository commits and its text.
func loadAction(t *testing.T) (action, string) {
	t.Helper()
	raw := readFile(t, actionPath)
	return parseAction(t, raw), raw
}

var pinnedUse = regexp.MustCompile(`^[\w.-]+/[\w.-]+(/[\w./-]+)?@[0-9a-f]{40} # v\d+\.\d+\.\d+$`)

// checkUseLine reports why a `uses:` line of a workflow is not a full-length commit SHA pin
// followed by its version comment, or nil when it is.
func checkUseLine(line string) error {
	value := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "- "))
	value = strings.TrimSpace(strings.TrimPrefix(value, "uses:"))
	if !pinnedUse.MatchString(value) {
		return fmt.Errorf("%q is not owner/repo@<40 hex> # vX.Y.Z", value)
	}
	return nil
}

// checkOrder reports whether every id of before precedes every id of after in ids.
func checkOrder(ids []string, before, after string) error {
	b, a := slices.Index(ids, before), slices.Index(ids, after)
	if b < 0 || a < 0 {
		return fmt.Errorf("step %q or %q is missing from %v", before, after, ids)
	}
	if b >= a {
		return fmt.Errorf("step %q does not precede %q in %v", before, after, ids)
	}
	return nil
}

func findStep(t *testing.T, a action, id string) step {
	t.Helper()
	for _, s := range a.Runs.Steps {
		if s.ID == id {
			return s
		}
	}
	t.Fatalf("no step with id %q", id)
	return step{}
}

type workflowStep struct {
	ID   string            `yaml:"id"`
	Uses string            `yaml:"uses"`
	Run  string            `yaml:"run"`
	With map[string]string `yaml:"with"`
	Env  map[string]string `yaml:"env"`
}

type workflowJob struct {
	If          string            `yaml:"if"`
	Uses        string            `yaml:"uses"`
	Permissions map[string]string `yaml:"permissions"`
	Needs       []string          `yaml:"needs"`
	With        map[string]string `yaml:"with"`
	Secrets     any               `yaml:"secrets"`
	Steps       []workflowStep    `yaml:"steps"`
}

type trigger struct {
	Branches []string `yaml:"branches"`
}

type callInput struct {
	Default  *string `yaml:"default"`
	Required bool    `yaml:"required"`
}

type callTrigger struct {
	Inputs map[string]callInput `yaml:"inputs"`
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

func TestCheckUseLine(t *testing.T) {
	sha := strings.Repeat("a", 40)
	tests := []struct {
		name    string
		line    string
		wantErr bool
	}{
		{"pinned with version comment", "uses: actions/checkout@" + sha + " # v7.0.1", false},
		{"pinned in a list item", "- uses: actions/checkout@" + sha + " # v7.0.1", false},
		{"pinned action in a subdirectory", "uses: owner/repo/sub@" + sha + " # v1.2.3", false},
		{"tag instead of a sha", "uses: actions/checkout@v7", true},
		{"short sha", "uses: actions/checkout@" + sha[:7] + " # v7.0.1", true},
		{"uppercase sha", "uses: actions/checkout@" + strings.ToUpper(sha) + " # v7.0.1", true},
		{"missing version comment", "uses: actions/checkout@" + sha, true},
		{"comment without a full version", "uses: actions/checkout@" + sha + " # v7", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := checkUseLine(tt.line); (err != nil) != tt.wantErr {
				t.Errorf("checkUseLine(%q) = %v, wantErr %v", tt.line, err, tt.wantErr)
			}
		})
	}
}

func TestCheckOrder(t *testing.T) {
	ids := []string{"a", "b", "c"}
	for _, tt := range []struct {
		name          string
		before, after string
		wantErr       bool
	}{
		{"in order", "a", "c", false},
		{"reversed", "c", "a", true},
		{"same step", "b", "b", true},
		{"missing before", "x", "a", true},
		{"missing after", "a", "x", true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if err := checkOrder(ids, tt.before, tt.after); (err != nil) != tt.wantErr {
				t.Errorf("checkOrder(%q, %q) = %v, wantErr %v", tt.before, tt.after, err, tt.wantErr)
			}
		})
	}
}

func TestFindStepReturnsTheStepWithTheID(t *testing.T) {
	a := parseAction(t, "runs:\n  steps:\n    - id: one\n    - id: two\n      run: x\n")
	if got := findStep(t, a, "two"); got.Run != "x" {
		t.Errorf("findStep = %+v", got)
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

func TestTriggerNamesAreSorted(t *testing.T) {
	w := rawWorkflow{On: map[string]yaml.Node{"push": {}, "pull_request": {}}}
	if got := triggerNames(w); !slices.Equal(got, []string{"pull_request", "push"}) {
		t.Errorf("triggerNames = %v", got)
	}
}

func TestLoadCallDecodesTheWorkflowCallTrigger(t *testing.T) {
	var w rawWorkflow
	src := "on:\n  workflow_call:\n    inputs:\n      s:\n        required: true\n"
	if err := yaml.Unmarshal([]byte(src), &w); err != nil {
		t.Fatal(err)
	}
	if c := loadCall(t, w); !c.Inputs["s"].Required {
		t.Errorf("loadCall = %+v", c)
	}
}
