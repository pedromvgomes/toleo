package planfile

import (
	"reflect"
	"testing"
)

func TestPending(t *testing.T) {
	bare := func(string) string { return "" }
	byDir := func(path string) string { return path + "/" }
	two := File{Releases: []Release{
		{Path: "libs/a", Version: "v0.2.0"},
		{Path: "libs/b", Version: "v0.2.0"},
	}}

	tests := []struct {
		name   string
		file   File
		tags   []string
		prefix func(string) string
		want   []Release
	}{
		{"bare tags released", File{Releases: []Release{{Path: "a", Version: "v1.0.0"}}}, []string{"v1.0.0"}, bare, nil},
		{"bare tags pending", File{Releases: []Release{{Path: "a", Version: "v1.1.0"}}}, []string{"v1.0.0"}, bare, []Release{{Path: "a", Version: "v1.1.0"}}},
		{"prefixed tag released", two, []string{"libs/a/v0.2.0", "libs/b/v0.2.0"}, byDir, nil},
		{"another module's tag does not match", two, []string{"libs/a/v0.2.0"}, byDir, two.Releases[1:]},
		{"none released", two, []string{"v0.1.0"}, byDir, two.Releases},
		{"no tags", two, nil, byDir, two.Releases},
		{"empty plan", File{}, []string{"v1.0.0"}, bare, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Pending(tt.file, tt.tags, tt.prefix)
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("Pending = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestPendingReturnsNewSlice(t *testing.T) {
	f := File{Releases: []Release{{Path: "a", Version: "v1.0.0"}}}
	got := Pending(f, nil, func(string) string { return "" })
	got[0].Version = "changed"
	if f.Releases[0].Version != "v1.0.0" {
		t.Fatal("Pending result aliases the plan's releases")
	}
}
