package typescript

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"
)

// testdata/ranges.json holds npm's own answers: testdata/ranges.js writes it.
func TestRangesAgreeWithNPM(t *testing.T) {
	data, err := os.ReadFile("testdata/ranges.json")
	if err != nil {
		t.Fatal(err)
	}
	var table struct {
		Cases []struct {
			Range, Version string
			Satisfies      bool
		}
		Invalid []string
	}
	if err := json.Unmarshal(data, &table); err != nil {
		t.Fatal(err)
	}
	if len(table.Cases) == 0 || len(table.Invalid) == 0 {
		t.Fatal("empty table")
	}
	for _, c := range table.Cases {
		r, ok := parseRange(c.Range)
		if !ok {
			t.Errorf("parseRange(%q) is not a range", c.Range)
			continue
		}
		if got := r.admits(c.Version); got != c.Satisfies {
			t.Errorf("%q admits %q = %v, npm says %v", c.Range, c.Version, got, c.Satisfies)
		}
	}
	for _, s := range table.Invalid {
		if r, ok := parseRange(s); ok {
			t.Errorf("parseRange(%q) = %v, npm says it is not a range", s, r)
		}
	}
}

func TestRangeKeepsOneSetForEachAlternative(t *testing.T) {
	got, ok := parseRange(">=1.0.0 || * || ^1.2.0-beta.1")
	want := semverRange{
		{{">=", "v1.0.0"}},
		nil,
		{{">=", "v1.2.0-beta.1"}, {"<", "v2.0.0-0"}},
	}
	if !ok || !reflect.DeepEqual(got, want) {
		t.Errorf("parseRange = %v, %v, want %v", got, ok, want)
	}
}
