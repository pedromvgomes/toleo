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
// carries the managed marker and checks the pipeline is current, every scaffold names the contract
// the managed files call, the scaffolds are the same whatever the modules, a module's toolchain is
// set up only where the module has one, a toolchain the renderer cannot set up is an error, and a
// model's bot is named by the managed files, which differ from those of the model without it. It takes a
// testing.TB, so a test of the suite itself can hand it a recorder and watch it fail.
func RunRender(t testing.TB, r platform.Renderer) {
	t.Helper()
	for _, c := range []func(testing.TB, platform.Renderer){
		rendersDeterministically,
		rendersFilesAtRelativePaths,
		marksManagedFiles,
		rendersAChainPerModule,
		rendersAFixedSetOfScaffolds,
		checksThePipelineIsCurrent,
		namesTheScaffoldContract,
		setsUpOnlyTheToolchainsOfTheModules,
		rejectsAToolchainItCannotSetUp,
		namesTheBot,
	} {
		c(t, r)
	}
}

var renderInput = platform.RenderInput{
	SigningKey: "RWTESTKEY",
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

func managedContent(files []platform.File) []byte {
	var out []byte
	for _, f := range files {
		if f.Mode == platform.ModeManaged {
			out = append(out, f.Content...)
		}
	}
	return out
}

func checksThePipelineIsCurrent(t testing.TB, r platform.Renderer) {
	t.Helper()
	expect(t, bytes.Contains(managedContent(render(t, r, diamondModel())), []byte("toleo repo check")),
		"no managed file runs toleo repo check")
}

func namesTheScaffoldContract(t testing.TB, r platform.Renderer) {
	t.Helper()
	for _, f := range render(t, r, diamondModel()) {
		if f.Mode != platform.ModeScaffold {
			continue
		}
		got, ok := platform.ReadContract(f.Content)
		expect(t, ok && got == platform.ScaffoldContract,
			"scaffold %s names contract %d (named: %v), want %d", f.Path, got, ok, platform.ScaffoldContract)
	}
}

func setsUpOnlyTheToolchainsOfTheModules(t testing.TB, r platform.Renderer) {
	t.Helper()
	without := managedContent(render(t, r, soloModel()))
	model := soloModel()
	model.Modules[0].Toolchain = "go"
	with := managedContent(render(t, r, model))
	expect(t, !bytes.Equal(without, with), "a module with a go toolchain renders the same as one with none")
}

func rejectsAToolchainItCannotSetUp(t testing.TB, r platform.Renderer) {
	t.Helper()
	model := soloModel()
	model.Modules[0].Toolchain = "no-such-toolchain"
	_, err := r.Render(model, renderInput)
	expect(t, err != nil && strings.Contains(err.Error(), "no-such-toolchain"),
		"Render of a module with an unknown toolchain returns %v, want an error naming it", err)
}

func namesTheBot(t testing.TB, r platform.Renderer) {
	t.Helper()
	model := diamondModel()
	model.Bot = &pipeline.Bot{Environment: "release-bot", IDVariable: "BOT_CLIENT_ID", KeySecret: "BOT_PEM"}
	with := managedContent(render(t, r, model))
	for _, name := range []string{model.Bot.Environment, model.Bot.IDVariable, model.Bot.KeySecret} {
		expect(t, bytes.Contains(with, []byte(name)), "no managed file names the bot's %s", name)
	}
	expect(t, !bytes.Equal(with, managedContent(render(t, r, diamondModel()))), "a model with a bot renders the same as one with none")

	other := diamondModel()
	other.Bot = &pipeline.Bot{Environment: "other-env", IDVariable: "OTHER_ID", KeySecret: "OTHER_PEM"}
	swapped := managedContent(render(t, r, other))
	for _, name := range []string{other.Bot.Environment, other.Bot.IDVariable, other.Bot.KeySecret} {
		expect(t, bytes.Contains(swapped, []byte(name)), "no managed file names the bot's %s", name)
	}
	for _, name := range []string{model.Bot.Environment, model.Bot.IDVariable, model.Bot.KeySecret} {
		expect(t, !bytes.Contains(swapped, []byte(name)), "the managed files name %s, not the model's bot", name)
	}
}
