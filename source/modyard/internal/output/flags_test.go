package output

import (
	"bytes"
	"context"
	"reflect"
	"testing"

	cli "go.vipengele.org/cli/core"
	"go.vipengele.org/cli/spec"
)

// runCommand executes a command listing both flags in-process and returns what
// it saw, with its standard output and standard error.
func runCommand(t *testing.T, args ...string) (jsonMode bool, planned []string, stdout, stderr string) {
	t.Helper()
	var out, errb bytes.Buffer
	app := cli.New(spec.Identity{Name: "t", Owner: "o", Repo: "t", EnvPrefix: "T", DirName: "t"})
	app.Add(&spec.Command{
		Name:    "go",
		Summary: "runs a step",
		Flags:   []spec.Flag{JSONFlag, DryRunFlag},
		Run: func(_ context.Context, inv *spec.Invocation) error {
			jsonMode = PrinterFor(inv).JSON()
			e := EffectsFor(inv)
			if err := e.Do("step", func() error { return nil }); err != nil {
				return err
			}
			planned = Planned(e)
			return nil
		},
	})
	if code := app.ExecuteArgs(&spec.Env{Stdout: &out, Stderr: &errb}, append([]string{"go"}, args...)); code != 0 {
		t.Fatalf("exit %d: %s", code, errb.String())
	}
	return jsonMode, planned, out.String(), errb.String()
}

func TestFlagsDefaultToHumanAndReal(t *testing.T) {
	j, planned, out, _ := runCommand(t)
	if j || planned != nil || out != "" {
		t.Fatalf("json=%t planned=%v out=%q", j, planned, out)
	}
}

func TestJSONFlagSelectsJSON(t *testing.T) {
	if j, _, _, _ := runCommand(t, "--json"); !j {
		t.Fatal("--json did not reach the run function")
	}
}

func TestDryRunFlagSelectsDryRun(t *testing.T) {
	_, planned, out, _ := runCommand(t, "--dry-run")
	if !reflect.DeepEqual(planned, []string{"step"}) || out != "would step\n" {
		t.Fatalf("planned=%v out=%q", planned, out)
	}
}

func TestDryRunWithJSONKeepsStdoutClean(t *testing.T) {
	j, planned, out, errs := runCommand(t, "--json", "--dry-run")
	if !j || !reflect.DeepEqual(planned, []string{"step"}) || out != "" || errs != "would step\n" {
		t.Fatalf("json=%t planned=%v out=%q err=%q", j, planned, out, errs)
	}
}
