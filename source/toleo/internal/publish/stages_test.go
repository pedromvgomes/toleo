package publish

import (
	"strings"
	"testing"
	"testing/fstest"

	"github.com/pedromvgomes/toleo/internal/config"
	"github.com/pedromvgomes/toleo/internal/git"
	"github.com/pedromvgomes/toleo/internal/git/gittest"
	"github.com/pedromvgomes/toleo/internal/language"
	"github.com/pedromvgomes/toleo/internal/language/languagetest"
	"github.com/pedromvgomes/toleo/internal/planfile"
	"github.com/pedromvgomes/toleo/internal/workspace"
)

// stubWorkspace is a workspace of one module of the stub language.
func stubWorkspace(t *testing.T) (config.Config, *workspace.Workspace) {
	t.Helper()
	cfg := config.Config{Modules: []config.Module{{Path: "s", Language: languagetest.StubName, Distribution: config.DistributionTag, TagPrefix: "s/"}}}
	ws, err := workspace.Load(fstest.MapFS{}, cfg)
	if err != nil {
		t.Fatal(err)
	}
	return cfg, ws
}

func TestGuardrailsAndVerifyNeedTheStagesOfEveryLanguage(t *testing.T) {
	languagetest.Use(t, languagetest.Stub{})
	cfg, ws := stubWorkspace(t)
	f := planfile.File{Releases: []planfile.Release{{Path: "s", Module: "s", Version: "v1.0.0"}}}
	g := gittest.NewFake()
	if err := guardrails(g, "HEAD", cfg, f, ws, map[string][]git.Tag{}); err != nil {
		t.Errorf("guardrails = %v, want the stub to be judged without findings", err)
	}
	v, err := Verify(t.Context(), VerifyDeps{}, []Target{{
		Release: Release{Path: "s", Module: "s", Version: "v1.0.0", Tag: "s/v1.0.0"}, Workspace: ws, Config: cfg,
	}}, VerifyOptions{})
	if err != nil || !v.OK || len(v.Verified) != 0 {
		t.Errorf("Verify = %+v, %v; want nothing verified for a stub", v, err)
	}

	language.UnregisterStages(languagetest.StubName)
	err = guardrails(g, "HEAD", cfg, f, ws, map[string][]git.Tag{})
	if err == nil || !strings.Contains(err.Error(), `no stages registered for language "stub"`) {
		t.Errorf("guardrails err = %v", err)
	}
	_, err = Verify(t.Context(), VerifyDeps{}, []Target{{
		Release: Release{Path: "s", Module: "s", Version: "v1.0.0", Tag: "s/v1.0.0"}, Workspace: ws, Config: cfg,
	}}, VerifyOptions{})
	if err == nil || !strings.Contains(err.Error(), `no stages registered for language "stub"`) {
		t.Errorf("Verify err = %v", err)
	}
}
