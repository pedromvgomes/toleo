package language_test

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/pedromvgomes/toleo/internal/git/gittest"
	"github.com/pedromvgomes/toleo/internal/language"
	"github.com/pedromvgomes/toleo/internal/output"
)

type noStages struct{ id string }

func (noStages) Prepare(language.PrepareRequest) (language.Session, error) { return nil, nil }
func (noStages) Resolve(language.ResolveRequest) ([]language.EnvVar, error) {
	return nil, nil
}
func (noStages) Verify(context.Context, language.VerifyRequest) ([]language.Verified, error) {
	return nil, nil
}
func (noStages) Check(language.CheckRequest) []language.Violation { return nil }

func TestRegisterStagesReplacesAndUnregisterRemoves(t *testing.T) {
	t.Cleanup(func() { language.UnregisterStages("fake") })
	if _, ok := language.StagesFor("fake"); ok {
		t.Fatal("stages registered before the test")
	}
	language.RegisterStages("fake", noStages{id: "one"})
	language.RegisterStages("fake", noStages{id: "two"})
	s, ok := language.StagesFor("fake")
	if !ok || s.(noStages).id != "two" {
		t.Errorf("stages = %v, %v; want the later registration", s, ok)
	}
	got, err := language.RequireStages("fake")
	if err != nil || got.(noStages).id != "two" {
		t.Errorf("RequireStages = %v, %v", got, err)
	}
	language.UnregisterStages("fake")
	if _, ok := language.StagesFor("fake"); ok {
		t.Error("stages still registered after UnregisterStages")
	}
	if _, err := language.RequireStages("fake"); err == nil || !strings.Contains(err.Error(), `"fake"`) {
		t.Errorf("RequireStages of an unregistered language: err = %v", err)
	}
}

func TestGroupByOrdersGroupsByLanguageAndKeepsItemOrder(t *testing.T) {
	units := []language.Unit{
		{Dir: "z", Language: "ts"}, {Dir: "a", Language: "go"}, {Dir: "b", Language: "ts"}, {Dir: "c", Language: "go"},
	}
	got := language.GroupBy(units, func(u language.Unit) string { return u.Language })
	want := []language.Group[language.Unit]{
		{Language: "go", Items: []language.Unit{units[1], units[3]}},
		{Language: "ts", Items: []language.Unit{units[0], units[2]}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("groups = %+v, want %+v", got, want)
	}
	if got := language.GroupBy(nil, func(u language.Unit) string { return u.Language }); got != nil {
		t.Errorf("groups of nothing = %+v", got)
	}
}

func TestRequireHeadAcceptsTargetsAtHead(t *testing.T) {
	g := gittest.NewFake()
	head := g.AddCommit("feat: a", "")
	if err := language.RequireHead(g, []language.Target{{Commit: head, Tag: "v1.0.0"}}); err != nil {
		t.Errorf("err = %v", err)
	}
}

func TestRequireHeadRefusesATargetOffHead(t *testing.T) {
	g := gittest.NewFake()
	old := g.AddCommit("feat: a", "")
	g.AddCommit("feat: b", "")
	err := language.RequireHead(g, []language.Target{{Commit: old, Tag: "v1.0.0"}})
	var coded *output.Error
	if !errors.As(err, &coded) || coded.Code != language.CodeUsage || !strings.Contains(err.Error(), "v1.0.0") {
		t.Errorf("err = %v, want a usage error naming the tag", err)
	}
}

func TestRequireHeadReportsAHeadGitCannotResolve(t *testing.T) {
	g := gittest.NewFake()
	err := language.RequireHead(g, []language.Target{{Commit: "x"}})
	var coded *output.Error
	if !errors.As(err, &coded) || coded.Code != language.CodeGit {
		t.Errorf("err = %v, want a git error", err)
	}
}
