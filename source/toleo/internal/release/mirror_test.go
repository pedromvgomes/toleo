package release

import (
	"testing"

	"github.com/pedromvgomes/toleo/internal/git/gittest"
	"github.com/pedromvgomes/toleo/internal/output"
	"github.com/pedromvgomes/toleo/internal/planfile"
)

// The vanity repository: hatua.dev/go in go/ and hatua.dev/runner in runner/, module paths
// unrelated to their directories, tagged with the prefixes go/ and runner/, which a mirror's tags
// do not carry. runner requires go, and both are tagged v0.1.0.
const vanityConfig = `version: 1
modules:
  - path: go
    language: go
    distribution: registry
    tag_prefix: go/
  - path: runner
    language: go
    distribution: registry
    tag_prefix: runner/
`

const vanitySumGo1 = "hatua.dev/go v0.1.0 h1:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa=\n" +
	"hatua.dev/go v0.1.0/go.mod h1:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=\n"

func vanityRepo(t *testing.T) *gittest.Repo {
	t.Helper()
	r := gittest.NewRepo(t)
	r.Write(".toleo.yaml", vanityConfig)
	r.Write("go/go.mod", "module hatua.dev/go\n\ngo 1.22\n")
	r.Write("go/hatua.go", "package hatua\n\n// Hello greets.\nfunc Hello() string { return \"hi\" }\n")
	r.Write("runner/go.mod", "module hatua.dev/runner\n\ngo 1.22\n\nrequire hatua.dev/go v0.1.0\n")
	r.Write("runner/go.sum", vanitySumGo1)
	r.Write("runner/main.go", "package main\n\nimport \"hatua.dev/go\"\n\nfunc main() { println(hatua.Hello()) }\n")
	r.Commit("chore: start", ".")
	r.Tag("go/v0.1.0")
	r.Tag("runner/v0.1.0")
	return r
}

// vanityReleases release go at v0.2.0 and runner, which cascades from it, at v0.1.1.
func vanityReleases() []Release {
	return []Release{
		{Dir: "go", Module: "hatua.dev/go", Previous: "v0.1.0", Version: "v0.2.0", Level: 0,
			Reason: planfile.ReasonChanged, Notes: "## v0.2.0 - 2026-12-01\n\n### Features\n\n- greet (abc1234)\n"},
		{Dir: "runner", Module: "hatua.dev/runner", Previous: "v0.1.0", Version: "v0.1.1", Level: 1,
			Reason: planfile.ReasonCascade, Notes: "## v0.1.1 - 2026-12-01\n\n### Other changes\n\n- Require hatua.dev/go v0.2.0\n"},
	}
}

// writeVanity writes the vanity release and commits it.
func writeVanity(t *testing.T) *gittest.Repo {
	t.Helper()
	r := vanityRepo(t)
	if err := newTestWriter(r, nil, nil, output.Real{}).Write(preparedAt(t, r, vanityReleases())); err != nil {
		t.Fatal(err)
	}
	r.Commit("chore: release", ".")
	return r
}

func TestWritePinsTheRequireOfAVanityPathModuleToItsPlannedVersion(t *testing.T) {
	r := writeVanity(t)
	want := "module hatua.dev/runner\n\ngo 1.22\n\nrequire hatua.dev/go v0.2.0\n"
	if got := readFile(t, r, "runner/go.mod"); got != want {
		t.Errorf("runner/go.mod =\n%s\nwant\n%s", got, want)
	}
}

func TestWriteRecordsTheGoSumLinesOfAVanityPathModuleInItsDependent(t *testing.T) {
	r := writeVanity(t)
	if got, want := readFile(t, r, "runner/go.sum"), goSumLines(t, r, "go", "hatua.dev/go", "v0.2.0"); got != want {
		t.Errorf("runner/go.sum =\n%s\nwant the replaced v0.1.0 lines gone and\n%s", got, want)
	}
}
