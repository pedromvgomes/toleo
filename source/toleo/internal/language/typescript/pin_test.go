package typescript

import (
	"testing"
	"testing/fstest"

	"github.com/pedromvgomes/toleo/internal/language"
)

func TestPinSpecifierKeepsTheFormOfTheSpecifier(t *testing.T) {
	tests := []struct{ spec, want string }{
		{"^1.2.0", "^1.3.0"},
		{"~1.2.0", "~1.3.0"},
		{"=1.2.0", "=1.3.0"},
		{"1.2.0", "1.3.0"},
		{"^1.2.0-rc.1", "^1.3.0"},
		{"1.2.0+build.5", "1.3.0"},
		{"workspace:^", "workspace:^"},
		{"workspace:*", "workspace:*"},
		{"workspace:^1.2.0", "workspace:^1.2.0"},
		{"file:../a", "file:../a"},
		{"link:../a", "link:../a"},
		{"*", "*"},
		{"latest", "latest"},
		{">=1.2.0 <2", ">=1.2.0 <2"},
		{"1.x", "1.x"},
		{"", ""},
	}
	for _, tt := range tests {
		if got := pinSpecifier(tt.spec, "1.3.0"); got != tt.want {
			t.Errorf("pinSpecifier(%q) = %q, want %q", tt.spec, got, tt.want)
		}
	}
}

func TestPinEditsOnlyTheValuesItMoves(t *testing.T) {
	const before = "{\r\n\t\"name\" : \"@acme/b\",\r\n\t\"version\":\t\"1.0.0\" ,\r\n\t\"scripts\": {\"build\": \"echo \\\"{\\\"\"},\r\n" +
		"\t\"dependencies\": {\"left-pad\": \"^1.0.0\", \"@acme/a\" :\"^1.2.0\", \"@acme/c\": \"workspace:^\"},\r\n" +
		"\t\"devDependencies\": {\"@acme/a\": \"1.2.0\"},\r\n\t\"peerDependencies\": {\"@acme/a\": \"*\"}\r\n}\r\n"
	const want = "{\r\n\t\"name\" : \"@acme/b\",\r\n\t\"version\":\t\"2.0.0\" ,\r\n\t\"scripts\": {\"build\": \"echo \\\"{\\\"\"},\r\n" +
		"\t\"dependencies\": {\"left-pad\": \"^1.0.0\", \"@acme/a\" :\"^1.3.0\", \"@acme/c\": \"workspace:^\"},\r\n" +
		"\t\"devDependencies\": {\"@acme/a\": \"1.3.0\"},\r\n\t\"peerDependencies\": {\"@acme/a\": \"*\"}\r\n}\r\n"
	fsys := fstest.MapFS{
		"b/package.json": {Data: []byte(before)},
		"a/package.json": {Data: []byte(`{"name":"@acme/a","version":"1.3.0"}`)},
	}
	units := []language.Unit{
		{Dir: "a", Name: "@acme/a", Version: "v1.3.0", Distribution: "registry"},
		{Dir: "b", Name: "@acme/b", Version: "v2.0.0", Distribution: "registry"},
	}
	s, _ := Stages{}.Prepare(language.PrepareRequest{FS: fsys, Units: units})
	changes, err := s.Pin(fsys)
	if err != nil {
		t.Fatal(err)
	}
	if len(changes) != 1 || changes[0].File != "b/package.json" || string(changes[0].After) != want || string(changes[0].Before) != before {
		t.Errorf("Pin = %+v, want one change of b/package.json to\n%q", changes, want)
	}
}

func TestPinLeavesAManifestWithoutAStringVersionAndSelfRequirementsAlone(t *testing.T) {
	fsys := fstest.MapFS{
		"a/package.json": {Data: []byte(`{"name":"a","dependencies":{"a":"^1.0.0"}}`)},
		"b/package.json": {Data: []byte(`{"name":"b","version":2}`)},
	}
	units := []language.Unit{
		{Dir: "a", Name: "a", Version: "v1.3.0"},
		{Dir: "b", Name: "b", Version: "v2.0.0"},
	}
	s, _ := Stages{}.Prepare(language.PrepareRequest{FS: fsys, Units: units})
	if changes, err := s.Pin(fsys); err != nil || len(changes) != 0 {
		t.Errorf("Pin = %+v, %v, want nothing", changes, err)
	}
}

func TestPinFailsOnAnUnreadableManifest(t *testing.T) {
	units := []language.Unit{{Dir: "a", Name: "a", Version: "v1.0.0"}}
	for name, fsys := range map[string]fstest.MapFS{
		"missing":   {},
		"malformed": {"a/package.json": {Data: []byte(`{`)}},
	} {
		s, _ := Stages{}.Prepare(language.PrepareRequest{FS: fsys, Units: units})
		if _, err := s.Pin(fsys); err == nil {
			t.Errorf("%s: Pin succeeded", name)
		}
	}
}

func TestPinOfAPinnedTreeChangesNothing(t *testing.T) {
	fsys := fixture(t, "npm/before")
	units := releaseUnits()
	s, _ := Stages{}.Prepare(language.PrepareRequest{FS: fsys, Units: units})
	changes, err := s.Pin(fsys)
	if err != nil || len(changes) != 3 {
		t.Fatalf("Pin = %d changes, %v, want 3", len(changes), err)
	}
	stage(fsys, changes)
	if again, err := s.Pin(fsys); err != nil || len(again) != 0 {
		t.Errorf("second Pin = %+v, %v, want nothing", again, err)
	}
}

func TestPinLeavesPackagesOfUnsupportedDistributionsOut(t *testing.T) {
	fsys := fixture(t, "npm/before")
	units := releaseUnits()
	for i := range units {
		units[i].Distribution = "zip"
	}
	s, _ := Stages{}.Prepare(language.PrepareRequest{FS: fsys, Units: units})
	if changes, err := s.Pin(fsys); err != nil || len(changes) != 0 {
		t.Errorf("Pin = %+v, %v, want nothing", changes, err)
	}
}
