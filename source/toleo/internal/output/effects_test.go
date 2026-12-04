package output

import (
	"bytes"
	"errors"
	"reflect"
	"testing"
)

type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, errors.New("write failed") }

func TestDryRunNeverRunsAndReportsInOrder(t *testing.T) {
	var buf bytes.Buffer
	d := NewDryRun(&buf)
	called := false
	fn := func() error { called = true; return errors.New("boom") }
	for _, desc := range []string{"tag libs/a/v0.2.0", "push tags"} {
		if err := d.Do(desc, fn); err != nil {
			t.Fatalf("Do: %v", err)
		}
	}
	if called {
		t.Fatal("dry run called fn")
	}
	if got, want := buf.String(), "would tag libs/a/v0.2.0\nwould push tags\n"; got != want {
		t.Fatalf("printed %q, want %q", got, want)
	}
	want := []string{"tag libs/a/v0.2.0", "push tags"}
	if got := d.Descriptions(); !reflect.DeepEqual(got, want) {
		t.Fatalf("Descriptions = %v, want %v", got, want)
	}
	if got := Planned(d); !reflect.DeepEqual(got, want) {
		t.Fatalf("Planned = %v, want %v", got, want)
	}
}

func TestDryRunDescriptionsAreACopy(t *testing.T) {
	d := NewDryRun(&bytes.Buffer{})
	_ = d.Do("a", nil)
	d.Descriptions()[0] = "changed"
	if got := d.Descriptions()[0]; got != "a" {
		t.Fatalf("Descriptions aliases the record: %q", got)
	}
}

func TestDryRunReturnsWriteError(t *testing.T) {
	if err := NewDryRun(failWriter{}).Do("x", nil); err == nil {
		t.Fatal("want the write error")
	}
}

func TestRealRunsAndPropagatesError(t *testing.T) {
	called := false
	if err := (Real{}).Do("x", func() error { called = true; return nil }); err != nil || !called {
		t.Fatalf("err = %v, called = %t", err, called)
	}
	want := errors.New("boom")
	if err := (Real{}).Do("x", func() error { return want }); !errors.Is(err, want) {
		t.Fatalf("err = %v, want %v", err, want)
	}
}

func TestPlannedOfRealIsNil(t *testing.T) {
	if got := Planned(Real{}); got != nil {
		t.Fatalf("Planned = %v, want nil", got)
	}
}
