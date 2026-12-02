package distribution

import (
	"os"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	"go.vipengele.org/update"
	"go.vipengele.org/update/goreleaser"
	"go.yaml.in/yaml/v3"

	"github.com/vipengele/modyard/internal/app"
	"github.com/vipengele/modyard/internal/config"
)

const (
	repoRoot           = "../../../.."
	selfWorkflowPath   = "../../../../.github/workflows/modyard-release.yml"
	goreleaserPath     = "../../.goreleaser.yaml"
	releaseWorkflowUse = "./.github/workflows/release.yml"
)

// selfStep is a step of modyard-release.yml with the keys the tests read beyond [workflowStep].
type selfStep struct {
	ID   string            `yaml:"id"`
	Uses string            `yaml:"uses"`
	Run  string            `yaml:"run"`
	With map[string]string `yaml:"with"`
	Env  map[string]string `yaml:"env"`
}

type selfJob struct {
	If          string             `yaml:"if"`
	Uses        string             `yaml:"uses"`
	Needs       string             `yaml:"needs"`
	RunsOn      string             `yaml:"runs-on"`
	Permissions *map[string]string `yaml:"permissions"`
	With        map[string]string  `yaml:"with"`
	Secrets     map[string]string  `yaml:"secrets"`
	Steps       []selfStep         `yaml:"steps"`
}

type selfWorkflow struct {
	Permissions *map[string]string `yaml:"permissions"`
	Jobs        map[string]selfJob `yaml:"jobs"`
}

