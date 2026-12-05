package platformtest

import (
	"io"
	"strings"
	"testing"

	"github.com/pedromvgomes/toleo/internal/output"
	"github.com/pedromvgomes/toleo/internal/platform"
)

// Factory returns a platform that reports scene, with the target of its exports wherever
// suits the implementation when scene.EnvFile is set, and a function that returns the lines
// the platform has exported so far, as KEY=VALUE lines in export order.
type Factory func(t testing.TB, scene Scene) (p platform.Platform, exported func() string)

// Run holds a platform.Platform to the behaviour the commands rely on. newPlatform
// builds a fresh platform for each check, so a check never sees what another left
// behind. It takes a testing.TB, so a test of the suite itself can hand it a recorder
// and watch it fail.
func Run(t testing.TB, newPlatform Factory) {
	t.Helper()
	for _, c := range []func(testing.TB, Factory){
		reportsItsScene,
		providesNothingOutsideARun,
		exportsInOrder,
		exportsNothingInADryRun,
		refusesALineBreak,
		exportsNowhereWithoutATarget,
	} {
		c(t, newPlatform)
	}
}

// full is a scene that provides every value.
func full() Scene {
	return Scene{
		Repository: "o/r",
		RunURL:     "https://github.com/o/r/actions/runs/42",
		TempDir:    "/runner/temp",
		EnvFile:    "/runner/env",
	}
}

// expect reports a failure when ok is false.
func expect(t testing.TB, ok bool, format string, args ...any) {
	t.Helper()
	if !ok {
		t.Errorf(format, args...)
	}
}

func reportsItsScene(t testing.TB, newPlatform Factory) {
	t.Helper()
	s := full()
	p, _ := newPlatform(t, s)
	got, ok := p.Repository()
	expect(t, ok && got == s.Repository, "Repository = %q, %v; want %q", got, ok, s.Repository)
	got, ok = p.RunURL()
	expect(t, ok && got == s.RunURL, "RunURL = %q, %v; want %q", got, ok, s.RunURL)
	got, ok = p.TempDir()
	expect(t, ok && got == s.TempDir, "TempDir = %q, %v; want %q", got, ok, s.TempDir)
}

func providesNothingOutsideARun(t testing.TB, newPlatform Factory) {
	t.Helper()
	p, _ := newPlatform(t, Scene{})
	for name, read := range map[string]func() (string, bool){
		"Repository": p.Repository, "RunURL": p.RunURL, "TempDir": p.TempDir,
	} {
		got, ok := read()
		expect(t, !ok && got == "", "%s = %q, %v; want nothing", name, got, ok)
	}
}

func exportsInOrder(t testing.TB, newPlatform Factory) {
	t.Helper()
	s := full()
	p, exported := newPlatform(t, s)
	target, err := p.ExportEnv([]platform.Var{{Key: "A", Value: "1"}, {Key: "B", Value: "x y"}}, output.Real{})
	expect(t, err == nil && target != "", "ExportEnv = %q, %v; want a target", target, err)
	again, err := p.ExportEnv([]platform.Var{{Key: "C", Value: ""}}, output.Real{})
	expect(t, err == nil && again == target, "second ExportEnv = %q, %v; want %q", again, err, target)
	want := "A=1\nB=x y\nC=\n"
	expect(t, exported() == want, "exported %q, want %q", exported(), want)
}

func exportsNothingInADryRun(t testing.TB, newPlatform Factory) {
	t.Helper()
	s := full()
	p, exported := newPlatform(t, s)
	var out strings.Builder
	target, err := p.ExportEnv([]platform.Var{{Key: "A", Value: "1"}}, output.NewDryRun(&out))
	expect(t, err == nil && target != "", "dry-run ExportEnv = %q, %v; want a target", target, err)
	expect(t, exported() == "", "a dry run exported %q", exported())
	expect(t, strings.HasPrefix(out.String(), "would "), "a dry run reported %q, want a step it would take", out.String())
}

func refusesALineBreak(t testing.TB, newPlatform Factory) {
	t.Helper()
	s := full()
	p, exported := newPlatform(t, s)
	for _, v := range []string{"a\nb", "a\rb"} {
		_, err := p.ExportEnv([]platform.Var{{Key: "A", Value: "1"}, {Key: "B", Value: v}}, output.Real{})
		expect(t, err != nil, "ExportEnv accepted the value %q", v)
	}
	expect(t, exported() == "", "a refused export left %q", exported())
}

func exportsNowhereWithoutATarget(t testing.TB, newPlatform Factory) {
	t.Helper()
	s := full()
	s.EnvFile = ""
	p, exported := newPlatform(t, s)
	target, err := p.ExportEnv([]platform.Var{{Key: "A", Value: "1"}}, output.NewDryRun(io.Discard))
	expect(t, err == nil && target == "", "ExportEnv = %q, %v; want no target", target, err)
	_, err = p.ExportEnv([]platform.Var{{Key: "A", Value: "1"}}, output.Real{})
	expect(t, err == nil && exported() == "", "ExportEnv without a target exported %q, %v", exported(), err)
}
