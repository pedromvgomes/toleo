package platformtest

import (
	"bytes"
	"path"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/pedromvgomes/toleo/internal/pipeline"
	"github.com/pedromvgomes/toleo/internal/platform"
)

// RunRender holds a platform.Renderer to the behaviour the commands rely on: the same model
// renders the same files, every module has a chain in the managed files, every managed file
// carries the managed marker, and the scaffolds are the same whatever the modules. It takes a
// testing.TB, so a test of the suite itself can hand it a recorder and watch it fail.
func RunRender(t testing.TB, r platform.Renderer) {
	t.Helper()
	for _, c := range []func(testing.TB, platform.Renderer){
		rendersDeterministically,
		rendersFilesAtRelativePaths,
		marksManagedFiles,
		rendersAChainPerModule,
		rendersAFixedSetOfScaffolds,
	} {
		c(t, r)
	}
}

var renderInput = platform.RenderInput{
	SigningKey: "RWSuder7AXeLxaLFBGGYsDp3yk7CvbXLGB0LjYNMIbXHPHfMp1c0q/J9",
	Repository: "o/r",
}

func diamondModel() pipeline.Model {
	return pipeline.Model{
		DefaultBranch: "main",
		Build:         map[string]string{"contents": "read"},
		Ship:          map[string]string{"contents": "write"},
		Modules: []pipeline.Module{
			{Path: "libs/a", ID: "libs-a", Requires: []string{}},
			{Path: "libs/b", ID: "libs-b", Requires: []string{"libs-a"}},
			{Path: "libs/c", ID: "libs-c", Requires: []string{"libs-a"}},
			{Path: "services/d", ID: "services-d", Requires: []string{"libs-a", "libs-b", "libs-c"}},
		},
	}
}

func soloModel() pipeline.Model {
	m := diamondModel()
	m.Modules = []pipeline.Module{{Path: "x", ID: "x", Requires: []string{}}}
	return m
}

// render renders model and fails the check when the renderer does.
func render(t testing.TB, r platform.Renderer, model pipeline.Model) []platform.File {
	t.Helper()
	files, err := r.Render(model, renderInput)
	if err != nil {
		t.Errorf("Render failed: %v", err)
	}
	return files
}

func rendersDeterministically(t testing.TB, r platform.Renderer) {
	t.Helper()
	first := render(t, r, diamondModel())
	second := render(t, r, diamondModel())
	expect(t, reflect.DeepEqual(first, second), "Render is not deterministic: two renderings of one model differ")
	paths := make([]string, len(first))
	for i, f := range first {
		paths[i] = f.Path
	}
	expect(t, slices.IsSorted(paths), "Render returns its files unsorted: %v", paths)
}

func rendersFilesAtRelativePaths(t testing.TB, r platform.Renderer) {
	t.Helper()
	files := render(t, r, diamondModel())
	expect(t, len(files) > 0, "Render returns no files")
	seen := map[string]bool{}
	for _, f := range files {
		clean := path.Clean(f.Path)
		expect(t, f.Path == clean && !path.IsAbs(f.Path) && !strings.HasPrefix(f.Path, "../"),
			"%q is not a clean path relative to the repository root", f.Path)
		expect(t, !seen[f.Path], "%s is rendered twice", f.Path)
		seen[f.Path] = true
		expect(t, f.Mode == platform.ModeManaged || f.Mode == platform.ModeScaffold,
			"%s has mode %q, want managed or scaffold", f.Path, f.Mode)
		expect(t, len(f.Content) > 0, "%s is empty", f.Path)
	}
}

func marksManagedFiles(t testing.TB, r platform.Renderer) {
	t.Helper()
	managed := 0
	for _, f := range render(t, r, diamondModel()) {
		if f.Mode != platform.ModeManaged {
			continue
		}
		managed++
		first, _, _ := bytes.Cut(f.Content, []byte("\n"))
		expect(t, bytes.Contains(first, []byte(platform.ManagedMarker)),
			"managed file %s does not carry %q in its first line", f.Path, platform.ManagedMarker)
	}
	expect(t, managed > 0, "Render returns no managed file")
}

func rendersAChainPerModule(t testing.TB, r platform.Renderer) {
	t.Helper()
	model := diamondModel()
	var managed []byte
	for _, f := range render(t, r, model) {
		if f.Mode == platform.ModeManaged {
			managed = append(managed, f.Content...)
		}
	}
	for _, m := range model.Modules {
		expect(t, bytes.Contains(managed, []byte(m.ID)), "no managed file names the chain of module %s", m.ID)
		expect(t, bytes.Contains(managed, []byte(m.Path)), "no managed file gates module path %s", m.Path)
	}
	solo := render(t, r, soloModel())
	for _, f := range solo {
		if f.Mode == platform.ModeManaged {
			expect(t, !bytes.Contains(f.Content, []byte("libs-a")), "%s names a module the model does not hold", f.Path)
		}
	}
}

func rendersAFixedSetOfScaffolds(t testing.TB, r platform.Renderer) {
	t.Helper()
	scaffolds := func(files []platform.File) []string {
		out := []string{}
		for _, f := range files {
			if f.Mode == platform.ModeScaffold {
				out = append(out, f.Path)
			}
		}
		return out
	}
	many, one := scaffolds(render(t, r, diamondModel())), scaffolds(render(t, r, soloModel()))
	expect(t, len(many) > 0, "Render returns no scaffold")
	expect(t, reflect.DeepEqual(many, one), "the scaffolds depend on the modules: %v for four, %v for one", many, one)
}
