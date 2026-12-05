package distribution

import (
	"flag"
	"os"
	"strings"
	"testing"

	"go.vipengele.org/update"
	"go.vipengele.org/update/installscript"

	"github.com/pedromvgomes/toleo/internal/app"
)

const installScriptPath = repoRoot + "/install.sh"

// updateInstallScript rewrites the committed install.sh with the rendering, as
// `go -C source/toleo test ./internal/distribution -run TestInstallScript -update-install-script`.
var updateInstallScript = flag.Bool("update-install-script", false, "rewrite install.sh with what installscript renders")

// renderedInstallScript is the script go.vipengele.org/update/installscript renders from the
// update.Config toleo updates itself with, so the installer and `toleo update` trust the same key
// and name the same asset.
func renderedInstallScript(t *testing.T) string {
	t.Helper()
	out, err := installscript.Render(update.Config{
		Identity:    app.Identity(),
		TrustedKeys: []string{readFile(t, keyPath)},
		StateDir:    t.TempDir(),
	})
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func TestInstallScriptIsWhatInstallscriptRenders(t *testing.T) {
	want := renderedInstallScript(t)
	if *updateInstallScript {
		if err := os.WriteFile(installScriptPath, []byte(want), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	got := readFile(t, installScriptPath)
	if got != want {
		t.Error("install.sh differs from what installscript renders for toleo; regenerate it with " +
			"`go -C source/toleo test ./internal/distribution -run TestInstallScript -update-install-script`")
	}
}

func TestInstallScriptIsExecutable(t *testing.T) {
	info, err := os.Stat(installScriptPath)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm()&0o111 == 0 {
		t.Errorf("install.sh has mode %v, not executable", info.Mode().Perm())
	}
}

func TestInstallScriptVerifiesWhatToleoReleases(t *testing.T) {
	script := readFile(t, installScriptPath)
	for name, want := range map[string]string{
		"the owner of the releases":              "owner='pedromvgomes'",
		"the repository of the releases":         "repo='toleo'",
		"the key every release is signed with":   app.SigningKey(),
		"the checksums file":                     "checksums='checksums.txt'",
		"the signature of the checksums file":    "signature=$checksums.minisig",
		"the explicit way to skip the signature": "TOLEO_ALLOW_UNSIGNED",
		"the version override":                   "TOLEO_VERSION",
		"the install directory override":         "TOLEO_INSTALL_DIR",
	} {
		if !strings.Contains(script, want) {
			t.Errorf("install.sh does not carry %s (%q)", name, want)
		}
	}
	if strings.Contains(script, "-----BEGIN") || strings.Contains(script, "untrusted comment") {
		t.Error("install.sh embeds more than the key line of the public key")
	}
}
