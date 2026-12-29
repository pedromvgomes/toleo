package version

import (
	"strings"
	"testing"

	"github.com/pedromvgomes/toleo/internal/commits"
)

func TestBumpString(t *testing.T) {
	cases := map[Bump]string{None: "none", Patch: "patch", Minor: "minor", Major: "major", Bump(9): "Bump(9)"}
	for b, want := range cases {
		if got := b.String(); got != want {
			t.Errorf("Bump(%d).String() = %q, want %q", int(b), got, want)
		}
	}
}

func TestSuggest(t *testing.T) {
	feat := commits.Message{Type: "feat", Conventional: true}
	fix := commits.Message{Type: "fix", Conventional: true}
	chore := commits.Message{Type: "chore", Conventional: true}
	plain := commits.Message{Subject: "update stuff"}
	breaking := commits.Message{Type: "fix", Breaking: true, Conventional: true}
	cases := []struct {
		name string
		msgs []commits.Message
		want Bump
	}{
		{"no commits", nil, None},
		{"empty slice", []commits.Message{}, None},
		{"feat is minor", []commits.Message{feat}, Minor},
		{"fix is patch", []commits.Message{fix}, Patch},
		{"chore is patch", []commits.Message{chore}, Patch},
		{"non-conventional is patch", []commits.Message{plain}, Patch},
		{"breaking is major", []commits.Message{breaking}, Major},
		{"breaking feat is major", []commits.Message{{Type: "feat", Breaking: true}}, Major},
		{"feat beats fix", []commits.Message{fix, feat, chore}, Minor},
		{"breaking beats feat", []commits.Message{feat, breaking, fix}, Major},
		{"patch does not lower minor", []commits.Message{feat, plain}, Minor},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := Suggest(c.msgs); got != c.want {
				t.Errorf("Suggest = %v, want %v", got, c.want)
			}
		})
	}
}

func TestNext(t *testing.T) {
	cases := []struct {
		current string
		bump    Bump
		want    string
	}{
		// v1 and later: standard semver.
		{"v1.4.2", Major, "v2.0.0"},
		{"v1.4.2", Minor, "v1.5.0"},
		{"v1.4.2", Patch, "v1.4.3"},
		{"v2.0.0", Major, "v3.0.0"},
		{"v1.0.0", Patch, "v1.0.1"},
		// 0.x: major behaves as minor, never reaching v1.0.0.
		{"v0.3.1", Major, "v0.4.0"},
		{"v0.3.1", Minor, "v0.4.0"},
		{"v0.3.1", Patch, "v0.3.2"},
		{"v0.0.0", Major, "v0.1.0"},
		{"v0.9.9", Major, "v0.10.0"},
		// Pre-release: patch drops the suffix, minor and major compute from the core.
		{"v1.2.0-rc.1", Patch, "v1.2.0"},
		{"v1.2.0-rc.1", Minor, "v1.3.0"},
		{"v1.2.0-rc.1", Major, "v2.0.0"},
		{"v0.2.0-rc.1", Patch, "v0.2.0"},
		{"v0.2.0-rc.1", Minor, "v0.3.0"},
		{"v0.2.0-rc.1", Major, "v0.3.0"},
		// Build metadata is discarded.
		{"v1.2.3+build.5", Patch, "v1.2.4"},
		{"v1.2.3+build.5", Minor, "v1.3.0"},
		{"v1.2.3-rc.1+build.5", Patch, "v1.2.3"},
		// Shorthand is canonicalised.
		{"v1.2", Patch, "v1.2.1"},
	}
	for _, c := range cases {
		t.Run(c.current+"/"+c.bump.String(), func(t *testing.T) {
			got, err := Next(c.current, c.bump)
			if err != nil {
				t.Fatalf("Next: %v", err)
			}
			if got != c.want {
				t.Errorf("Next(%q, %v) = %q, want %q", c.current, c.bump, got, c.want)
			}
		})
	}
}

