package typescript

import (
	"io/fs"
	"testing"
	"testing/fstest"
)

func TestRootAndManagerAreEmptyWhenTheyFail(t *testing.T) {
	root := []byte(`{"workspaces":["p/*"]}`)
	tests := []struct {
		name string
		fsys fstest.MapFS
		dir  string
	}{
		{"malformed ancestor", fstest.MapFS{"package.json": {Data: []byte(`{`)}}, "p/x"},
		{"no workspace root", fstest.MapFS{}, "p/x"},
	}
	for _, tt := range tests {
		if got, err := workspaceRoot(tt.fsys, tt.dir); got != "" || err == nil {
			t.Errorf("%s: workspaceRoot = %q, %v, want an empty root and an error", tt.name, got, err)
		}
	}
	managers := []struct {
		name string
		fsys fstest.MapFS
	}{
		{"no lockfile", fstest.MapFS{"package.json": {Data: root}}},
		{"two lockfiles", fstest.MapFS{"package-lock.json": {}, "yarn.lock": {}}},
		{"unreadable yarn.lock", fstest.MapFS{"yarn.lock": {Mode: fs.ModeDir}}},
		{"unrecognised yarn.lock", fstest.MapFS{"yarn.lock": {Data: []byte("x\n")}}},
		{"unrecognised lockfile", fstest.MapFS{"bun.lockb": {}}},
	}
	for _, tt := range managers {
		if got, err := managerOf(tt.fsys, "."); got != "" || err == nil {
			t.Errorf("%s: managerOf = %q, %v, want an empty manager and an error", tt.name, got, err)
		}
	}
}
