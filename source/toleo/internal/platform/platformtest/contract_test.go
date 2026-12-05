package platformtest

import (
	"fmt"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/pedromvgomes/toleo/internal/output"
	"github.com/pedromvgomes/toleo/internal/platform"
)

func fakeFactory(t testing.TB, scene Scene) (platform.Platform, func() string) {
	f := NewFake(scene)
	return f, f.Exported
}

func TestFakePassesTheContract(t *testing.T) {
	Run(t, fakeFactory)
}

// recorder is a testing.TB that records failures instead of failing the test that runs
// the suite.
type recorder struct {
	testing.TB
	failures []string
	helpers  map[string]bool
}

// Helper records the name of the function that called it.
func (r *recorder) Helper() {
	pc, _, _, _ := runtime.Caller(1)
	name := runtime.FuncForPC(pc).Name()
	if r.helpers == nil {
		r.helpers = map[string]bool{}
	}
	r.helpers[name[strings.LastIndex(name, ".")+1:]] = true
}

func (r *recorder) Errorf(format string, args ...any) {
	r.failures = append(r.failures, fmt.Sprintf(format, args...))
}

// record runs the suite on newPlatform and returns the recorder that watched it.
func record(newPlatform Factory) *recorder {
	r := &recorder{}
	Run(r, newPlatform)
	return r
}

// failing runs the suite on newPlatform and returns what it reported.
func failing(newPlatform Factory) []string {
	return record(newPlatform).failures
}

func TestEveryHelperOfTheSuiteMarksItself(t *testing.T) {
	r := record(fakeFactory)
	for _, name := range []string{
		"Run", "expect", "reportsItsScene", "providesNothingOutsideARun", "exportsInOrder",
		"exportsNothingInADryRun", "refusesALineBreak", "exportsNowhereWithoutATarget",
	} {
		if !r.helpers[name] {
			t.Errorf("%s never calls Helper", name)
		}
	}
}

// broken is a platform that reports and exports wrongly in the ways its fields say.
type broken struct {
	*Fake
	silent     bool
	dryExports bool
	acceptsNL  bool
	runURL     bool
	tempDir    bool
	noTarget   bool
	noReport   bool
}

func (b *broken) RunURL() (string, bool) {
	if got, ok := b.Fake.RunURL(); b.runURL && ok {
		return got + "/other", true
	}
	return b.Fake.RunURL()
}

func (b *broken) TempDir() (string, bool) {
	if got, ok := b.Fake.TempDir(); b.tempDir && ok {
		return got + "/other", true
	}
	return b.Fake.TempDir()
}

func (b *broken) Repository() (string, bool) {
	if b.silent {
		return "", false
	}
	return "other/repo", true
}

func (b *broken) ExportEnv(vars []platform.Var, e output.Effects) (string, error) {
	if b.acceptsNL {
		for _, v := range vars {
			fmt.Fprintf(&b.exported, "%s=%s\n", v.Key, v.Value)
		}
		return b.scene.EnvFile, nil
	}
	if b.noTarget {
		_, err := b.Fake.ExportEnv(vars, e)
		return "", err
	}
	if _, real := e.(output.Real); b.noReport && !real {
		return b.scene.EnvFile, nil
	}
	if b.dryExports {
		fmt.Fprintf(&b.exported, "stray\n")
	}
	return b.Fake.ExportEnv(vars, e)
}

func TestTheContractFailsAPlatformThatBreaksIt(t *testing.T) {
	for name, tc := range map[string]struct {
		make func(Scene) *broken
		want string
	}{
		"wrong repository":    {func(s Scene) *broken { return &broken{Fake: NewFake(s)} }, "Repository"},
		"no repository":       {func(s Scene) *broken { return &broken{Fake: NewFake(s), silent: true} }, "Repository"},
		"line break accepted": {func(s Scene) *broken { return &broken{Fake: NewFake(s), acceptsNL: true} }, "ExportEnv accepted"},
		"wrong run url":       {func(s Scene) *broken { return &broken{Fake: NewFake(s), runURL: true} }, "RunURL"},
		"wrong temp dir":      {func(s Scene) *broken { return &broken{Fake: NewFake(s), tempDir: true} }, "TempDir"},
		"no target":           {func(s Scene) *broken { return &broken{Fake: NewFake(s), noTarget: true} }, "ExportEnv = "},
		"dry run is silent":   {func(s Scene) *broken { return &broken{Fake: NewFake(s), noReport: true} }, "a dry run reported"},
		"dry run exports":     {func(s Scene) *broken { return &broken{Fake: NewFake(s), dryExports: true} }, "a dry run exported"},
	} {
		got := failing(func(_ testing.TB, s Scene) (platform.Platform, func() string) {
			b := tc.make(s)
			return b, b.Exported
		})
		if !slices.ContainsFunc(got, func(f string) bool { return strings.HasPrefix(f, tc.want) }) {
			t.Errorf("%s: failures = %q, want one starting %q", name, got, tc.want)
		}
	}
}