func loadSelfWorkflow(t *testing.T) (selfWorkflow, rawWorkflow, string) {
	t.Helper()
	w, raw := loadWorkflow(t, selfWorkflowPath)
	var s selfWorkflow
	if err := yaml.Unmarshal([]byte(raw), &s); err != nil {
		t.Fatal(err)
	}
	return s, w, raw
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
// update.Config modyard updates itself with: modyard's identity, the default asset and checksums
// names, and its embedded release key.
func renderedGoreleaser(t *testing.T) map[string]any {
	t.Helper()
	out, err := goreleaser.Render(update.Config{
		Identity:    app.Identity(),
		TrustedKeys: []string{readFile(t, keyPath)},
		StateDir:    t.TempDir(),
	}, goreleaser.Options{Main: "./cmd/modyard"})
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
		"    uses: ./.github/workflows/release.yml",
		"    steps:",
		"      - uses: actions/checkout@" + sha + " # v7.0.1",
		"      - uses: ./.modyard-action",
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
	job := selfJob{Steps: []selfStep{{ID: "one"}, {ID: "two", Run: "x"}}}
	if got := findSelfStep(t, job, "two"); got.Run != "x" {
		t.Errorf("findSelfStep = %+v", got)
	}
	if got := selfStepIDs(job); !slices.Equal(got, []string{"one", "two"}) {
		t.Errorf("selfStepIDs = %v", got)
	}
}

func TestSelfReleaseConfigReleasesModyardWithBareFloatingTags(t *testing.T) {
	cfg, err := config.Load(os.DirFS(repoRoot))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(cfg.Exclude, []string{"docs/spikes"}) {
		t.Errorf("exclude = %v", cfg.Exclude)
	}
	if len(cfg.Modules) != 1 {
		t.Fatalf(".modyard.yaml lists %d modules, want 1", len(cfg.Modules))
	}
	m := cfg.Modules[0]
	if m.Path != "source/modyard" || m.TagPrefix != "" || !m.FloatMajor || m.Fetchable {
		t.Errorf("module = %+v, want source/modyard with bare tags, float_major and not fetchable", m)
	}
}

func TestSelfReleaseRunsOnPullRequestsAndPushesToMain(t *testing.T) {
	_, w, raw := loadSelfWorkflow(t)

	if got := triggerNames(w); !slices.Equal(got, []string{"pull_request", "push"}) {
		t.Errorf("modyard-release.yml triggers = %v", got)
	}
	var push trigger
	node := w.On["push"]
	if err := node.Decode(&push); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(push.Branches, []string{"main"}) {
		t.Errorf("push branches = %v", push.Branches)
	}
	if strings.Contains(raw, "pull_request_target") {
		t.Error("modyard-release.yml mentions pull_request_target")
	}
}

func TestSelfReleaseCallsTheReleaseWorkflowAtThisCommitFromSource(t *testing.T) {
	s, _, _ := loadSelfWorkflow(t)

	job := s.Jobs["release"]
	if job.Uses != releaseWorkflowUse {
		t.Errorf("release job calls %q", job.Uses)
	}
	want := map[string]string{"modyard-ref": "${{ github.sha }}", "version": "source"}
	if !reflect.DeepEqual(job.With, want) {
		t.Errorf("release job with = %v, want %v", job.With, want)
	}
	secrets := map[string]string{
		"app-id":          "${{ secrets.MODYARD_APP_ID }}",
		"app-private-key": "${{ secrets.MODYARD_APP_PRIVATE_KEY }}",
	}
	if !reflect.DeepEqual(job.Secrets, secrets) {
		t.Errorf("release job secrets = %v", job.Secrets)
	}
}

func TestSelfReleaseGrantsExplicitPermissions(t *testing.T) {
	s, _, _ := loadSelfWorkflow(t)

	if s.Permissions == nil || len(*s.Permissions) != 0 {
		t.Errorf("workflow-level permissions = %v, want {}", s.Permissions)
	}
	if len(s.Jobs) != 2 {
		t.Errorf("modyard-release.yml has %d jobs, want 2", len(s.Jobs))
	}
	for name, job := range s.Jobs {
		if job.Permissions == nil || !reflect.DeepEqual(*job.Permissions, map[string]string{"contents": "write"}) {
			t.Errorf("job %s permissions = %v, want contents: write", name, job.Permissions)
		}
	}
}

func TestSelfReleaseBuildsBinariesOnlyForAPublishedRelease(t *testing.T) {
	s, _, _ := loadSelfWorkflow(t)

	job := s.Jobs["binaries"]
	if job.Needs != "release" {
		t.Errorf("binaries needs %q", job.Needs)
	}
	want := "github.event_name == 'push' && needs.release.outputs.released != '' && " +
		"needs.release.outputs.released != '[]'"
	if got := normaliseIf(job.If); got != want {
		t.Errorf("binaries if = %q, want %q", got, want)
	}
	if job.RunsOn != "ubuntu-latest" {
		t.Errorf("binaries runs on %q", job.RunsOn)
	}
}

func TestSelfReleaseSignsChecksumsBeforeUploadingThem(t *testing.T) {
	s, _, _ := loadSelfWorkflow(t)
	job := s.Jobs["binaries"]
	ids := selfStepIDs(job)

	for _, order := range [][2]string{
		{"tag", "goreleaser"},
		{"goreleaser", "sign"},
		{"install-minisign", "sign"},
		{"sign", "upload"},
	} {
		if err := checkOrder(ids, order[0], order[1]); err != nil {
			t.Error(err)
		}
	}

	// goreleaser publishing on its own would put checksums.txt on the release before its signature.
	if args := strings.Fields(findSelfStep(t, job, "goreleaser").With["args"]); !slices.Contains(args, "--skip=publish") {
		t.Errorf("goreleaser args = %v, want --skip=publish", args)
	}
	for _, s := range job.Steps {
		if s.ID != "upload" && strings.Contains(s.Run, "gh release") {
			t.Errorf("step %q touches the release", s.ID)
		}
	}

	upload := findSelfStep(t, job, "upload").Run
	for _, part := range []string{"--clobber", "modyard_*.tar.gz", "checksums.txt", "checksums.txt.minisig"} {
		if !strings.Contains(upload, part) {
			t.Errorf("upload step does not upload %q", part)
		}
	}
	sign := findSelfStep(t, job, "sign").Run
	if !strings.Contains(sign, "-S ") || !strings.Contains(sign, "-x \"${dist}/checksums.txt.minisig\"") {
		t.Errorf("sign step does not write checksums.txt.minisig: %q", sign)
	}
	if !strings.Contains(sign, "-V -p source/modyard/internal/app/minisign.pub") {
		t.Error("sign step does not verify the signature with the key the binaries embed")
	}
}

func TestSelfReleaseBuildsTheReleasedTag(t *testing.T) {
	s, _, _ := loadSelfWorkflow(t)
	job := s.Jobs["binaries"]

	tag := findSelfStep(t, job, "tag")
	if tag.Env["RELEASED"] != "${{ needs.release.outputs.released }}" {
		t.Errorf("tag step reads %q", tag.Env["RELEASED"])
	}
	if !strings.Contains(tag.Run, `^v[0-9]+\.[0-9]+\.[0-9]+$`) {
		t.Error("tag step does not check the tag is vX.Y.Z")
	}

	var checkouts int
	for _, st := range job.Steps {
		if !strings.HasPrefix(st.Uses, "actions/checkout@") {
			continue
		}
		checkouts++
		if st.With["ref"] != "refs/tags/${{ steps.tag.outputs.tag }}" {
			t.Errorf("binaries checks out %q", st.With["ref"])
		}
	}
	if checkouts != 1 {
		t.Errorf("binaries has %d checkouts, want 1", checkouts)
	}

	g := findSelfStep(t, job, "goreleaser")
	if g.Env["GORELEASER_CURRENT_TAG"] != "${{ steps.tag.outputs.tag }}" {
		t.Errorf("goreleaser releases %q", g.Env["GORELEASER_CURRENT_TAG"])
	}
	if !regexp.MustCompile(`^v\d+\.\d+\.\d+$`).MatchString(g.With["version"]) {
		t.Errorf("goreleaser version %q is not pinned", g.With["version"])
	}
	if g.With["workdir"] != "source/modyard" || !strings.Contains(g.With["args"], "--config .goreleaser.yaml") {
		t.Errorf("goreleaser runs with %v", g.With)
	}
}

func TestSelfReleaseInstallsTheMinisignTheActionPins(t *testing.T) {
	s, _, _ := loadSelfWorkflow(t)
	a, _ := loadAction(t)

	got := findSelfStep(t, s.Jobs["binaries"], "install-minisign").Env
	want := findStep(t, a, "install-minisign").Env
	if got["MINISIGN_URL"] != want["MINISIGN_LINUX_URL"] || got["MINISIGN_SHA256"] != want["MINISIGN_LINUX_SHA256"] {
		t.Errorf("modyard-release.yml installs %v, the action pins %s at %s",
			got, want["MINISIGN_LINUX_URL"], want["MINISIGN_LINUX_SHA256"])
	}
}

func TestSelfReleaseChecksOutWithoutCredentials(t *testing.T) {
	s, _, _ := loadSelfWorkflow(t)

	for name, job := range s.Jobs {
		for _, st := range job.Steps {
			if strings.HasPrefix(st.Uses, "actions/checkout@") && st.With["persist-credentials"] != "false" {
				t.Errorf("job %s has a checkout that persists credentials", name)
			}
		}
	}
}

func TestSelfReleaseUsesArePinnedToACommitWithAVersionComment(t *testing.T) {
	s, _, raw := loadSelfWorkflow(t)

	var parsed int
	for _, job := range s.Jobs {
		for _, st := range job.Steps {
			if st.Uses != "" && !strings.HasPrefix(st.Uses, "./") {
				parsed++
			}
		}
	}
	pinned, errs := externalUses(raw)
	for _, err := range errs {
		t.Error(err)
	}
	if parsed == 0 || pinned != parsed {
		t.Errorf("found %d pinned uses lines but %d uses steps", pinned, parsed)
	}
}

func TestSelfReleaseScriptsHoldNoExpressions(t *testing.T) {
	_, w, _ := loadSelfWorkflow(t)
	if got := expressionsInRun(w); len(got) != 0 {
		t.Errorf("run scripts hold expressions: %v", got)
	}
}

func TestSelfReleaseReadsOnlyItsOwnSecretsAndOnlyThroughEnv(t *testing.T) {
	s, _, raw := loadSelfWorkflow(t)

	want := []string{"MODYARD_APP_ID", "MODYARD_APP_PRIVATE_KEY", "MODYARD_MINISIGN_KEY", "MODYARD_MINISIGN_PASSWORD"}
	if got := secretNames(raw); !slices.Equal(got, want) {
		t.Errorf("modyard-release.yml refers to secrets %v, want %v", got, want)
	}
	for name, job := range s.Jobs {
		for _, st := range job.Steps {
			for k, v := range st.With {
				if strings.Contains(v, "secrets.") {
					t.Errorf("job %s step %q passes a secret as with.%s", name, st.ID, k)
				}
			}
			for k, v := range st.Env {
				if strings.Contains(v, "secrets.") && st.ID != "sign" {
					t.Errorf("job %s step %q reads a secret into %s", name, st.ID, k)
				}
				if strings.Contains(strings.ToLower(k), "token") && v != "${{ github.token }}" {
					t.Errorf("job %s step %q sets %s to %q, not github.token", name, st.ID, k, v)
				}
			}
		}
	}
}

func TestGoreleaserBuildsWhatModyardUpdateSelects(t *testing.T) {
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
		t.Error(".goreleaser.yaml signs; the workflow signs checksums.txt with minisign")
	}
}

func TestGoreleaserNeverRewritesTheReleaseModyardPublished(t *testing.T) {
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
	if archive["name_template"] != "modyard_{{ .Os }}_{{ .Arch }}" ||
		!reflect.DeepEqual(archive["formats"], []any{"tar.gz"}) {
		t.Errorf("archive = %v, want modyard_<os>_<arch>.tar.gz", archive)
	}
	checksum, _ := got["checksum"].(map[string]any)
	if checksum["name_template"] != "checksums.txt" || checksum["algorithm"] != "sha256" {
		t.Errorf("checksum = %v, want sha256 checksums.txt", checksum)
	}
	for _, part := range []string{
		`asset="modyard_${goos}_${goarch}.tar.gz"`,
		"--pattern checksums.txt --pattern checksums.txt.minisig",
	} {
		if !strings.Contains(action, part) {
			t.Errorf("action.yml does not download %q", part)
		}
	}

	builds, _ := got["builds"].([]any)
	if len(builds) != 1 {
		t.Fatalf(".goreleaser.yaml has %d builds, want 1", len(builds))
	}
	build, _ := builds[0].(map[string]any)
	goos, _ := build["goos"].([]any)
	goarch, _ := build["goarch"].([]any)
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
