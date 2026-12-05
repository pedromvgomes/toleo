package forgetest

import (
	"errors"
	"fmt"
	"runtime"
	"strings"
	"testing"

	"github.com/pedromvgomes/toleo/internal/forge"
)

func TestFakeWithDraftsPassesTheContract(t *testing.T) {
	Run(t, func(testing.TB) forge.Forge { return NewFake() })
}

func TestFakeWithoutDraftsPassesTheContract(t *testing.T) {
	Run(t, func(testing.TB) forge.Forge { return NewFake(WithoutDrafts()) })
}

// shown is a forge without drafts that still shows a staged release, not final, to
// FindRelease.
type shown struct{ *Fake }

func (shown) Capabilities() forge.Capabilities { return forge.Capabilities{} }

func TestAForgeWithoutDraftsMayShowAStagedReleaseNotFinal(t *testing.T) {
	Run(t, func(testing.TB) forge.Forge { return shown{NewFake()} })
}

// recorder is a testing.TB that records failures instead of failing the test that runs
// the suite.
type recorder struct {
	testing.TB
	failures []string
}

func (r *recorder) Helper() {}

func (r *recorder) Errorf(format string, args ...any) {
	r.failures = append(r.failures, fmt.Sprintf(format, args...))
}

func (r *recorder) Fatalf(format string, args ...any) {
	r.Errorf(format, args...)
	runtime.Goexit()
}

// failures runs the suite on newForge and returns what it reported.
func failures(newForge func(testing.TB) forge.Forge) []string {
	r := &recorder{}
	done := make(chan struct{})
	go func() {
		defer close(done)
		Run(r, newForge)
	}()
	<-done
	return r.failures
}

// broken is a Fake whose methods a test replaces.
type broken struct {
	*Fake
	updatePR   func() (*forge.PR, error)
	findOpenPR func() (*forge.PR, error)
}

func (b broken) UpdatePR(n int, title, body string) (*forge.PR, error) {
	if b.updatePR != nil {
		return b.updatePR()
	}
	return b.Fake.UpdatePR(n, title, body)
}

func (b broken) FindOpenPR(head, base string) (*forge.PR, error) {
	if b.findOpenPR != nil {
		return b.findOpenPR()
	}
	return b.Fake.FindOpenPR(head, base)
}

func TestTheSuiteReportsAnUnmetExpectationAndGoesOn(t *testing.T) {
	got := failures(func(testing.TB) forge.Forge {
		return broken{Fake: NewFake(), updatePR: func() (*forge.PR, error) { return &forge.PR{}, nil }}
	})
	if len(got) == 0 || !strings.Contains(got[0], "UpdatePR") {
		t.Fatalf("failures = %q, want UpdatePR reported", got)
	}
}

func TestTheSuiteStopsAtAnOperationThatFails(t *testing.T) {
	got := failures(func(testing.TB) forge.Forge {
		n := 0
		return broken{Fake: NewFake(), findOpenPR: func() (*forge.PR, error) {
			if n++; n > 1 {
				return nil, errors.New("down")
			}
			return nil, nil
		}}
	})
	if len(got) == 0 || !strings.Contains(got[len(got)-1], "FindOpenPR: down") {
		t.Fatalf("failures = %q, want the failing operation named", got)
	}
}
