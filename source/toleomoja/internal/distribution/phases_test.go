package distribution

import (
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"
)

const workflowsDir = "../../../../.github/workflows/"

// phases are the reusable workflows that release a merged plan in phases, by file name, each
// with the one job it runs.
var phases = map[string]string{
	"plan.yml":       "plan",
	"release-pr.yml": "release-pr",
	"tag.yml":        "tag",
	"announce.yml":   "announce",
}

// writers are the phases that push tags and write Releases.
var writers = []string{"tag.yml", "announce.yml"}

const (
	tokenOrOwn   = "${{ secrets.token || github.token }}"
	publishGroup = "toleomoja-publish-${{ github.repository }}"
	setupFirst   = "      - uses: actions/checkout@"
	setupLast    = `          printf 'version=%s\n' "$tag" >> "$GITHUB_OUTPUT"`
)

func phaseNames() []string {
	return slices.Sorted(maps.Keys(phases))
}

// loadPhase loads a phase and its one job.
func loadPhase(t *testing.T, file string) (rawWorkflow, workflowJob, string) {
	t.Helper()
	w, raw := loadWorkflow(t, workflowsDir+file)
	if len(w.Jobs) != 1 {
		t.Fatalf("%s has %d jobs, want 1", file, len(w.Jobs))
	}
	job, ok := w.Jobs[phases[file]]
	if !ok {
		t.Fatalf("%s has no job %q", file, phases[file])
	}
	return w, job, raw
}

// setupBlock returns the text of the steps every phase opens with: from the first checkout to
// the last line of the step that resolves the toleomoja version.
func setupBlock(raw string) (string, error) {
	lines := strings.Split(raw, "\n")
	first := slices.IndexFunc(lines, func(l string) bool { return strings.HasPrefix(l, setupFirst) })
	last := slices.Index(lines, setupLast)
	if first < 0 || last < first {
		return "", errors.New("no checkout followed by the version resolution")
	}
	return strings.Join(lines[first:last+1], "\n"), nil
}

// stepWith returns the first step of job whose `with.command` is command.
func stepWith(t *testing.T, job workflowJob, command string) workflowStep {
	t.Helper()
	for _, s := range job.Steps {
		if s.With["command"] == command {
			return s
		}
	}
	t.Fatalf("no step runs %q", command)
	return workflowStep{}
}

func TestSetupBlockSpansCheckoutToVersionResolution(t *testing.T) {
	raw := strings.Join([]string{"steps:", setupFirst + "x", "  middle", setupLast, "  after"}, "\n")
	got, err := setupBlock(raw)
	if want := strings.Join([]string{setupFirst + "x", "  middle", setupLast}, "\n"); err != nil || got != want {
		t.Errorf("setupBlock = %q, %v", got, err)
	}
	if _, err := setupBlock(setupLast + "\n" + setupFirst); err == nil {
		t.Error("setupBlock accepted a resolution before the checkout")
	}
}

func TestStepWithFindsTheStepRunningACommand(t *testing.T) {
	job := workflowJob{Steps: []workflowStep{
		{ID: "a", With: map[string]string{"command": "check"}},
		{ID: "b", With: map[string]string{"command": "publish --json"}},
	}}
	if got := stepWith(t, job, "publish --json"); got.ID != "b" {
		t.Errorf("stepWith = %+v", got)
	}
}

func TestPhasesAreOnlyCallable(t *testing.T) {
	for _, file := range phaseNames() {
		w, _ := loadWorkflow(t, workflowsDir+file)
		if got := triggerNames(w); !slices.Equal(got, []string{"workflow_call"}) {
			t.Errorf("%s triggers = %v", file, got)
		}
	}
}

