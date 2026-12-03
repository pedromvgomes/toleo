package distribution

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/toleomoja/toleomoja/internal/app"
	"go.vipengele.org/cli/spec"
	"go.yaml.in/yaml/v3"
)

const stackRoot = "../../../.."

type stack struct {
	Description  string   `yaml:"description"`
	Root         string   `yaml:"root"`
	Skills       []string `yaml:"skills"`
	Instructions []string `yaml:"instructions"`
}

type skillMeta struct {
	Name        string `yaml:"name"`
	Description string `yaml:"description"`
}

func stackPath(root string) string {
	return filepath.Join(root, "agentic", "stacks", "toleomoja.yaml")
}

func skillPath(root, name string) string {
	return filepath.Join(root, "agentic", "skills", name, "SKILL.md")
}

func instructionPath(root, name string) string {
	return filepath.Join(root, "agentic", "instructions", name+".md")
}

// parseFrontmatter returns the YAML metadata between the leading `---` lines of a skill, and an
// error when there is none, it is malformed, or it lacks a name or description.
func parseFrontmatter(text string) (skillMeta, error) {
	var meta skillMeta
	rest, ok := strings.CutPrefix(text, "---\n")
	if !ok {
		return meta, errors.New("no frontmatter")
	}
	block, _, ok := strings.Cut(rest, "\n---\n")
	if !ok {
		return meta, errors.New("unterminated frontmatter")
	}
	if err := yaml.Unmarshal([]byte(block), &meta); err != nil {
		return meta, fmt.Errorf("frontmatter: %w", err)
	}
	if meta.Name == "" || meta.Description == "" {
		return meta, errors.New("frontmatter needs a name and a description")
	}
	return meta, nil
}

// validateStack reports why the stack file under root is not publishable: it does not parse, has
// no description, or lists a skill or instruction whose definition is missing or whose
// frontmatter is not the skill's own.
func validateStack(root string) error {
	raw, err := os.ReadFile(stackPath(root))
	if err != nil {
		return err
	}
	var s stack
	if err := yaml.Unmarshal(raw, &s); err != nil {
		return err
	}
	if s.Description == "" {
		return errors.New("stack has no description")
	}
	if s.Root != "agentic" {
		return errors.New("stack root must be agentic, where its definitions live")
	}
	for _, name := range s.Skills {
		text, err := os.ReadFile(skillPath(root, name))
		if err != nil {
			return err
		}
		meta, err := parseFrontmatter(string(text))
		if err != nil {
			return fmt.Errorf("skill %s: %w", name, err)
		}
		if meta.Name != name {
			return fmt.Errorf("skill %s: frontmatter name is %q", name, meta.Name)
		}
	}
	for _, name := range s.Instructions {
		if _, err := os.Stat(instructionPath(root, name)); err != nil {
			return err
		}
	}
	return nil
}

var commandMention = regexp.MustCompile("`toleomoja ([a-z][a-z-]*)")

// mentionedCommands returns the commands text invokes in backticks, as in `toleomoja status --json`.
func mentionedCommands(text string) []string {
	var names []string
	for _, m := range commandMention.FindAllStringSubmatch(text, -1) {
		if !slices.Contains(names, m[1]) {
			names = append(names, m[1])
		}
	}
	return names
}

// helpCommands returns the command names listed by the help of an App.
func helpCommands(help string) []string {
	var names []string
	in := false
	for _, line := range strings.Split(help, "\n") {
		switch {
		case strings.HasPrefix(line, "Available Commands:"):
			in = true
		case !in:
		case strings.TrimSpace(line) == "":
			return names
		default:
			names = append(names, strings.Fields(line)[0])
		}
	}
	return names
}

func appCommands(t *testing.T) []string {
	t.Helper()
	var stdout bytes.Buffer
	env := &spec.Env{Stdout: &stdout}
	if code := app.New(app.Deps{}).ExecuteArgs(env, []string{"--help"}); code != 0 {
		t.Fatalf("--help exit code = %d", code)
	}
	names := helpCommands(stdout.String())
	if len(names) == 0 {
		t.Fatal("help lists no commands")
	}
	return names
}

func TestStackIsPublishable(t *testing.T) {
	if err := validateStack(stackRoot); err != nil {
		t.Fatal(err)
	}
}

func TestStackListsSkillAndInstruction(t *testing.T) {
	var s stack
	if err := yaml.Unmarshal([]byte(readFile(t, stackPath(stackRoot))), &s); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(s.Skills, []string{"toleomoja"}) || !slices.Equal(s.Instructions, []string{"toleomoja-workspace"}) {
		t.Errorf("stack lists skills %v and instructions %v", s.Skills, s.Instructions)
	}
}

