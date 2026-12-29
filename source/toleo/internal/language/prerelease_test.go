package language

import "testing"

func TestStableVersionsHaveNoPreRelease(t *testing.T) {
	for version, want := range map[string]bool{"v1.2.0": true, "v1.2.0-beta.1": false, "1.2.0": false, "": false} {
		if got := Stable(version); got != want {
			t.Errorf("Stable(%q) = %v", version, got)
		}
	}
}

func TestPrereleaseDetailNamesTheHighestStableTagToMoveTo(t *testing.T) {
	const moved = "require a is on a pre-release: move the requirement to v1.4.0 in an ordinary change first"
	const released = "require a is on a pre-release: release a as stable too"
	for name, tc := range map[string]struct {
		tags []string
		want string
	}{
		"the highest stable tag": {[]string{"v1.2.0", "v1.4.0", "v1.3.0", "v1.5.0-rc.1"}, moved},
		"only older stable tags": {[]string{"v1.1.0", "v1.2.0-beta.1"}, released},
		"a sibling never tagged": {nil, released},
	} {
		if got := PrereleaseDetail("require a", "a", "v1.2.0-beta.1", tc.tags); got != tc.want {
			t.Errorf("%s: %q, want %q", name, got, tc.want)
		}
	}
}
