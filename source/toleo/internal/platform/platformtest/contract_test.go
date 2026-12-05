package platformtest

import (
	"fmt"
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
}

func (r *recorder) Helper() {}

func (r *recorder) Errorf(format string, args ...any) {
	r.failures = append(r.failures, fmt.Sprintf(format, args...))
}

// failing runs the suite on newPlatform and returns what it reported.
func failing(newPlatform Factory) []string {
	r := &recorder{}
	Run(r, newPlatform)
	return r.failures
}

// broken is a platform that reports and exports wrongly in the ways its fields say.
type broken struct {
	*Fake
	silent     bool
	dryExports bool
	acceptsNL  bool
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
		"line break accepted": {func(s Scene) *broken { return &broken{Fake: NewFake(s), acceptsNL: true} }, "accepted"},
		"dry run exports":     {func(s Scene) *broken { return &broken{Fake: NewFake(s), dryExports: true} }, "exported"},
	} {
		got := failing(func(_ testing.TB, s Scene) (platform.Platform, func() string) {
			b := tc.make(s)
			return b, b.Exported
		})
		if len(got) == 0 || !strings.Contains(strings.Join(got, "\n"), tc.want) {
			t.Errorf("%s: failures = %q, want one naming %q", name, got, tc.want)
		}
	}
}
