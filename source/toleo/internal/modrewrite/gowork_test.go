package modrewrite

import (
	"bytes"
	"strings"
	"testing"
)

const work = `go 1.24

// the modules
use (
	./a
	./b
)
`

func TestAddWorkReplacesWritesVersionedReplaces(t *testing.T) {
	reps := []WorkReplace{
		{Path: "example.com/a", Version: "v1.2.0", Dir: "a"},
		{Path: "example.com/b/v2", Version: "v2.0.0", Dir: "b"},
		{Path: "example.com/root", Version: "v0.1.0", Dir: "."},
	}
	got, err := AddWorkReplaces([]byte(work), reps)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"// the modules", "\t./a\n", "\t./b\n",
		"replace example.com/a v1.2.0 => ./a",
		"replace example.com/b/v2 v2.0.0 => ./b",
		"replace example.com/root v0.1.0 => ./",
	} {
		if !strings.Contains(string(got), want) {
			t.Errorf("go.work = %q, want it to hold %q", got, want)
		}
	}
	again, err := AddWorkReplaces(got, reps)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(again, got) {
		t.Errorf("adding twice gave %q, want %q", again, got)
	}
}

func TestRemoveWorkReplacesDropsWhatAddWrites(t *testing.T) {
	reps := []WorkReplace{{Path: "example.com/a", Version: "v1.2.0", Dir: "a"}}
	added, err := AddWorkReplaces([]byte(work), reps)
	if err != nil {
		t.Fatal(err)
	}
	got, err := RemoveWorkReplaces(added, reps)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != work {
		t.Errorf("go.work = %q, want %q", got, work)
	}
}

func TestRemoveWorkReplacesKeepsAReplaceThatPointsElsewhere(t *testing.T) {
	hand := "go 1.24\n\nuse ./a\n\nreplace (\n\texample.com/a v1.2.0 => ../patched-a\n\texample.com/b v1.0.0 => example.com/fork v1.0.0\n\texample.com/c v1.0.0 => ./c\n)\n"
	reps := []WorkReplace{
		{Path: "example.com/a", Version: "v1.2.0", Dir: "a"},
		{Path: "example.com/b", Version: "v1.0.0", Dir: "b"},
		{Path: "example.com/c", Version: "v1.0.0", Dir: "c"},
	}
	got, err := RemoveWorkReplaces([]byte(hand), reps)
	if err != nil {
		t.Fatal(err)
	}
	want := "go 1.24\n\nuse ./a\n\nreplace (\n\texample.com/a v1.2.0 => ../patched-a\n\texample.com/b v1.0.0 => example.com/fork v1.0.0\n\n)\n"
	if string(got) != want {
		t.Errorf("go.work = %q, want %q", got, want)
	}
}

func TestWorkReplaceTargetOfTheRootIsTheWorkDirectory(t *testing.T) {
	if got := (WorkReplace{Dir: "."}).Target(); got != "./" {
		t.Errorf("Target = %q, want ./", got)
	}
}

func TestWorkReplacesRefuseABadGoWork(t *testing.T) {
	reps := []WorkReplace{{Path: "example.com/a", Version: "v1.2.0", Dir: "a"}}
	if _, err := AddWorkReplaces([]byte("bogus"), reps); err == nil {
		t.Error("AddWorkReplaces of a bad go.work: want an error")
	}
	if _, err := RemoveWorkReplaces([]byte("bogus"), reps); err == nil {
		t.Error("RemoveWorkReplaces of a bad go.work: want an error")
	}
}

func TestWorkReplacesLeaveAnUnchangedGoWorkAsItIs(t *testing.T) {
	hand := "go 1.24\n\n\n\nuse (\n    ./a\n    ./b\n)\n\nreplace example.com/a v1.2.0 => ./a\n"
	reps := []WorkReplace{{Path: "example.com/a", Version: "v1.2.0", Dir: "a"}}
	got, err := AddWorkReplaces([]byte(hand), reps)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != hand {
		t.Errorf("AddWorkReplaces = %q, want %q", got, hand)
	}
	absent := []WorkReplace{{Path: "example.com/b", Version: "v1.0.0", Dir: "b"}}
	got, err = RemoveWorkReplaces([]byte(hand), absent)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != hand {
		t.Errorf("RemoveWorkReplaces = %q, want %q", got, hand)
	}
}
