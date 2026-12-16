package platformtest

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/pedromvgomes/toleo/internal/pipeline"
	"github.com/pedromvgomes/toleo/internal/platform"
)

// renderer is a platform.Renderer that renders a workflow with a job per module, wrongly in the
// ways its fields say.
type renderer struct {
	fail          error
	noFiles       bool
	random        bool
	unsorted      bool
	absolute      bool
	duplicate     bool
	badMode       bool
	empty         bool
	noMarker      bool
	noManaged     bool
	noChains      bool
	noPaths       bool
	ghostModule   bool
	noScaffold    bool
	scaffoldPerID bool
	noRepoCheck   bool
	noContract    bool
	staleContract bool
	noToolchain   bool
	anyToolchain  bool
	noBot         bool
	fixedBot      bool
	calls         *int
}

func (r renderer) Render(m pipeline.Model, _ platform.RenderInput) ([]platform.File, error) {
	if r.calls != nil {
		*r.calls++
	}
	if r.fail != nil {
		return nil, r.fail
	}
	if r.noFiles {
		return nil, nil
	}
	var body strings.Builder
	if !r.noMarker {
		body.WriteString("# " + platform.ManagedMarker + "\n")
	} else {
		body.WriteString("# hand written\n")
	}
	if !r.noRepoCheck {
		body.WriteString("run toleo repo check\n")
	}
	for _, mod := range m.Modules {
		if !r.noChains {
			body.WriteString("build-" + mod.ID + "\n")
		}
		if mod.Toolchain != "" && !r.noToolchain {
			if mod.Toolchain != "go" && !r.anyToolchain {
				return nil, fmt.Errorf("no setup for %s", mod.Toolchain)
			}
			body.WriteString("setup " + mod.Toolchain + "\n")
		}
		if !r.noPaths {
			body.WriteString("path " + mod.Path + "\n")
		}
	}
	if r.fixedBot {
		body.WriteString("bot release-bot BOT_CLIENT_ID BOT_PEM\n")
	} else if m.Bot != nil && !r.noBot {
		body.WriteString("bot " + m.Bot.Environment + " " + m.Bot.IDVariable + " " + m.Bot.KeySecret + "\n")
	}
	if r.ghostModule {
		body.WriteString("build-libs-a\n")
	}
	if r.random && r.calls != nil {
		fmt.Fprintf(&body, "# call %d\n", *r.calls)
	}
	scaffold := platform.ContractLine() + "\n"
	switch {
	case r.noContract:
		scaffold = "# scaffold\n"
	case r.staleContract:
		scaffold = "# toleo-scaffold-contract: 0\n"
	}
	files := []platform.File{
		{Path: "a/build.yml", Mode: platform.ModeScaffold, Content: []byte(scaffold)},
		{Path: "b/toleo.yml", Mode: platform.ModeManaged, Content: []byte(body.String())},
	}
	if r.noManaged {
		files = files[:1]
	}
	if r.noScaffold {
		files = files[1:]
	}
	if r.scaffoldPerID {
		for _, mod := range m.Modules {
			files = append(files, platform.File{Path: "s/" + mod.ID + ".yml", Mode: platform.ModeScaffold, Content: []byte(scaffold)})
		}
		slices.SortFunc(files, func(a, b platform.File) int { return strings.Compare(a.Path, b.Path) })
	}
	if r.unsorted {
		files[0], files[len(files)-1] = files[len(files)-1], files[0]
	}
	if r.absolute {
		files[0].Path = "/" + files[0].Path
	}
	if r.duplicate {
		files = append(files, files[len(files)-1])
	}
	if r.badMode {
		files[0].Mode = "other"
	}
	if r.empty {
		files[0].Content = nil
	}
	return files, nil
}

func recordRender(r platform.Renderer) *recorder {
	rec := &recorder{}
	RunRender(rec, r)
	return rec
}

func TestAGoodRendererPassesTheRenderContract(t *testing.T) {
	RunRender(t, renderer{})
}

func TestEveryHelperOfTheRenderSuiteMarksItself(t *testing.T) {
	r := recordRender(renderer{})
	for _, name := range []string{
		"RunRender", "render", "rendersDeterministically", "rendersFilesAtRelativePaths",
		"marksManagedFiles", "rendersAChainPerModule", "rendersAFixedSetOfScaffolds",
		"checksThePipelineIsCurrent", "namesTheScaffoldContract",
		"setsUpOnlyTheToolchainsOfTheModules", "rejectsAToolchainItCannotSetUp", "namesTheBot",
	} {
		if !r.helpers[name] {
			t.Errorf("%s never calls Helper", name)
		}
	}
}

func TestTheRenderSuiteReportsWhatARendererGetsWrong(t *testing.T) {
	calls := 0
	for name, tc := range map[string]struct {
		r    renderer
		want string
	}{
		"failure":       {renderer{fail: errors.New("boom")}, "Render failed: boom"},
		"no files":      {renderer{noFiles: true}, "Render returns no files"},
		"nondetermin.":  {renderer{random: true, calls: &calls}, "not deterministic"},
		"unsorted":      {renderer{unsorted: true}, "unsorted"},
		"absolute path": {renderer{absolute: true}, "not a clean path"},
		"duplicate":     {renderer{duplicate: true}, "rendered twice"},
		"bad mode":      {renderer{badMode: true}, `has mode "other"`},
		"empty file":    {renderer{empty: true}, "is empty"},
		"no marker":     {renderer{noMarker: true}, "does not carry"},
		"no managed":    {renderer{noManaged: true}, "Render returns no managed file"},
		"no chain":      {renderer{noChains: true}, "names the chain of module"},
		"no path":       {renderer{noPaths: true}, "gates module path"},
		"ghost module":  {renderer{ghostModule: true}, "names a module the model does not hold"},
		"no scaffold":   {renderer{noScaffold: true}, "no scaffold"},
		"scaffold/mod":  {renderer{scaffoldPerID: true}, "scaffolds depend on the modules"},
		"no repo check": {renderer{noRepoCheck: true}, "runs toleo repo check"},
		"no contract":   {renderer{noContract: true}, "names contract 0 (named: false)"},
		"stale":         {renderer{staleContract: true}, "names contract 0 (named: true)"},
		"toolchain":     {renderer{noToolchain: true}, "renders the same as one with none"},
		"unknown ok":    {renderer{anyToolchain: true}, "returns <nil>, want an error naming it"},
		"no bot":        {renderer{noBot: true}, "no managed file names the bot's release-bot"},
		"same bot":      {renderer{fixedBot: true}, "a model with a bot renders the same as one with none"},
	} {
		got := strings.Join(recordRender(tc.r).failures, "\n")
		if !strings.Contains(got, tc.want) {
			t.Errorf("%s: failures = %q, want one containing %q", name, got, tc.want)
		}
	}
}
