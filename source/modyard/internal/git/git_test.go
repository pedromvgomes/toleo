package git

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestShallowErrorNamesBothRemedies(t *testing.T) {
	var err error = &ShallowError{Rev: "abc123"}
	msg := err.Error()
	for _, want := range []string{"abc123", "git fetch --unshallow", "fetch-depth: 0"} {
		if !strings.Contains(msg, want) {
			t.Errorf("message %q lacks %q", msg, want)
		}
	}
}

func TestShallowErrorMatchesThroughWrapping(t *testing.T) {
	err := fmt.Errorf("computing release: %w", &ShallowError{Rev: "v1"})
	var shallow *ShallowError
	if !errors.As(err, &shallow) || shallow.Rev != "v1" {
		t.Fatalf("errors.As failed: %v", err)
	}
}
