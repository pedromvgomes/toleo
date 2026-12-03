package app

import (
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
)

var (
	// commandLine matches a line of the "Available Commands:" block of a help text.
	commandLine = regexp.MustCompile(`^  ([a-z][a-z0-9-]*)\s`)
	// flagLine matches a line of the "Flags:" block, with or without a shorthand.
	flagLine = regexp.MustCompile(`^\s+(?:-[a-zA-Z], )?--([a-z][a-z0-9-]*)`)
)

// helpBlock returns the lines of help under heading, up to the next blank
// line.
func helpBlock(help, heading string) []string {
	var block []string
	in := false
	for _, line := range strings.Split(help, "\n") {
		switch {
		case line == heading:
			in = true
		case in && line == "":
			return block
		case in:
			block = append(block, line)
		}
	}
	return block
}

// helpCommands returns the command names a help text lists.
func helpCommands(help string) []string {
	var names []string
	for _, line := range helpBlock(help, "Available Commands:") {
		if m := commandLine.FindStringSubmatch(line); m != nil {
			names = append(names, m[1])
		}
	}
	return names
}

// helpFlags returns the long flag names a help text lists, bar --help, which
// every command has.
func helpFlags(help string) []string {
	var names []string
	for _, line := range helpBlock(help, "Flags:") {
		if m := flagLine.FindStringSubmatch(line); m != nil && m[1] != "help" {
			names = append(names, m[1])
		}
	}
	return names
}

// commandFlags returns, for every command of the App and every subcommand of
// a command group, by its name below the root ("repo sync"), the long flags it
// accepts, read from the help the App prints.
func commandFlags(t *testing.T) map[string][]string {
	t.Helper()
	d := testDeps(t, newServer(t))
	tree := map[string][]string{}
	var walk func(path []string)
	walk = func(path []string) {
		help := run(t, d, append(path, "--help")...).stdout
		if len(path) > 0 {
			tree[strings.Join(path, " ")] = helpFlags(help)
		}
		for _, name := range helpCommands(help) {
			walk(append(slices.Clone(path), name))
		}
	}
	walk(nil)
	return tree
}

// docSection returns the text of the "## toleomoja <name>" section of doc, up to
// the next "## " heading, and whether there is one.
func docSection(doc, name string) (string, bool) {
	heading := "## toleomoja " + name + "\n"
	i := strings.Index(doc, "\n"+heading)
	if i < 0 {
		return "", false
	}
	rest := doc[i+1+len(heading):]
	if j := strings.Index(rest, "\n## "); j >= 0 {
		rest = rest[:j]
	}
	return rest, true
}

// undocumented returns what doc does not cover of tree: a command without a
// "## toleomoja <name>" section, and each flag its section does not mention as
// a literal `--flag`.
func undocumented(doc string, tree map[string][]string) []string {
	var missing []string
	for name, flags := range tree {
		section, ok := docSection(doc, name)
		if !ok {
			missing = append(missing, "command "+name)
			continue
		}
		for _, flag := range flags {
			if !strings.Contains(section, "`--"+flag+"`") {
				missing = append(missing, name+" --"+flag)
			}
		}
	}
	slices.Sort(missing)
	return missing
}

func TestUndocumentedReportsWhatTheReferenceLacks(t *testing.T) {
	const doc = "# Commands\n\n" +
		"## toleomoja graph\n\nUse `--json` and `--level`.\n\n" +
		"## toleomoja status\n\nUse `--json`.\n"
	tests := []struct {
		name string
		tree map[string][]string
		want []string
	}{
		{
			name: "every command and flag is documented",
			tree: map[string][]string{"graph": {"json", "level"}, "status": {"json"}},
			want: nil,
		},
		{
			name: "a flag the section does not mention",
			tree: map[string][]string{"graph": {"json", "level", "depth"}, "status": {"json"}},
			want: []string{"graph --depth"},
		},
		{
			name: "a flag that only another section mentions",
			tree: map[string][]string{"graph": {"json"}, "status": {"json", "level"}},
			want: []string{"status --level"},
		},
		{
			name: "a command without a section",
			tree: map[string][]string{"graph": {"json"}, "verify": {"json"}},
			want: []string{"command verify"},
		},
		{
			name: "a flag named only in prose without code formatting",
			tree: map[string][]string{"status": {"json", "since"}},
			want: []string{"status --since"},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := undocumented(doc, tc.tree); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("undocumented = %v, want %v", got, tc.want)
			}
		})
	}
}

func TestHelpParsingReadsCommandsAndFlags(t *testing.T) {
	const help = "Usage:\n  toleomoja [command]\n\nAvailable Commands:\n" +
		"  graph       Show the graph\n  update      Update toleomoja\n\n" +
		"Flags:\n      --dry-run[=true|false]   report\n  -h, --help[=true|false]      help\n" +
		"      --json[=true|false]      print\n\nUse more.\n"
	if got, want := helpCommands(help), []string{"graph", "update"}; !reflect.DeepEqual(got, want) {
		t.Errorf("helpCommands = %v, want %v", got, want)
	}
	if got, want := helpFlags(help), []string{"dry-run", "json"}; !reflect.DeepEqual(got, want) {
		t.Errorf("helpFlags = %v, want %v", got, want)
	}
}

// TestCommandsReferenceCoversTheCLI fails when a command or flag of the App is
// missing from docs/commands.md.
func TestCommandsReferenceCoversTheCLI(t *testing.T) {
	tree := commandFlags(t)
	if len(tree) == 0 {
		t.Fatal("the App lists no commands")
	}
	doc, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "docs", "commands.md"))
	if err != nil {
		t.Fatalf("reading the command reference: %v", err)
	}
	if missing := undocumented(string(doc), tree); len(missing) > 0 {
		t.Errorf("docs/commands.md does not cover: %v", missing)
	}
}
