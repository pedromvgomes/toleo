package githubactions

import (
	"os"
	"slices"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

// actionSteps parses the rendered install action of repository.
func actionSteps(t *testing.T, repository string) []step {
	t.Helper()
	var action struct {
		Runs struct {
			Using string `yaml:"using"`
			Steps []step `yaml:"steps"`
		} `yaml:"runs"`
	}
	if err := yaml.Unmarshal(renderAll(t, diamond(), repository)[ActionPath], &action); err != nil {
		t.Fatal(err)
	}
	if action.Runs.Using != "composite" {
		t.Fatalf("the action uses %q, want composite", action.Runs.Using)
	}
	return action.Runs.Steps
}

// stepIndex returns the position of the step with id, or fails.
func stepIndex(t *testing.T, steps []step, id string) int {
	t.Helper()
	for i, s := range steps {
		if s.ID == id {
			return i
		}
	}
	t.Fatalf("no step %q", id)
	return -1
}

// embeddedKey is the base64 key line of the public key every toleo binary embeds.
func embeddedKey(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile("../../app/minisign.pub")
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	return lines[len(lines)-1]
}

func TestTheActionVerifiesWithTheEmbeddedPublicKey(t *testing.T) {
	if signingKey != embeddedKey(t) {
		t.Fatalf("the tests sign with %q, not the embedded key", signingKey)
	}
	steps := actionSteps(t, "o/r")
	if got := steps[stepIndex(t, steps, "verify-signature")].Env["TOLEO_PUBLIC_KEY"]; got != embeddedKey(t) {
		t.Errorf("TOLEO_PUBLIC_KEY = %q, want the key of internal/app/minisign.pub", got)
	}
}

func TestTheActionDownloadsVerifiesThenInstalls(t *testing.T) {
	steps := actionSteps(t, "o/r")
	order := []string{"install-minisign", "download", "verify-signature", "verify-checksum", "install"}
	last := -1
	for _, id := range order {
		i := stepIndex(t, steps, id)
		if i <= last {
			t.Errorf("step %s is at %d, not after the step before it (%d)", id, i, last)
		}
		last = i
	}
	if last != len(steps)-1 {
		t.Errorf("the action has steps after install: %d steps", len(steps))
	}
}

func TestTheActionVerifiesTheSignatureBeforeTheChecksumAndInstallsOnlyThen(t *testing.T) {
	steps := actionSteps(t, "o/r")
	sig := steps[stepIndex(t, steps, "verify-signature")]
	if !strings.Contains(sig.Run, `-V -P "$TOLEO_PUBLIC_KEY"`) || !strings.Contains(sig.Run, "checksums.txt.minisig") {
		t.Errorf("the signature step does not verify checksums.txt.minisig with the key:\n%s", sig.Run)
	}
	if sig.Env["MINISIGN"] != "${{ steps.install-minisign.outputs.path }}" {
		t.Errorf("the signature is verified with %q, not the minisign the action installed", sig.Env["MINISIGN"])
	}
	sum := steps[stepIndex(t, steps, "verify-checksum")]
	if !strings.Contains(sum.Run, "checksums.txt") || !strings.Contains(sum.Run, "exit 1") {
		t.Errorf("the checksum step does not compare against checksums.txt:\n%s", sum.Run)
	}
	install := steps[stepIndex(t, steps, "install")]
	if !strings.Contains(install.Run, `RUNNER_TEMP`) || !strings.Contains(install.Run, `GITHUB_PATH`) {
		t.Errorf("the install step does not install into RUNNER_TEMP and the PATH:\n%s", install.Run)
	}
}

func TestTheActionDownloadsTheReleaseOfTheUpstreamRepositoryWithRetries(t *testing.T) {
	steps := actionSteps(t, "o/r")
	dl := steps[stepIndex(t, steps, "download")]
	for _, want := range []string{"gh release download --repo pedromvgomes/toleo", "--clobber", "--pattern checksums.txt.minisig", "--pattern checksums.txt", `--pattern "$asset"`, "attempt"} {
		if !strings.Contains(dl.Run, want) {
			t.Errorf("the download step lacks %q:\n%s", want, dl.Run)
		}
	}
	if dl.Env["GH_TOKEN"] != "${{ github.token }}" {
		t.Errorf("GH_TOKEN = %q", dl.Env["GH_TOKEN"])
	}
}

func TestTheActionNeverPinsTheLocalToolchain(t *testing.T) {
	for path, content := range renderAll(t, diamond(), "o/r") {
		if strings.Contains(string(content), "GOTOOLCHAIN") {
			t.Errorf("%s sets GOTOOLCHAIN", path)
		}
	}
	for path, content := range renderAll(t, diamond(), SourceRepository) {
		if strings.Contains(string(content), "GOTOOLCHAIN") {
			t.Errorf("%s sets GOTOOLCHAIN", path)
		}
	}
}

func TestTheSourceBuildIsRenderedOnlyForTheSourceRepository(t *testing.T) {
	for repository, source := range map[string]bool{
		"o/r":                     false,
		"pedromvgomes/toleo-fork": false,
		"someone/toleo":           false,
		"":                        false,
		SourceRepository:          true,
		"PedroMVGomes/Toleo":      true,
	} {
		steps := actionSteps(t, repository)
		var setupGo, build, download bool
		for _, s := range steps {
			if strings.HasPrefix(s.Uses, "actions/setup-go@") && s.With["go-version-file"] == "source/toleo/go.mod" {
				setupGo = true
			}
			if strings.Contains(s.Run, "CGO_ENABLED=0 GOWORK=off go -C source/toleo build") {
				build = true
			}
			if s.ID == "download" {
				download = true
			}
		}
		if setupGo != source || build != source || download == source {
			t.Errorf("repository %q: setup-go %v, build %v, download %v; want the source build %v", repository, setupGo, build, download, source)
		}
	}
}

func TestTheSourceBuildPutsToleoOnThePathAfterSettingUpGo(t *testing.T) {
	steps := actionSteps(t, SourceRepository)
	if len(steps) != 2 || !strings.HasPrefix(steps[0].Uses, "actions/setup-go@") || !strings.Contains(steps[1].Run, "GITHUB_PATH") {
		t.Errorf("steps = %+v, want setup-go and then a build that adds toleo to the PATH", steps)
	}
}

func TestTheActionIsManagedAndStatesItsTrust(t *testing.T) {
	for _, repository := range []string{"o/r", SourceRepository} {
		content := string(renderAll(t, diamond(), repository)[ActionPath])
		first, _, _ := strings.Cut(content, "\n")
		if !strings.HasPrefix(first, "# Managed by toleo") {
			t.Errorf("first line = %q", first)
		}
		if !slices.Contains(strings.Split(content, "\n"), "name: toleo") {
			t.Error("the action is not named toleo")
		}
	}
}
