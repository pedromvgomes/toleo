package distribution

import (
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

const (
	actionPath = "../../../../action.yml"
	keyPath    = "../app/minisign.pub"
)

type step struct {
	ID   string            `yaml:"id"`
	If   string            `yaml:"if"`
	Uses string            `yaml:"uses"`
	Run  string            `yaml:"run"`
	Env  map[string]string `yaml:"env"`
}

type input struct {
	Required bool    `yaml:"required"`
	Default  *string `yaml:"default"`
}

type action struct {
	Inputs  map[string]input `yaml:"inputs"`
	Outputs map[string]any   `yaml:"outputs"`
	Runs    struct {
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

func loadAction(t *testing.T) (action, string) {
	t.Helper()
	raw := readFile(t, actionPath)
	var a action
	if err := yaml.Unmarshal([]byte(raw), &a); err != nil {
		t.Fatal(err)
	}
	return a, raw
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

func stepIDs(a action) []string {
	var ids []string
	for _, s := range a.Runs.Steps {
		ids = append(ids, s.ID)
	}
	return ids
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
	tests := []struct {
		name          string
		before, after string
		wantErr       bool
	}{
		{"in order", "a", "c", false},
		{"reversed", "c", "a", true},
		{"same step", "b", "b", true},
		{"missing first", "x", "a", true},
		{"missing second", "a", "x", true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := checkOrder(ids, tt.before, tt.after); (err != nil) != tt.wantErr {
				t.Errorf("checkOrder(%q, %q) = %v, wantErr %v", tt.before, tt.after, err, tt.wantErr)
			}
		})
	}
}

func TestFindStepReturnsTheStepWithTheID(t *testing.T) {
	a := action{}
	a.Runs.Steps = []step{{ID: "one"}, {ID: "two", Run: "x"}}
	if got := findStep(t, a, "two"); got.Run != "x" {
		t.Errorf("findStep = %+v", got)
	}
}

func TestActionUsesArePinnedToACommitWithAVersionComment(t *testing.T) {
	a, raw := loadAction(t)

	var parsed int
	for _, s := range a.Runs.Steps {
		if s.Uses != "" {
			parsed++
		}
	}
	if parsed == 0 {
		t.Fatal("the action has no steps that use another action")
	}

	var lines int
	for _, line := range strings.Split(raw, "\n") {
		trimmed := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "- "))
		if !strings.HasPrefix(trimmed, "uses:") {
			continue
		}
		lines++
		if err := checkUseLine(line); err != nil {
			t.Error(err)
		}
	}
	if lines != parsed {
		t.Errorf("found %d uses lines in the text but %d uses steps", lines, parsed)
	}
}

func TestActionTrustsTheBinarysReleaseKey(t *testing.T) {
	a, _ := loadAction(t)
	got := findStep(t, a, "verify-signature").Env["TOLEOMOJA_PUBLIC_KEY"]

	var want string
	for _, line := range strings.Split(readFile(t, keyPath), "\n") {
		if line = strings.TrimSpace(line); strings.HasPrefix(line, "RW") {
			want = line
		}
	}
	if want == "" {
		t.Fatal("minisign.pub holds no key line")
	}
	if got != want {
		t.Errorf("action.yml trusts %q, the binary embeds %q", got, want)
	}
}

func TestActionDeclaresItsInterface(t *testing.T) {
	a, _ := loadAction(t)

	for _, name := range []string{"command", "args", "version", "source-path", "token", "go-version", "working-directory"} {
		in, ok := a.Inputs[name]
		if !ok {
			t.Errorf("input %q is not declared", name)
		}
		if in.Required != (name == "command") {
			t.Errorf("input %q has required = %v", name, in.Required)
		}
	}
	if _, ok := a.Outputs["json"]; !ok {
		t.Error("output \"json\" is not declared")
	}
	if len(a.Outputs) != 1 {
		t.Errorf("action declares outputs %v, want only json", a.Outputs)
	}
	if in := a.Inputs["token"]; in.Default == nil || *in.Default != "" {
		t.Errorf("input token has default %v, want empty", in.Default)
	}
}

func TestActionVerifiesBeforeItInstallsOrRuns(t *testing.T) {
	a, _ := loadAction(t)
	ids := stepIDs(a)

	for _, order := range [][2]string{
		{"install-minisign", "verify-signature"},
		{"download", "verify-signature"},
		{"download", "verify-checksum"},
		{"verify-signature", "verify-checksum"},
		{"verify-checksum", "install"},
		{"verify-checksum", "run"},
	} {
		if err := checkOrder(ids, order[0], order[1]); err != nil {
			t.Error(err)
		}
	}
}

func TestActionNeverPinsTheToolchainToLocal(t *testing.T) {
	_, raw := loadAction(t)
	if regexp.MustCompile(`GOTOOLCHAIN\s*[:=]\s*["']?local`).MatchString(raw) {
		t.Error("action.yml sets GOTOOLCHAIN to local")
	}
}

func TestActionBuildsToleomojaFromSourceOutsideTheCallersWorkspace(t *testing.T) {
	a, _ := loadAction(t)
	run := findStep(t, a, "build-source").Run
	if !regexp.MustCompile(`(?m)^\s*CGO_ENABLED=0 GOWORK=off go -C "\$module" build `).MatchString(run) {
		t.Errorf("build-source does not build with GOWORK=off:\n%s", run)
	}
}

func TestActionExportsTheTokenMaskedThroughEnv(t *testing.T) {
	a, _ := loadAction(t)

	var export *step
	for i := range a.Runs.Steps {
		if strings.Contains(a.Runs.Steps[i].Run, `GH_TOKEN=${TOKEN}" >> "$GITHUB_ENV"`) {
			export = &a.Runs.Steps[i]
		}
	}
	if export == nil {
		t.Fatal("no step writes GH_TOKEN to $GITHUB_ENV")
	}
	if !strings.Contains(export.If, "inputs.token") {
		t.Errorf("the export is not conditioned on inputs.token: %q", export.If)
	}
	if export.Env["TOKEN"] != "${{ inputs.token }}" {
		t.Errorf("the export reads the token from env TOKEN = %q", export.Env["TOKEN"])
	}
	if strings.Contains(export.Run, "${{") {
		t.Errorf("the export expands an expression into its script:\n%s", export.Run)
	}
	mask := strings.Index(export.Run, `echo "::add-mask::${TOKEN}"`)
	write := strings.Index(export.Run, "GH_TOKEN=")
	if mask < 0 || mask > write {
		t.Errorf("the export does not mask the token before writing it:\n%s", export.Run)
	}
}
