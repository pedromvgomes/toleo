package golang

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/gosum"
	"github.com/pedromvgomes/toleo/internal/language"
	"github.com/pedromvgomes/toleo/internal/output"
)

// goRunner runs the real go command with c.Env over the test's environment.
func goRunner(ctx context.Context, c language.Cmd) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "go", c.Args...)
	cmd.Dir = c.Dir
	cmd.Env = append(os.Environ(), append([]string{"GOTOOLCHAIN=local"}, c.Env...)...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return append(out, stderr.Bytes()...), err
	}
	return out, nil
}

// A version of a releasing module that is not planned is not served by the
// file proxy, so the go command fetches it from the upstream proxy, and the
// module's path in GONOSUMDB keeps the checksum database from checking it. A
// go.sum line tidy adds for such a version stops the release, so a tampered
// upstream go.mod of that version never reaches a committed go.sum.
func TestPinRefusesAGoSumLineTidyAddsForAnUnplannedVersionOfAReleasingModule(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("no go command")
	}
	// c is a third-party module at go 1.16 (an unpruned module graph) that
	// requires example.com/a v0.1.0. a's planned v0.2.0 starts requiring c, and
	// b, which imports a, has a go.sum that holds neither c nor a v0.1.0.
	// a's go.sum holds c but not a v0.1.0/go.mod, which go mod tidy in a adds:
	// with that line a's own tidy, which runs first in the same module cache,
	// refuses the tampered go.mod with a checksum mismatch.
	upstream := t.TempDir()
	tamperedMod := []byte("module example.com/a\n\ngo 1.16\n// tampered\n")
	cMod := []byte("module example.com/c\n\ngo 1.16\n\nrequire example.com/a v0.1.0\n")
	upTree := fstest.MapFS{
		"c/go.mod": {Data: cMod},
		"c/c.go":   {Data: []byte("package c\n\nconst C = 1\n")},
		"a/go.mod": {Data: tamperedMod},
		"a/a.go":   {Data: []byte("package a\n")},
	}
	at := time.Unix(0, 0).UTC()
	if err := gosum.SeedProxy(upstream, []gosum.Planned{
		{Path: "example.com/c", Version: "v0.1.0", Dir: "c", Time: at, GoMod: cMod},
		{Path: "example.com/a", Version: "v0.1.0", Dir: "a", Time: at, GoMod: tamperedMod},
	}, upTree); err != nil {
		t.Fatal(err)
	}
	_, tamperedHash, err := gosum.Hashes(filepath.Join(upstream, "example.com", "c", "@v", "v0.1.0.zip"), tamperedMod)
	if err != nil {
		t.Fatal(err)
	}
	cZip, cModHash, err := gosum.Hashes(filepath.Join(upstream, "example.com", "c", "@v", "v0.1.0.zip"), cMod)
	if err != nil {
		t.Fatal(err)
	}

	fsys := fstest.MapFS{
		"a/go.mod": {Data: []byte("module example.com/a\n\ngo 1.26\n\nrequire example.com/c v0.1.0\n")},
		"a/go.sum": {Data: []byte("example.com/c v0.1.0 " + cZip + "\nexample.com/c v0.1.0/go.mod " + cModHash + "\n")},
		"a/a.go":   {Data: []byte("package a\n\nimport \"example.com/c\"\n\nconst A = c.C\n")},
		"b/go.mod": {Data: []byte("module example.com/b\n\ngo 1.26\n\nrequire example.com/a v0.1.5\n")},
		"b/b.go":   {Data: []byte("package b\n\nimport \"example.com/a\"\n\nconst B = a.A\n")},
	}
	cfg := config.Config{Modules: []config.Module{
		{Path: "a", Language: config.LanguageGo, Distribution: config.DistributionRegistry, TagPrefix: "a/"},
		{Path: "b", Language: config.LanguageGo, Distribution: config.DistributionRegistry, TagPrefix: "b/"},
	}}
	us := units()[:2]
	// GONOSUMDB names c only so that the test runs offline: it stands in for
	// the checksum database vouching for the honest c v0.1.0.
	env := map[string]string{"GOPROXY": fileURL(upstream), "GONOSUMDB": "example.com/c"}
	s, err := Stages{}.Prepare(language.PrepareRequest{FS: fsys, Config: cfg, Units: us, Run: goRunner,
		Getenv: func(k string) string { return env[k] }, TempDir: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	changes, err := s.Pin(fsys)
	var oe *output.Error
	if !errors.As(err, &oe) || oe.Code != CodeTidy || !strings.Contains(oe.Message, "example.com/a v0.1.0/go.mod "+tamperedHash) ||
		!strings.Contains(oe.Message, "releasing module example.com/a") {
		t.Fatalf("Pin = %+v, %v, want a tidy error naming the line of the tampered go.mod (%s) and example.com/a", changes, err, tamperedHash)
	}
}