func TestPhasesDeclareTheirInputsWithTheirDefaults(t *testing.T) {
	common := map[string]string{"toleomoja-ref": "v1", "version": "", "go-version": ""}
	extra := map[string]map[string]string{
		"plan.yml":       {"default-branch": "main"},
		"release-pr.yml": {"build-command": "go build ./...", "test-command": "go test ./..."},
		"tag.yml":        {"default-branch": "main", "assets-artifact": "toleomoja-assets"},
		"announce.yml":   {"default-branch": "main", "verify-build": "false"},
	}
	for _, file := range phaseNames() {
		w, _ := loadWorkflow(t, workflowsDir+file)
		c := loadCall(t, w)
		want := maps.Clone(common)
		maps.Copy(want, extra[file])
		if got, wantNames := slices.Sorted(maps.Keys(c.Inputs)), slices.Sorted(maps.Keys(want)); !slices.Equal(got, wantNames) {
			t.Errorf("%s declares inputs %v, want %v", file, got, wantNames)
		}
		for name, def := range want {
			if in := c.Inputs[name]; in.Default == nil || *in.Default != def {
				t.Errorf("%s input %q has default %v, want %q", file, name, in.Default, def)
			}
		}
	}
}

func TestPhasesTakeOnlyAnOptionalToken(t *testing.T) {
	for _, file := range phaseNames() {
		w, job, _ := loadPhase(t, file)
		c := loadCall(t, w)
		if file == "release-pr.yml" {
			if len(c.Secrets) != 0 {
				t.Errorf("%s declares secrets %v, want none", file, c.Secrets)
			}
			for _, s := range job.Steps {
				if s.With["token"] != "" {
					t.Errorf("%s passes a token to %q", file, s.With["command"])
				}
			}
			continue
		}
		if s, ok := c.Secrets["token"]; !ok || s.Required || len(c.Secrets) != 1 {
			t.Errorf("%s declares secrets %v, want only an optional token", file, c.Secrets)
		}
		publish := stepWith(t, job, commands(job)[0])
		if publish.With["token"] != tokenOrOwn {
			t.Errorf("%s passes token %q, want %q", file, publish.With["token"], tokenOrOwn)
		}
	}
}

func TestPhasesGrantWriteToTagAndAnnounceOnly(t *testing.T) {
	for _, file := range phaseNames() {
		w, job, raw := loadPhase(t, file)
		if len(w.Permissions) != 0 || !strings.Contains(raw, "\npermissions: {}\n") {
			t.Errorf("%s workflow-level permissions = %v, want {}", file, w.Permissions)
		}
		want := "read"
		if slices.Contains(writers, file) {
			want = "write"
		}
		if len(job.Permissions) != 1 || job.Permissions["contents"] != want {
			t.Errorf("%s permissions = %v, want contents: %s", file, job.Permissions, want)
		}
	}
}

func TestPhasesUsesArePinnedToACommitWithAVersionComment(t *testing.T) {
	for _, file := range phaseNames() {
		_, job, raw := loadPhase(t, file)
		var parsed int
		for _, s := range job.Steps {
			if s.Uses != "" && s.Uses != localAction {
				parsed++
			}
		}
		pinned, errs := checkUses(raw)
		for _, err := range errs {
			t.Errorf("%s: %v", file, err)
		}
		if parsed == 0 || pinned != parsed {
			t.Errorf("%s: found %d pinned uses lines but %d uses steps", file, pinned, parsed)
		}
	}
}

func TestPhasesScriptsHoldNoExpressions(t *testing.T) {
	for _, file := range phaseNames() {
		w, _ := loadWorkflow(t, workflowsDir+file)
		if got := expressionsInRun(w); len(got) != 0 {
			t.Errorf("%s run scripts hold expressions: %v", file, got)
		}
	}
}

