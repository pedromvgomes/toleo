package distribution

import (
	"maps"
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"go.vipengele.org/update"
	"go.vipengele.org/update/goreleaser"
	"go.yaml.in/yaml/v3"

	"github.com/toleomoja/toleomoja/internal/app"
	"github.com/toleomoja/toleomoja/internal/config"
	"github.com/toleomoja/toleomoja/internal/repocmd"
)

const (
	repoRoot       = "../../../.."
	goreleaserPath = "../../.goreleaser.yaml"
	assetsArtifact = "toleomoja-assets"
	minisignPub    = "source/toleomoja/internal/app/minisign.pub"
)

var (
	orchestratorPath = repoRoot + "/" + repocmd.OrchestratorPath
	buildPath        = repoRoot + "/" + repocmd.BuildPath
	shipPath         = repoRoot + "/" + repocmd.ShipPath
)

// stages are this repository's own stages of the pipeline, by path, each with the one job it runs.
var stages = map[string]string{
	buildPath: "build",
	shipPath:  "ship",
}

// selfStep is a step of a stage with the keys the tests read beyond [workflowStep].
type selfStep struct {
	ID   string            `yaml:"id"`
	Uses string            `yaml:"uses"`
	Run  string            `yaml:"run"`
	With map[string]string `yaml:"with"`
	Env  map[string]string `yaml:"env"`
}

// selfJob is a job of a stage or of toleomoja.yml. Secrets is either a mapping or `inherit`.
type selfJob struct {
	If          string             `yaml:"if"`
	Uses        string             `yaml:"uses"`
	RunsOn      string             `yaml:"runs-on"`
	Permissions *map[string]string `yaml:"permissions"`
	With        map[string]string  `yaml:"with"`
	Secrets     any                `yaml:"secrets"`
	Steps       []selfStep         `yaml:"steps"`
}

type selfWorkflow struct {
	On          map[string]yaml.Node `yaml:"on"`
	Permissions *map[string]string   `yaml:"permissions"`
	Jobs        map[string]selfJob   `yaml:"jobs"`
}

// loadSelfWorkflow loads the workflow at path as a [selfWorkflow] and its text.
func loadSelfWorkflow(t *testing.T, path string) (selfWorkflow, string) {
	t.Helper()
	raw := readFile(t, path)
	var s selfWorkflow
	if err := yaml.Unmarshal([]byte(raw), &s); err != nil {
		t.Fatal(err)
	}
	return s, raw
}

// loadStage loads a stage, its one job and its text.
func loadStage(t *testing.T, path string) (selfWorkflow, selfJob, string) {
	t.Helper()
	s, raw := loadSelfWorkflow(t, path)
	if len(s.Jobs) != 1 {
		t.Fatalf("%s has %d jobs, want 1", path, len(s.Jobs))
	}
	job, ok := s.Jobs[stages[path]]
	if !ok {
		t.Fatalf("%s has no job %q", path, stages[path])
	}
	return s, job, raw
}

func stagePaths() []string {
	return slices.Sorted(maps.Keys(stages))
}

func selfStepIDs(job selfJob) []string {
	var ids []string
	for _, s := range job.Steps {
		ids = append(ids, s.ID)
	}
	return ids
}

func findSelfStep(t *testing.T, job selfJob, id string) selfStep {
	t.Helper()
	for _, s := range job.Steps {
		if s.ID == id {
			return s
		}
	}
	t.Fatalf("no step with id %q", id)
	return selfStep{}
}

// checkouts returns the steps of job that use actions/checkout.
func checkouts(job selfJob) []selfStep {
	var out []selfStep
	for _, s := range job.Steps {
		if strings.HasPrefix(s.Uses, "actions/checkout@") {
			out = append(out, s)
		}
	}
	return out
}