func TestNextErrors(t *testing.T) {
	cases := []struct {
		name    string
		current string
		bump    Bump
		want    string
	}{
		{"invalid current", "1.2.3", Patch, "invalid version"},
		{"empty current", "", Minor, "invalid version"},
		{"garbage current", "vx", Major, "invalid version"},
		{"none bump", "v1.0.0", None, "cannot apply bump none"},
		{"unknown bump", "v1.0.0", Bump(7), "cannot apply bump Bump(7)"},
		{"negative bump", "v1.0.0", Bump(-1), "cannot apply bump"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := Next(c.current, c.bump)
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("Next(%q, %v) error = %v, want containing %q", c.current, c.bump, err, c.want)
			}
			if got != "" {
				t.Errorf("Next returned %q alongside an error", got)
			}
		})
	}
}

func TestInitial(t *testing.T) {
	if got := Initial(""); got != "v0.1.0" {
		t.Errorf("Initial(\"\") = %q, want v0.1.0", got)
	}
	if got := Initial("v1.0.0"); got != "v1.0.0" {
		t.Errorf("Initial(v1.0.0) = %q, want v1.0.0", got)
	}
}

func TestValidate(t *testing.T) {
	cases := []struct {
		name              string
		current, proposed string
		want              string
	}{
		{"greater patch", "v1.0.0", "v1.0.1", ""},
		{"greater major", "v1.4.2", "v2.0.0", ""},
		{"zero to one", "v0.9.0", "v1.0.0", ""},
		{"release after pre-release", "v1.0.0-rc.1", "v1.0.0", ""},
		{"equal", "v1.0.0", "v1.0.0", "not greater"},
		{"lower", "v1.1.0", "v1.0.0", "not greater"},
		{"pre-release below release", "v1.0.0", "v1.0.0-rc.1", "not greater"},
		{"invalid current", "1.0.0", "v1.0.1", "invalid current version"},
		{"invalid proposed", "v1.0.0", "nope", "invalid proposed version"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := Validate(c.current, c.proposed)
			if c.want == "" {
				if err != nil {
					t.Fatalf("Validate: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("Validate error = %v, want containing %q", err, c.want)
			}
		})
	}
}

func TestNeedsMigration(t *testing.T) {
	cases := []struct {
		name              string
		current, proposed string
		want              bool
	}{
		{"v1 to v2", "v1.4.2", "v2.0.0", true},
		{"v0 to v2", "v0.9.0", "v2.0.0", true},
		{"v2 to v3", "v2.1.0", "v3.0.0", true},
		{"v2 to v2", "v2.1.0", "v2.2.0", false},
		{"v0 to v1", "v0.9.0", "v1.0.0", false},
		{"v1 to v1", "v1.0.0", "v1.1.0", false},
		{"invalid current", "x", "v2.0.0", false},
		{"invalid proposed", "v1.0.0", "x", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := NeedsMigration(c.current, c.proposed); got != c.want {
				t.Errorf("NeedsMigration(%q, %q) = %v, want %v", c.current, c.proposed, got, c.want)
			}
		})
	}
}

func TestChannelIsBetaForAnyPreReleaseSuffix(t *testing.T) {
	for v, want := range map[string]string{
		"v1.2.0":         Stable,
		"v1.2.0+build.1": Stable,
		"v1.2.0-rc.1":    Beta,
		"v2.0.0-alpha":   Beta,
	} {
		if got := Channel(v); got != want {
			t.Errorf("Channel(%q) = %q, want %q", v, got, want)
		}
	}
}

func TestStableAbove(t *testing.T) {
	cases := []struct {
		tag, prefix, v string
		want           bool
	}{
		{"v2.0.0", "", "v1.5.1", true},
		{"m/v2.0.0", "m/", "v1.5.1", true},
		{"m/v2.0.0", "m/", "v1.5.1-beta.1", true},
		{"m/v1.5.1", "m/", "v1.5.1", false},
		{"m/v1.5.0", "m/", "v1.5.1", false},
		{"m/v2.0.0-beta.1", "m/", "v1.5.1", false},
		{"m/v2", "m/", "v1.5.1", false},
		{"m/n/v2.0.0", "m/", "v1.5.1", false},
		{"m/v1.3.0+build.1", "m/", "v1.2.1", true},
		{"m/v1.3.0+build.1", "m/", "v1.3.0", false},
		{"m/v1.3.0-beta.1+build", "m/", "v1.2.1", false},
	}
	for _, c := range cases {
		if got := StableAbove(c.tag, c.prefix, c.v); got != c.want {
			t.Errorf("StableAbove(%q, %q, %q) = %v, want %v", c.tag, c.prefix, c.v, got, c.want)
		}
	}
}

