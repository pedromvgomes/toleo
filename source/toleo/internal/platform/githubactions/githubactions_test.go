package githubactions

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/pedromvgomes/toleo/internal/output"
	"github.com/pedromvgomes/toleo/internal/platform"
	"github.com/pedromvgomes/toleo/internal/platform/platformtest"
)

func lookupOf(env map[string]string) Lookup {
	return func(key string) (string, bool) {
		v, ok := env[key]
		return v, ok
	}
}

// envFor returns the environment of a run that reports scene, with the environment
// file at a real path when the scene names one.
func envFor(scene platformtest.Scene) map[string]string {
	env := map[string]string{}
	if scene.Repository != "" {
		env[RepositoryVar] = scene.Repository
	}
	if scene.RunURL != "" {
		env[ServerURLVar] = "https://github.com/"
		env[RunIDVar] = "42"
	}
	if scene.TempDir != "" {
		env[TempDirVar] = scene.TempDir
	}
	if scene.EnvFile != "" {
		env[EnvFileVar] = scene.EnvFile
	}
	return env
}

func TestGitHubActionsPassesTheContract(t *testing.T) {
	platformtest.Run(t, func(t testing.TB, scene platformtest.Scene) (platform.Platform, func() string) {
		file := ""
		if scene.EnvFile != "" {
			file = filepath.Join(t.TempDir(), "github_env")
			scene.EnvFile = file
		}
		exported := func() string {
			data, err := os.ReadFile(filepath.Clean(file))
			if err != nil {
				return ""
			}
			return string(data)
		}
		return New(lookupOf(envFor(scene))), exported
	})
}

func TestRunURLNeedsEveryVariable(t *testing.T) {
	full := map[string]string{ServerURLVar: "https://ghe.example/", RepositoryVar: "o/r", RunIDVar: "7"}
	got, ok := New(lookupOf(full)).RunURL()
	if !ok || got != "https://ghe.example/o/r/actions/runs/7" {
		t.Errorf("RunURL = %q, %v", got, ok)
	}
	for _, missing := range []string{ServerURLVar, RepositoryVar, RunIDVar} {
		env := map[string]string{}
		for k, v := range full {
			if k != missing {
				env[k] = v
			}
		}
		if got, ok := New(lookupOf(env)).RunURL(); ok || got != "" {
			t.Errorf("RunURL without %s = %q, %v; want none", missing, got, ok)
		}
	}
}

func TestAnEmptyVariableIsNotProvided(t *testing.T) {
	p := New(lookupOf(map[string]string{RepositoryVar: "", TempDirVar: "", EnvFileVar: ""}))
	if v, ok := p.Repository(); ok || v != "" {
		t.Errorf("Repository = %q, %v", v, ok)
	}
	if v, ok := p.TempDir(); ok || v != "" {
		t.Errorf("TempDir = %q, %v", v, ok)
	}
	if target, err := p.ExportEnv([]platform.Var{{Key: "A", Value: "1"}}, output.Real{}); target != "" || err != nil {
		t.Errorf("ExportEnv = %q, %v", target, err)
	}
}

func TestExportEnvNamesTheStepItWouldTake(t *testing.T) {
	file := filepath.Join(t.TempDir(), "env")
	var out strings.Builder
	_, err := New(lookupOf(map[string]string{EnvFileVar: file})).ExportEnv(
		[]platform.Var{{Key: "A", Value: "1"}, {Key: "B", Value: "2"}}, output.NewDryRun(&out))
	if want := "would append A, B to " + file + "\n"; err != nil || out.String() != want {
		t.Errorf("dry run = %q, %v; want %q", out.String(), err, want)
	}
}

func TestExportEnvReportsAFileItCannotWrite(t *testing.T) {
	file := filepath.Join(t.TempDir(), "missing", "env")
	target, err := New(lookupOf(map[string]string{EnvFileVar: file})).ExportEnv(
		[]platform.Var{{Key: "A", Value: "1"}}, output.Real{})
	if target != file || err == nil || !strings.Contains(err.Error(), "append to "+file) {
		t.Errorf("ExportEnv = %q, %v", target, err)
	}
}

func TestAppendFileAppendsAndCreatesPrivately(t *testing.T) {
	name := filepath.Join(t.TempDir(), "env")
	for _, line := range []string{"A=1\n", "B=2\n"} {
		if err := appendFile(name, []byte(line)); err != nil {
			t.Fatal(err)
		}
	}
	if data, err := os.ReadFile(name); err != nil || string(data) != "A=1\nB=2\n" {
		t.Errorf("file = %q, %v", data, err)
	}
	if info, err := os.Stat(name); err != nil || info.Mode().Perm() != 0o600 {
		t.Errorf("mode = %v, %v", info, err)
	}
	if err := appendFile(filepath.Join(name, "under-a-file"), nil); err == nil {
		t.Error("want an error for a path under a file")
	}
}

func TestFromGetenvReadsAnUnsetVariableAsEmpty(t *testing.T) {
	env := map[string]string{RepositoryVar: "o/r"}
	p := FromGetenv(func(k string) string { return env[k] })
	if got, ok := p.Repository(); !ok || got != "o/r" {
		t.Errorf("Repository = %q, %v", got, ok)
	}
	if got, ok := p.TempDir(); ok || got != "" {
		t.Errorf("TempDir = %q, %v", got, ok)
	}
}
