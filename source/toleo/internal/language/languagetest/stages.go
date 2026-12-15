package languagetest

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"testing"
	"testing/fstest"

	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/language"
	"github.com/pedromvgomes/toleo/internal/output"
)

// StagesFixture is one language a set of stages is held to the contract on.
type StagesFixture struct {
	// Stages are the stages under test.
	Stages language.Stages
	// FS holds the tree the stages prepare. The suite never changes it.
	FS fstest.MapFS
	// Config is the configuration of the tree.
	Config config.Config
	// Units are modules of the language whose release pins something, or none
	// when the language has nothing to pin.
	Units []language.Unit
	// Unserved is a unit of the language whose distribution its stages do not
	// serve.
	Unserved language.Unit
	// Run and Getenv are the [language.PrepareRequest] fields of the
	// language's tool, nil for a language whose preparation runs none.
	Run    language.CmdRunner
	Getenv func(string) string
}

// errTreeUsed is returned by the tree the suite hands to a stage that has no
// business snapshotting.
var errTreeUsed = errors.New("the stage took a snapshot")

// noTree is a [language.Tree] that fails when it is used.
type noTree struct{}

func (noTree) Snapshot([]language.Change, []string) (language.Snapshot, error) {
	return nil, errTreeUsed
}

// RunStages holds the fixture's stages to the contract: pinning nothing
// changes nothing, pinning is idempotent, sealing an empty level changes
// nothing, every stage ignores a distribution it does not serve, and
// verifying nothing returns nothing.
func RunStages(t testing.TB, f StagesFixture) {
	t.Helper()

	empty, err := f.Stages.Prepare(language.PrepareRequest{FS: f.FS, Config: f.Config})
	if err != nil {
		t.Fatalf("Prepare of nothing: %v", err)
	}
	if changes, err := empty.Pin(f.FS); err != nil || len(changes) != 0 {
		t.Errorf("Pin of nothing = %v, %v, want no changes", changes, err)
	}
	if changes, err := empty.Seal(nil, noTree{}); err != nil || len(changes) != 0 {
		t.Errorf("Seal of an empty level = %v, %v, want no changes", changes, err)
	}

	session, err := f.Stages.Prepare(language.PrepareRequest{FS: f.FS, Config: f.Config, Units: f.Units, Run: f.Run, Getenv: f.Getenv})
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	changes, err := session.Pin(f.FS)
	if err != nil {
		t.Fatalf("Pin: %v", err)
	}
	pinned := maps.Clone(f.FS)
	for _, c := range changes {
		pinned[c.File] = &fstest.MapFile{Data: c.After}
	}
	if again, err := session.Pin(pinned); err != nil || len(again) != 0 {
		t.Errorf("Pin of a pinned tree = %v, %v, want no changes", again, err)
	}

	unserved := []language.Unit{f.Unserved}
	ignoring, err := f.Stages.Prepare(language.PrepareRequest{FS: f.FS, Config: f.Config, Units: unserved})
	if err != nil {
		t.Fatalf("Prepare of an unserved distribution: %v", err)
	}
	if changes, err := ignoring.Pin(f.FS); err != nil || len(changes) != 0 {
		t.Errorf("Pin of an unserved distribution = %v, %v, want no changes", changes, err)
	}
	if changes, err := ignoring.Seal(unserved, noTree{}); err != nil || len(changes) != 0 {
		t.Errorf("Seal of an unserved distribution = %v, %v, want no changes", changes, err)
	}
	served := 0
	if _, err := f.Stages.Resolve(language.ResolveRequest{
		FS: f.FS, Config: f.Config, Units: unserved, Effects: output.Real{},
		Serve: func(language.Served, string) { served++ },
	}); err != nil || served != 0 {
		t.Errorf("Resolve of an unserved distribution = %v, served %d, want nothing served", err, served)
	}
	if got := f.Stages.Check(language.CheckRequest{FS: f.FS, Config: f.Config, Units: unserved}); len(got) != 0 {
		t.Errorf("Check of an unserved distribution = %v, want no violations", got)
	}
	target := language.Target{Unit: f.Unserved, Tag: "v1.0.0", FS: f.FS, Config: f.Config}
	if got, err := f.Stages.Verify(context.Background(), language.VerifyRequest{Targets: []language.Target{target}}); err != nil || len(got) != 0 {
		t.Errorf("Verify of an unserved distribution = %v, %v, want nothing verified", got, err)
	}
	if got, err := f.Stages.Verify(context.Background(), language.VerifyRequest{}); err != nil || len(got) != 0 {
		t.Errorf("Verify of nothing = %v, %v, want nothing verified", got, err)
	}
}

// TidyRunner is a [language.CmdRunner] that accepts `go mod tidy` and leaves the files as
// they are. It fails any other command.
func TidyRunner(_ context.Context, c language.Cmd) ([]byte, error) {
	if slices.Equal(c.Args, []string{"mod", "tidy"}) {
		return nil, nil
	}
	return nil, fmt.Errorf("languagetest: unexpected go %v", c.Args)
}