// externalUses counts the `uses:` lines of a workflow that name another repository's action, and
// reports those not pinned to a commit. A use of a file of this repository, "./...", is not one.
func externalUses(raw string) (int, []error) {
	var pinned int
	var errs []error
	for _, line := range strings.Split(raw, "\n") {
		trimmed := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "- "))
		if !strings.HasPrefix(trimmed, "uses:") ||
			strings.HasPrefix(strings.TrimSpace(strings.TrimPrefix(trimmed, "uses:")), "./") {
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

var secretRef = regexp.MustCompile(`secrets\.([A-Za-z0-9_]+)`)

// secretNames lists the distinct secrets a workflow's text refers to, sorted.
func secretNames(raw string) []string {
	var names []string
	for _, m := range secretRef.FindAllStringSubmatch(raw, -1) {
		if !slices.Contains(names, m[1]) {
			names = append(names, m[1])
		}
	}
	slices.Sort(names)
	return names
}

// loadYAMLMap decodes a YAML document into a generic map, so two documents compare key by key.
func loadYAMLMap(t *testing.T, data []byte) map[string]any {
	t.Helper()
	var m map[string]any
	if err := yaml.Unmarshal(data, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// renderedGoreleaser is the GoReleaser config go.vipengele.org/update/goreleaser renders from the
// update.Config toleomoja updates itself with: toleomoja's identity, the default asset and checksums
// names, and its embedded release key.
func renderedGoreleaser(t *testing.T) map[string]any {
	t.Helper()
	out, err := goreleaser.Render(update.Config{
		Identity:    app.Identity(),
		TrustedKeys: []string{readFile(t, keyPath)},
		StateDir:    t.TempDir(),
	}, goreleaser.Options{Main: "./cmd/toleomoja"})
	if err != nil {
		t.Fatal(err)
	}
	return loadYAMLMap(t, out)
}

func TestExternalUsesSkipsFilesOfThisRepository(t *testing.T) {
	sha := strings.Repeat("c", 40)
	raw := strings.Join([]string{
		"jobs:",
		"  a:",
		"    uses: ./.github/workflows/toleomoja-build.yml",
		"    steps:",
		"      - uses: actions/checkout@" + sha + " # v7.0.1",
		"      - uses: ./.toleomoja-action",
		"      - uses: actions/setup-go@v7",
	}, "\n")
	pinned, errs := externalUses(raw)
	if pinned != 1 || len(errs) != 1 {
		t.Errorf("externalUses = %d, %v", pinned, errs)
	}
}

func TestSecretNamesAreDistinctAndSorted(t *testing.T) {
	raw := "${{ secrets.B }} ${{ secrets.A }} ${{ secrets.B }} ${{ github.token }}"
	if got := secretNames(raw); !slices.Equal(got, []string{"A", "B"}) {
		t.Errorf("secretNames = %v", got)
	}
}

func TestFindSelfStepReturnsTheStepWithTheID(t *testing.T) {
	job := selfJob{Steps: []selfStep{{ID: "one"}, {ID: "two", Run: "x"}, {Uses: "actions/checkout@x"}}}
	if got := findSelfStep(t, job, "two"); got.Run != "x" {
		t.Errorf("findSelfStep = %+v", got)
	}
	if got := selfStepIDs(job); !slices.Equal(got, []string{"one", "two", ""}) {
		t.Errorf("selfStepIDs = %v", got)
	}
	if got := checkouts(job); len(got) != 1 || got[0].Uses != "actions/checkout@x" {
		t.Errorf("checkouts = %v", got)
	}
}

func TestSelfReleaseConfigReleasesToleomojaWithBareFloatingTags(t *testing.T) {
	cfg, err := config.Load(os.DirFS(repoRoot))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(cfg.Exclude, []string{"docs/spikes"}) {
		t.Errorf("exclude = %v", cfg.Exclude)
	}
	if len(cfg.Modules) != 1 {
		t.Fatalf(".toleomoja.yaml lists %d modules, want 1", len(cfg.Modules))
	}
	m := cfg.Modules[0]
	if m.Path != "source/toleomoja" || m.TagPrefix != "" || !m.FloatMajor || m.Fetchable {
		t.Errorf("module = %+v, want source/toleomoja with bare tags, float_major and not fetchable", m)
	}
}

func TestSelfReleaseConfigRunsItsOwnPipelineFromSource(t *testing.T) {
	cfg, err := config.Load(os.DirFS(repoRoot))
	if err != nil {
		t.Fatal(err)
	}
	pl := cfg.Pipeline
	if pl.Source != config.PipelineSourceLocal {
		t.Errorf("pipeline.source = %q, want %q", pl.Source, config.PipelineSourceLocal)
	}
	if got := pl.Build.Resolved(); !reflect.DeepEqual(got, map[string]string{"contents": "read"}) {
		t.Errorf("the build stage holds %v, want contents: read only", got)
	}
	if got := pl.Ship.Resolved(); !reflect.DeepEqual(got, map[string]string{"contents": "write"}) {
		t.Errorf("the ship stage holds %v, want contents: write only", got)
	}
}

// The committed pipeline is what `toleomoja repo sync` writes, so `toleomoja repo check` passes and
// toleomoja.yml cannot drift from .toleomoja.yaml.
func TestSelfReleasePipelineIsWhatRepoSyncRenders(t *testing.T) {
	fsys := os.DirFS(repoRoot)
	cfg, err := config.Load(fsys)
	if err != nil {
		t.Fatal(err)
	}
	files, err := repocmd.Render(repocmd.Input{Config: cfg, Version: "(devel)"})
	if err != nil {
		t.Fatal(err)
	}
	results, err := repocmd.Diff(fsys, files)
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, r := range results {
		paths = append(paths, r.Path)
		if r.Status != repocmd.StatusOK {
			t.Errorf("%s (%s) is %s", r.Path, r.Mode, r.Status)
		}
	}
	want := []string{repocmd.BuildPath, repocmd.ShipPath, repocmd.OrchestratorPath}
	if !slices.Equal(paths, want) {
		t.Errorf("repo sync renders %v, want %v", paths, want)
	}
}

func TestSelfReleasePipelineStartsOnTheReleasePlanOfMain(t *testing.T) {
	s, _ := loadSelfWorkflow(t, orchestratorPath)

	names := slices.Sorted(maps.Keys(s.On))
	if want := []string{"pull_request", "push", "workflow_dispatch"}; !slices.Equal(names, want) {
		t.Errorf("toleomoja.yml triggers = %v, want %v", names, want)
	}
	var push trigger
	node := s.On["push"]
	if err := node.Decode(&push); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(push.Branches, []string{"main"}) {
		t.Errorf("toleomoja.yml push branches = %v", push.Branches)
	}
}

func TestSelfReleasePipelineGrantsTheStagesWhatTheConfigAdds(t *testing.T) {
	s, raw := loadSelfWorkflow(t, orchestratorPath)

	for name, want := range map[string]string{"build": "read", "ship": "write"} {
		job := s.Jobs[name]
		if job.Permissions == nil || !reflect.DeepEqual(*job.Permissions, map[string]string{"contents": want}) {
			t.Errorf("toleomoja.yml job %s permissions = %v, want contents: %s", name, job.Permissions, want)
		}
	}
	if s.Jobs["build"].Secrets != nil {
		t.Errorf("toleomoja.yml passes build secrets %v, want none", s.Jobs["build"].Secrets)
	}
	if s.Jobs["ship"].Secrets != "inherit" {
		t.Errorf("toleomoja.yml passes ship secrets %v, want inherit", s.Jobs["ship"].Secrets)
	}
	if strings.Contains(raw, "pull_request_target") {
		t.Error("toleomoja.yml mentions pull_request_target")
	}
}

func TestSelfReleaseStagesAreCallableWithThePlan(t *testing.T) {
	for _, path := range stagePaths() {
		w, _ := loadWorkflow(t, path)
		if got := triggerNames(w); !slices.Equal(got, []string{"workflow_call"}) {
			t.Errorf("%s triggers = %v", path, got)
		}
		c := loadCall(t, w)
		if got := slices.Sorted(maps.Keys(c.Inputs)); !slices.Equal(got, []string{"pending", "unfinished"}) {
			t.Errorf("%s declares inputs %v", path, got)
		}
		for name, in := range c.Inputs {
			if in.Default == nil || *in.Default != "[]" {
				t.Errorf("%s input %q has default %v, want []", path, name, in.Default)
			}
		}
	}
}

// A stage that declares permissions narrows or widens what toleomoja.yml grants it from
// .toleomoja.yaml, so neither the workflow nor its job declares any.
func TestSelfReleaseStagesDeclareNoPermissions(t *testing.T) {
	for _, path := range stagePaths() {
		s, job, raw := loadStage(t, path)
		if s.Permissions != nil || strings.Contains(raw, "\npermissions:") {
			t.Errorf("%s declares workflow permissions %v", path, s.Permissions)
		}
		if job.Permissions != nil {
			t.Errorf("%s job permissions = %v, want none", path, *job.Permissions)
		}
		if job.RunsOn != "ubuntu-latest" {
			t.Errorf("%s runs on %q", path, job.RunsOn)
		}
	}
}

func TestSelfReleaseBuildIsCredentialFree(t *testing.T) {
	_, job, raw := loadStage(t, buildPath)

	if got := secretNames(raw); len(got) != 0 {
		t.Errorf("toleomoja-build.yml refers to secrets %v", got)
	}
	if strings.Contains(raw, "github.token") {
		t.Error("toleomoja-build.yml reads github.token")
	}
	for _, st := range job.Steps {
		for k := range st.Env {
			if strings.Contains(strings.ToLower(k), "token") {
				t.Errorf("build step %q sets %s", st.ID, k)
			}
		}
		if strings.Contains(st.Run, "git push") || strings.Contains(st.Run, "gh ") {
			t.Errorf("build step %q reaches the remote: %q", st.ID, st.Run)
		}
	}
}

func TestSelfReleaseBuildsTheReleaseCommitBeforeItsTag(t *testing.T) {
	_, job, _ := loadStage(t, buildPath)
	ids := selfStepIDs(job)

	for _, order := range [][2]string{
		{"entry", "tag"},
		{"tag", "goreleaser"},
		{"goreleaser", "stage"},
		{"stage", "upload"},
	} {
		if err := checkOrder(ids, order[0], order[1]); err != nil {
			t.Error(err)
		}
	}

	entry := findSelfStep(t, job, "entry")
	if entry.Env["PENDING"] != "${{ inputs.pending }}" || entry.Env["UNFINISHED"] != "${{ inputs.unfinished }}" {
		t.Errorf("entry step reads %v", entry.Env)
	}
	for _, part := range []string{`^v[0-9]+\.[0-9]+\.[0-9]+$`, `-ne 1`, `"tag=${tag}"`, `"commit=${commit}"`} {
		if !strings.Contains(entry.Run, part) {
			t.Errorf("entry step does not hold %q", part)
		}
	}

	cs := checkouts(job)
	if len(cs) != 1 {
		t.Fatalf("build has %d checkouts, want 1", len(cs))
	}
	if w := cs[0].With; w["ref"] != "${{ steps.entry.outputs.commit }}" || w["fetch-depth"] != "0" {
		t.Errorf("build checks out %v, want the release commit with its history", w)
	}

	tag := findSelfStep(t, job, "tag")
	if tag.Env["TAG"] != "${{ steps.entry.outputs.tag }}" || !strings.Contains(tag.Run, `git tag "$TAG"`) {
		t.Errorf("tag step = %+v, want a local tag of the release", tag)
	}

	g := findSelfStep(t, job, "goreleaser")
	if g.Env["GORELEASER_CURRENT_TAG"] != "${{ steps.entry.outputs.tag }}" {
		t.Errorf("goreleaser releases %q", g.Env["GORELEASER_CURRENT_TAG"])
	}
	if !regexp.MustCompile(`^v\d+\.\d+\.\d+$`).MatchString(g.With["version"]) {
		t.Errorf("goreleaser version %q is not pinned", g.With["version"])
	}
	// goreleaser publishing on its own would put checksums.txt on a release before its signature.
	args := strings.Fields(g.With["args"])
	if g.With["workdir"] != "source/toleomoja" || !slices.Contains(args, "--skip=publish") ||
		!strings.Contains(g.With["args"], "--config .goreleaser.yaml") {
		t.Errorf("goreleaser runs with %v", g.With)
	}
}

func TestSelfReleaseBuildUploadsTheAssetsTheTagStageAttaches(t *testing.T) {
	_, job, _ := loadStage(t, buildPath)

	stage := findSelfStep(t, job, "stage")
	for _, part := range []string{`"${root}/${TAG}"`, "toleomoja_*.tar.gz", "checksums.txt", `"dir=${root}"`} {
		if !strings.Contains(stage.Run, part) {
			t.Errorf("stage step does not hold %q", part)
		}
	}

	upload := findSelfStep(t, job, "upload")
	if !strings.HasPrefix(upload.Uses, "actions/upload-artifact@") {
		t.Errorf("upload uses %q", upload.Uses)
	}
	if upload.With["name"] != assetsArtifact || upload.With["path"] != "${{ steps.stage.outputs.dir }}/" {
		t.Errorf("upload with = %v", upload.With)
	}
	w, _ := loadWorkflow(t, workflowsDir+"tag.yml")
	if def := loadCall(t, w).Inputs["assets-artifact"].Default; def == nil || *def != assetsArtifact {
		t.Errorf("tag.yml downloads artifact %v, the build uploads %q", def, assetsArtifact)
	}
}

func TestSelfReleaseShipSignsChecksumsBeforeUploadingThem(t *testing.T) {
	_, job, _ := loadStage(t, shipPath)
	ids := selfStepIDs(job)

	for _, order := range [][2]string{
		{"tags", "download"},
		{"download", "sign"},
		{"install-minisign", "sign"},
		{"sign", "upload"},
	} {
		if err := checkOrder(ids, order[0], order[1]); err != nil {
			t.Error(err)
		}
	}

	tags := findSelfStep(t, job, "tags")
	if tags.Env["PENDING"] != "${{ inputs.pending }}" || tags.Env["UNFINISHED"] != "${{ inputs.unfinished }}" {
		t.Errorf("tags step reads %v", tags.Env)
	}
	if !strings.Contains(tags.Run, `^v[0-9]+\.[0-9]+\.[0-9]+$`) {
		t.Error("tags step does not check each tag is vX.Y.Z")
	}

	for _, st := range job.Steps {
		if st.ID != "download" && st.ID != "upload" && strings.Contains(st.Run, "gh release") {
			t.Errorf("step %q touches the release", st.ID)
		}
		if strings.Contains(st.Run, "gh release edit") || strings.Contains(st.Run, "--draft") {
			t.Errorf("step %q publishes the release", st.ID)
		}
	}
	download := findSelfStep(t, job, "download").Run
	if !strings.Contains(download, "gh release download") || !strings.Contains(download, "--pattern checksums.txt") {
		t.Errorf("download step does not download checksums.txt: %q", download)
	}
	upload := findSelfStep(t, job, "upload").Run
	if !strings.Contains(upload, "gh release upload") || !strings.Contains(upload, "--clobber") ||
		!strings.Contains(upload, "checksums.txt.minisig") {
		t.Errorf("upload step does not replace checksums.txt.minisig: %q", upload)
	}

	sign := findSelfStep(t, job, "sign").Run
	if !strings.Contains(sign, "-S ") || !strings.Contains(sign, `-x "${dir}/checksums.txt.minisig"`) {
		t.Errorf("sign step does not write checksums.txt.minisig: %q", sign)
	}
	if !strings.Contains(sign, "-V -p "+minisignPub) {
		t.Error("sign step does not verify the signature with the key the binaries embed")
	}
	if !strings.Contains(sign, `chmod 0600 "$key"`) || strings.Contains(sign, "PASSWORD") {
		t.Error("sign step does not keep the key in a private file, or expects a password")
	}
	if cs := checkouts(job); len(cs) != 1 {
		t.Errorf("ship has %d checkouts, want 1 for %s", len(cs), minisignPub)
	}
}

func TestSelfReleaseInstallsTheMinisignTheActionPins(t *testing.T) {
	_, job, _ := loadStage(t, shipPath)
	a, _ := loadAction(t)

	got := findSelfStep(t, job, "install-minisign").Env
	want := findStep(t, a, "install-minisign").Env
	if got["MINISIGN_URL"] != want["MINISIGN_LINUX_URL"] || got["MINISIGN_SHA256"] != want["MINISIGN_LINUX_SHA256"] {
		t.Errorf("toleomoja-ship.yml installs %v, the action pins %s at %s",
			got, want["MINISIGN_LINUX_URL"], want["MINISIGN_LINUX_SHA256"])
	}
}

func TestSelfReleaseChecksOutWithoutCredentials(t *testing.T) {
	for _, path := range stagePaths() {
		_, job, _ := loadStage(t, path)
		for _, st := range checkouts(job) {
			if st.With["persist-credentials"] != "false" {
				t.Errorf("%s has a checkout that persists credentials", path)
			}
		}
	}
}

func TestSelfReleaseUsesArePinnedToACommitWithAVersionComment(t *testing.T) {
	for _, path := range stagePaths() {
		_, job, raw := loadStage(t, path)
		var parsed int
		for _, st := range job.Steps {
			if st.Uses != "" && !strings.HasPrefix(st.Uses, "./") {
				parsed++
			}
		}
		pinned, errs := externalUses(raw)
		for _, err := range errs {
			t.Errorf("%s: %v", path, err)
		}
		if parsed == 0 || pinned != parsed {
			t.Errorf("%s: found %d pinned uses lines but %d uses steps", path, pinned, parsed)
		}
	}
}

func TestSelfReleaseScriptsHoldNoExpressions(t *testing.T) {
	for _, path := range stagePaths() {
		w, raw := loadWorkflow(t, path)
		if got := expressionsInRun(w); len(got) != 0 {
			t.Errorf("%s run scripts hold expressions: %v", path, got)
		}
		if strings.Contains(raw, "pull_request_target") {
			t.Errorf("%s mentions pull_request_target", path)
		}
	}
}

func TestSelfReleaseReadsOnlyTheMinisignSecretsAndOnlyToSign(t *testing.T) {
	_, _, raw := loadStage(t, shipPath)
	want := []string{"MINISIGN_KEY"}
	if got := secretNames(raw); !slices.Equal(got, want) {
		t.Errorf("toleomoja-ship.yml refers to secrets %v, want %v", got, want)
	}

	for _, path := range stagePaths() {
		_, job, _ := loadStage(t, path)
		for _, st := range job.Steps {
			for k, v := range st.With {
				if strings.Contains(v, "secrets.") {
					t.Errorf("%s step %q passes a secret as with.%s", path, st.ID, k)
				}
			}
			for k, v := range st.Env {
				if strings.Contains(v, "secrets.") && st.ID != "sign" {
					t.Errorf("%s step %q reads a secret into %s", path, st.ID, k)
				}
				if strings.Contains(strings.ToLower(k), "token") && v != "${{ github.token }}" {
					t.Errorf("%s step %q sets %s to %q, not github.token", path, st.ID, k, v)
				}
			}
		}
	}
}

func TestGoreleaserBuildsWhatToleomojaUpdateSelects(t *testing.T) {
	got := loadYAMLMap(t, []byte(readFile(t, goreleaserPath)))
	want := renderedGoreleaser(t)

	for _, key := range []string{"version", "project_name", "archives", "checksum"} {
		if !reflect.DeepEqual(got[key], want[key]) {
			t.Errorf(".goreleaser.yaml %s = %v, rendered %v", key, got[key], want[key])
		}
	}
	gotBuilds, _ := got["builds"].([]any)
	wantBuilds, _ := want["builds"].([]any)
	if len(gotBuilds) != 1 || len(wantBuilds) != 1 {
		t.Fatalf(".goreleaser.yaml has %d builds, rendered %d", len(gotBuilds), len(wantBuilds))
	}
	gotBuild, _ := gotBuilds[0].(map[string]any)
	wantBuild, _ := wantBuilds[0].(map[string]any)
	for key, value := range wantBuild {
		if !reflect.DeepEqual(gotBuild[key], value) {
			t.Errorf(".goreleaser.yaml builds[0].%s = %v, rendered %v", key, gotBuild[key], value)
		}
	}
	if _, ok := got["signs"]; ok {
		t.Error(".goreleaser.yaml signs; the ship stage signs checksums.txt with minisign")
	}
}

func TestGoreleaserNeverRewritesTheReleaseToleomojaPublished(t *testing.T) {
	got := loadYAMLMap(t, []byte(readFile(t, goreleaserPath)))

	changelog, _ := got["changelog"].(map[string]any)
	if changelog["disable"] != true {
		t.Errorf("changelog = %v, want disable: true", got["changelog"])
	}
	release, _ := got["release"].(map[string]any)
	if release["mode"] != "append" || release["replace_existing_artifacts"] != true {
		t.Errorf("release = %v, want mode append replacing existing artifacts", got["release"])
	}
}

func TestReleaseAssetNamesMatchTheActionAndUpdate(t *testing.T) {
	got := loadYAMLMap(t, []byte(readFile(t, goreleaserPath)))
	_, action := loadAction(t)

	archives, _ := got["archives"].([]any)
	if len(archives) != 1 {
		t.Fatalf(".goreleaser.yaml has %d archives, want 1", len(archives))
	}
	archive, _ := archives[0].(map[string]any)
	if archive["name_template"] != "toleomoja_{{ .Os }}_{{ .Arch }}" ||
		!reflect.DeepEqual(archive["formats"], []any{"tar.gz"}) {
		t.Errorf("archive = %v, want toleomoja_<os>_<arch>.tar.gz", archive)
	}
	checksum, _ := got["checksum"].(map[string]any)
	if checksum["name_template"] != "checksums.txt" || checksum["algorithm"] != "sha256" {
		t.Errorf("checksum = %v, want sha256 checksums.txt", checksum)
	}
	for _, part := range []string{
		`asset="toleomoja_${goos}_${goarch}.tar.gz"`,
		"--pattern checksums.txt --pattern checksums.txt.minisig",
	} {
		if !strings.Contains(action, part) {
			t.Errorf("action.yml does not download %q", part)
		}
	}

	_, build, _ := loadStage(t, buildPath)
	if stage := findSelfStep(t, build, "stage").Run; !strings.Contains(stage, `"${dist}"/toleomoja_*.tar.gz "${dist}/checksums.txt"`) {
		t.Errorf("the build stages %q, not the archives and checksums.txt", stage)
	}
	_, ship, _ := loadStage(t, shipPath)
	if upload := findSelfStep(t, ship, "upload").Run; !strings.Contains(upload, "/checksums.txt.minisig") {
		t.Errorf("the ship stage uploads %q, not checksums.txt.minisig", upload)
	}

	builds, _ := got["builds"].([]any)
	if len(builds) != 1 {
		t.Fatalf(".goreleaser.yaml has %d builds, want 1", len(builds))
	}
	b, _ := builds[0].(map[string]any)
	goos, _ := b["goos"].([]any)
	goarch, _ := b["goarch"].([]any)
	for _, os := range []string{"linux", "darwin"} {
		if !slices.Contains(goos, any(os)) {
			t.Errorf(".goreleaser.yaml builds for no %s", os)
		}
	}
	for _, arch := range []string{"amd64", "arm64"} {
		if !slices.Contains(goarch, any(arch)) {
			t.Errorf(".goreleaser.yaml builds for no %s", arch)
		}
	}
}