func TestPhasesCheckOutCallerAndToleomojaWithoutCredentials(t *testing.T) {
	for _, file := range phaseNames() {
		_, job, _ := loadPhase(t, file)
		var checkouts []workflowStep
		for _, s := range job.Steps {
			if strings.HasPrefix(s.Uses, "actions/checkout@") {
				checkouts = append(checkouts, s)
			}
		}
		if len(checkouts) != 2 {
			t.Errorf("%s has %d checkouts, want 2", file, len(checkouts))
			continue
		}
		for _, c := range checkouts {
			if c.With["persist-credentials"] != "false" {
				t.Errorf("%s has a checkout that persists credentials", file)
			}
		}
		if caller := checkouts[0].With; caller["fetch-depth"] != "0" || caller["repository"] != "" {
			t.Errorf("%s caller checkout = %v", file, caller)
		}
		if a := checkouts[1].With; a["repository"] != "toleomoja/toleomoja" || a["path"] != ".toleomoja-action" || a["fetch-tags"] != "true" {
			t.Errorf("%s action checkout = %v", file, a)
		}
	}
}

func TestPhasesShareOneSetup(t *testing.T) {
	var first, firstFile string
	for _, file := range phaseNames() {
		block, err := setupBlock(readFile(t, workflowsDir+file))
		switch {
		case err != nil:
			t.Errorf("%s: %v", file, err)
		case first == "":
			first, firstFile = block, file
		case block != first:
			t.Errorf("the setup steps of %s differ from those of %s", file, firstFile)
		}
	}
}

func TestPhasesResolveTheToleomojaVersionBeforeRunningIt(t *testing.T) {
	for _, file := range phaseNames() {
		_, job, _ := loadPhase(t, file)
		if err := checkOrder(stepKeys(job), "toleomoja", localAction); err != nil {
			t.Errorf("%s: %v", file, err)
		}
		for _, s := range job.Steps {
			if s.Uses == localAction && s.With["version"] != "${{ steps.toleomoja.outputs.version }}" {
				t.Errorf("%s runs %q with version %q", file, s.With["command"], s.With["version"])
			}
		}
	}
}

func TestWritingPhasesSerialiseWithoutCancelling(t *testing.T) {
	for _, file := range writers {
		w, _ := loadWorkflow(t, workflowsDir+file)
		if w.Concurrency.Group != publishGroup {
			t.Errorf("%s concurrency group = %q, want %q", file, w.Concurrency.Group, publishGroup)
		}
		if c := w.Concurrency.CancelInProgress; c == nil || *c {
			t.Errorf("%s cancel-in-progress = %v, want false", file, c)
		}
	}
}

func TestPlanGuardsTheDispatchBranchAndReportsWhatIsLeft(t *testing.T) {
	w, job, _ := loadPhase(t, "plan.yml")
	c := loadCall(t, w)

	for _, name := range []string{"pending", "unfinished", "has-work"} {
		if _, ok := c.Outputs[name]; !ok {
			t.Errorf("plan.yml does not declare output %q", name)
		}
		if job.Outputs[name] != "${{ steps.report.outputs."+name+" }}" {
			t.Errorf("plan job output %q = %q", name, job.Outputs[name])
		}
	}
	if len(c.Outputs) != 3 {
		t.Errorf("plan.yml declares outputs %v", slices.Sorted(maps.Keys(c.Outputs)))
	}

	keys := stepKeys(job)
	if err := checkOrder(keys, "branch", localAction); err != nil {
		t.Error(err)
	}
	guard := job.Steps[slices.Index(keys, "branch")]
	for name, value := range map[string]string{
		"EVENT": "${{ github.event_name }}", "REF": "${{ github.ref }}", "DEFAULT_BRANCH": "${{ inputs.default-branch }}",
	} {
		if guard.Env[name] != value {
			t.Errorf("the branch guard reads %s = %q, want %q", name, guard.Env[name], value)
		}
	}
	for _, part := range []string{"workflow_dispatch", `"refs/heads/${DEFAULT_BRANCH}"`, "exit 1"} {
		if !strings.Contains(guard.Run, part) {
			t.Errorf("the branch guard does not hold %q:\n%s", part, guard.Run)
		}
	}

	if got := commands(job); !slices.Equal(got, []string{"publish --plan --json"}) {
		t.Errorf("plan runs %v", got)
	}
}

