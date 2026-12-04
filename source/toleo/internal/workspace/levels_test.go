package workspace

import (
	"reflect"
	"strings"
	"testing"
	"testing/fstest"
)

func levelDirs(t *testing.T, w *Workspace) [][]string {
	t.Helper()
	levels, err := w.Levels()
	if err != nil {
		t.Fatal(err)
	}
	out := [][]string{}
	for _, l := range levels {
		out = append(out, dirs(l))
	}
	return out
}

func TestLevelsOrderModulesByDependencyDepth(t *testing.T) {
	w := mustLoad(t, diamond(), cfgOf("services/c", "libs/b", "libs/a"))
	want := [][]string{{"libs/a"}, {"libs/b"}, {"services/c"}}
	if got := levelDirs(t, w); !reflect.DeepEqual(got, want) {
		t.Errorf("levels = %v, want %v", got, want)
	}
}

func TestLevelsShareALevelAmongIndependentModules(t *testing.T) {
	fsys := fstest.MapFS{
		"z/go.mod": gomod("example.com/z"),
		"a/go.mod": gomod("example.com/a"),
		"m/go.mod": gomod("example.com/m", "example.com/z", "example.com/a"),
		"n/go.mod": gomod("example.com/n", "example.com/ext/lib"),
	}
	w := mustLoad(t, fsys, cfgOf("z", "m", "n", "a"))
	want := [][]string{{"a", "n", "z"}, {"m"}}
	if got := levelDirs(t, w); !reflect.DeepEqual(got, want) {
		t.Errorf("levels = %v, want %v", got, want)
	}
}

func TestLevelsOfAnEmptyWorkspaceAreEmpty(t *testing.T) {
	w := mustLoad(t, fstest.MapFS{}, cfgOf())
	if got := levelDirs(t, w); len(got) != 0 {
		t.Errorf("levels = %v, want none", got)
	}
}

func TestLevelsNameBothModulesOfATwoModuleCycle(t *testing.T) {
	fsys := fstest.MapFS{
		"a/go.mod": gomod("example.com/a", "example.com/b"),
		"b/go.mod": gomod("example.com/b", "example.com/a"),
	}
	w := mustLoad(t, fsys, cfgOf("a", "b"))
	_, err := w.Levels()
	if err == nil || err.Error() != "dependency cycle: a -> b -> a" {
		t.Errorf("err = %v", err)
	}
}

func TestLevelsReportOnlyTheCycleNotTheModulesLeadingIntoIt(t *testing.T) {
	fsys := fstest.MapFS{
		"app/go.mod":  gomod("example.com/app", "example.com/x"),
		"base/go.mod": gomod("example.com/base"),
		"x/go.mod":    gomod("example.com/x", "example.com/base", "example.com/y"),
		"y/go.mod":    gomod("example.com/y", "example.com/z"),
		"z/go.mod":    gomod("example.com/z", "example.com/x"),
	}
	w := mustLoad(t, fsys, cfgOf("app", "base", "x", "y", "z"))
	_, err := w.Levels()
	if err == nil || err.Error() != "dependency cycle: x -> y -> z -> x" {
		t.Errorf("err = %v", err)
	}
	if strings.Contains(err.Error(), "app") || strings.Contains(err.Error(), "base") {
		t.Errorf("err names modules off the cycle: %v", err)
	}
}