func TestStackFailures(t *testing.T) {
	good := "---\nname: toleomoja\ndescription: d\n---\nbody\n"
	cases := map[string]struct {
		stack, skill string
		instruction  bool
	}{
		"missing stack file":           {},
		"malformed stack":              {stack: "skills: [", skill: good},
		"no description":               {stack: "root: agentic\nskills: [toleomoja]\n", skill: good},
		"wrong root":                   {stack: "description: d\nskills: [toleomoja]\n", skill: good},
		"missing skill":                {stack: "description: d\nroot: agentic\nskills: [toleomoja]\n"},
		"skill without frontmatter":    {stack: "description: d\nroot: agentic\nskills: [toleomoja]\n", skill: "body\n"},
		"skill named for another":      {stack: "description: d\nroot: agentic\nskills: [toleomoja]\n", skill: "---\nname: other\ndescription: d\n---\n"},
		"missing instruction":          {stack: "description: d\nroot: agentic\nskills: [toleomoja]\ninstructions: [x]\n", skill: good},
		"unreadable stack path is dir": {stack: "\x00dir"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			if c.stack == "\x00dir" {
				if err := os.MkdirAll(stackPath(root), 0o755); err != nil {
					t.Fatal(err)
				}
			} else if c.stack != "" {
				write(t, stackPath(root), c.stack)
			}
			if c.skill != "" {
				write(t, skillPath(root, "toleomoja"), c.skill)
			}
			if err := validateStack(root); err == nil {
				t.Error("validateStack succeeded")
			}
		})
	}
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestSkillFrontmatter(t *testing.T) {
	meta, err := parseFrontmatter(readFile(t, skillPath(stackRoot, "toleomoja")))
	if err != nil {
		t.Fatal(err)
	}
	if meta.Name != "toleomoja" {
		t.Errorf("name = %q", meta.Name)
	}
}

func TestParseFrontmatterFailures(t *testing.T) {
	for name, text := range map[string]string{
		"none":         "# title\n",
		"unterminated": "---\nname: a\ndescription: b\n",
		"malformed":    "---\nname: [\n---\n",
		"no name":      "---\ndescription: b\n---\n",
		"no desc":      "---\nname: a\n---\n",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := parseFrontmatter(text); err == nil {
				t.Error("parseFrontmatter succeeded")
			}
		})
	}
}

func TestMentionedCommands(t *testing.T) {
	got := mentionedCommands("see `toleomoja status --json`, `toleomoja status`, `.toleomoja.yaml`, toleomoja graph and `toleomoja exec -- x`")
	if want := []string{"status", "exec"}; !slices.Equal(got, want) {
		t.Errorf("mentionedCommands = %v, want %v", got, want)
	}
}

func TestHelpCommands(t *testing.T) {
	got := helpCommands("Usage:\n\nAvailable Commands:\n  a   Do a\n  b   Do b\n\nFlags:\n")
	if want := []string{"a", "b"}; !slices.Equal(got, want) {
		t.Errorf("helpCommands = %v, want %v", got, want)
	}
	if got := helpCommands("Usage:\n"); got != nil {
		t.Errorf("helpCommands without a list = %v", got)
	}
}

func TestStackTextNamesRealCommands(t *testing.T) {
	commands := appCommands(t)
	for _, path := range []string{skillPath(stackRoot, "toleomoja"), instructionPath(stackRoot, "toleomoja-workspace")} {
		mentioned := mentionedCommands(readFile(t, path))
		if len(mentioned) == 0 {
			t.Errorf("%s mentions no command", path)
		}
		for _, name := range mentioned {
			if !slices.Contains(commands, name) {
				t.Errorf("%s mentions `toleomoja %s`, which is not a command of the App %v", path, name, commands)
			}
		}
	}
}

func TestSkillMentionsCoreCommands(t *testing.T) {
	mentioned := mentionedCommands(readFile(t, skillPath(stackRoot, "toleomoja")))
	for _, name := range []string{"init", "status", "graph", "check", "verify", "release"} {
		if !slices.Contains(mentioned, name) {
			t.Errorf("skill does not mention `toleomoja %s`", name)
		}
	}
}

func TestStackTextStatesTheHardRules(t *testing.T) {
	rules := map[string][]string{
		skillPath(stackRoot, "toleomoja"):                 {"`go.work` and `go.work.sum` are never committed", "Never create a tag"},
		instructionPath(stackRoot, "toleomoja-workspace"): {"Never commit `go.work`", "Never create a tag"},
	}
	for path, wants := range rules {
		text := readFile(t, path)
		for _, want := range wants {
			if !strings.Contains(text, want) {
				t.Errorf("%s lacks %q", path, want)
			}
		}
	}
}