func TestReleasePRVerifiesThePlannedModulesAndChecksTheReleaseBranch(t *testing.T) {
	_, job, _ := loadPhase(t, "release-pr.yml")
	want := []string{"init --release", "exec --planned --", "exec --planned --", "check --release"}
	if got := commands(job); !slices.Equal(got, want) {
		t.Errorf("release-pr runs %v", got)
	}
	buildThenTest := []string{"${{ inputs.build-command }}", "${{ inputs.test-command }}"}
	if got := argsOf(job, "exec --planned --"); !slices.Equal(got, buildThenTest) {
		t.Errorf("release-pr exec steps run %v", got)
	}
}

func TestOnlyReleasePRRunsTheReleaseBranchChecks(t *testing.T) {
	for _, file := range phaseNames() {
		_, job, _ := loadPhase(t, file)
		if got := slices.Contains(commands(job), "check --release"); got != (file == "release-pr.yml") {
			t.Errorf("%s runs check --release = %v", file, got)
		}
	}
}

func TestTagAttachesTheDownloadedFilesAndToleratesNone(t *testing.T) {
	_, job, _ := loadPhase(t, "tag.yml")

	keys := stepKeys(job)
	for _, pair := range [][2]string{{"assets", "download"}, {"download", localAction}} {
		if err := checkOrder(keys, pair[0], pair[1]); err != nil {
			t.Error(err)
		}
	}
	download := job.Steps[slices.Index(keys, "download")]
	if !strings.HasPrefix(download.Uses, "actions/download-artifact@") || !download.ContinueOnError {
		t.Errorf("download = %+v, want a continue-on-error actions/download-artifact", download)
	}
	if download.With["name"] != "${{ inputs.assets-artifact }}" || download.With["path"] != "${{ steps.assets.outputs.dir }}" {
		t.Errorf("download with = %v", download.With)
	}
	if run := job.Steps[slices.Index(keys, "assets")].Run; !strings.Contains(run, `mkdir -p "$dir"`) {
		t.Errorf("the assets step does not create the directory:\n%s", run)
	}

	if got := commands(job); !slices.Equal(got, []string{"publish --json"}) {
		t.Errorf("tag runs %v", got)
	}
	publish := stepWith(t, job, "publish --json")
	if !strings.HasPrefix(publish.With["args"], "--assets ${{ steps.assets.outputs.dir }} ") {
		t.Errorf("tag publishes with args %q, want --assets of the downloaded directory", publish.With["args"])
	}
	if job.Outputs["drafts"] != "${{ steps.drafts.outputs.drafts }}" {
		t.Errorf("tag job output drafts = %q", job.Outputs["drafts"])
	}
}

func TestAnnounceFinalizesAndVerifies(t *testing.T) {
	w, job, _ := loadPhase(t, "announce.yml")

	if got := commands(job); !slices.Equal(got, []string{"publish --finalize --verify --json"}) {
		t.Errorf("announce runs %v", got)
	}
	args := stepWith(t, job, "publish --finalize --verify --json").With["args"]
	if !strings.Contains(args, "${{ inputs.verify-build && '--build' || '' }}") {
		t.Errorf("announce args %q do not pass --build for verify-build", args)
	}
	if _, ok := loadCall(t, w).Outputs["released"]; !ok {
		t.Error("announce.yml does not declare output released")
	}
}

func TestPhasesConfigureGitOnlyWhereTheyPush(t *testing.T) {
	for _, file := range phaseNames() {
		_, job, _ := loadPhase(t, file)
		var helper bool
		for _, s := range job.Steps {
			helper = helper || strings.Contains(s.Run, "'!gh auth git-credential'")
		}
		if helper != slices.Contains(writers, file) {
			t.Errorf("%s configures the git credential helper = %v", file, helper)
		}
	}
}

func TestPhasesNeverMentionAGitHubApp(t *testing.T) {
	for _, file := range phaseNames() {
		raw := strings.ToLower(readFile(t, workflowsDir+file))
		for _, word := range []string{"app-id", "private-key", "github app", "create-github-app-token", "pull_request_target"} {
			if strings.Contains(raw, word) {
				t.Errorf("%s mentions %q", file, word)
			}
		}
	}
}