func TestNextBetaFollowsTheLatestRelease(t *testing.T) {
	for _, c := range []struct{ latest, target, want string }{
		{"", "v0.1.0", "v0.1.0-beta.1"},
		{"v1.0.0", "v1.0.1", "v1.0.1-beta.1"},
		{"v1.0.1-beta.1", "v1.0.1", "v1.0.1-beta.2"},
		{"v1.0.1-beta.9", "v1.0.1", "v1.0.1-beta.10"},
		{"v1.0.1-beta.1", "v1.1.0", "v1.1.0-beta.1"},
		{"v1.2.0-alpha.3", "v1.2.0", "v1.2.0-beta.1"},
		{"v1.2.0-rc.1", "v1.2.0", "v1.2.0-rc.2"},
		{"v1.2.0-rc", "v1.2.0", "v1.2.0-rc.1"},
		{"v1.2.0-rc-2", "v1.2.0", "v1.2.0-rc-2.1"},
		{"v1.2.0-rc.99999999999999999999", "v1.2.0", "v1.2.0-rc.100000000000000000000"},
		{"v1.2.0-rc.1+build.7", "v1.2.0+build.8", "v1.2.0-rc.2"},
		{"", "v0.1.0-rc.1", "v0.1.0-rc.1"},
		{"v0.1.0-rc.1", "v0.1.0-rc.1", "v0.1.0-rc.2"},
	} {
		if got := NextBeta(c.latest, c.target, nil); got != c.want {
			t.Errorf("NextBeta(%q, %q) = %q, want %q", c.latest, c.target, got, c.want)
		}
	}
}

func TestNextBetaSkipsTheTakenVersions(t *testing.T) {
	for _, c := range []struct {
		latest, target string
		taken          []string
		want           string
	}{
		{"v1.0.0", "v1.1.0", []string{"v1.0.0", "v1.1.0-beta.2"}, "v1.1.0-beta.1"},
		{"v1.0.0", "v1.1.0", []string{"v1.1.0-beta.3", "v1.1.0-beta.1", "v1.1.0-beta.2"}, "v1.1.0-beta.4"},
		{"v1.1.0-rc.1", "v1.1.0", []string{"v1.1.0-rc.1", "v1.1.0-rc.2"}, "v1.1.0-rc.3"},
		{"", "v0.1.0-rc", []string{"v0.1.0-rc", "v0.1.0-rc.1"}, "v0.1.0-rc.2"},
	} {
		if got := NextBeta(c.latest, c.target, c.taken); got != c.want {
			t.Errorf("NextBeta(%q, %q, %v) = %q, want %q", c.latest, c.target, c.taken, got, c.want)
		}
	}
}

func TestCoreDropsTheSuffixes(t *testing.T) {
	for v, want := range map[string]string{
		"v1.2.0":              "v1.2.0",
		"v1.2.0-beta.1":       "v1.2.0",
		"v1.2.0-rc.1+build.5": "v1.2.0",
		"v1.2.0+build.5":      "v1.2.0",
		"":                    "",
	} {
		if got := Core(v); got != want {
			t.Errorf("Core(%q) = %q, want %q", v, got, want)
		}
	}
}

func TestTargetIsNeverBelowTheFloor(t *testing.T) {
	for _, c := range []struct {
		stable, floor string
		bump          Bump
		want          string
	}{
		{"v1.1.0", "v1.1.0", Patch, "v1.1.1"},
		{"v1.1.0", "v1.2.0", Patch, "v1.2.0"},
		{"v1.1.0", "v1.2.0", Minor, "v1.2.0"},
		{"v1.1.0", "v1.2.0", Major, "v2.0.0"},
		{"v0.9.0", "v1.0.0", Major, "v1.0.0"},
		{"v1.1.0", "", Patch, "v1.1.1"},
		{"v1.1.0", "garbage", Patch, "v1.1.1"},
	} {
		if got, err := Target(c.stable, c.floor, c.bump); err != nil || got != c.want {
			t.Errorf("Target(%q, %q, %v) = %q, %v, want %q", c.stable, c.floor, c.bump, got, err, c.want)
		}
	}
	if got, err := Target("garbage", "v1.0.0", Patch); err == nil || got != "" {
		t.Errorf("Target of an invalid version = %q, %v, want an error", got, err)
	}
}
