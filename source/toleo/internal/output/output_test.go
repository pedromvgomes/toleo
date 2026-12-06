package output_test

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"testing"

	"github.com/pedromvgomes/toleo/internal/output"
)

type failWriter struct{}

func (failWriter) Write([]byte) (int, error) { return 0, errors.New("disk full") }

func TestPrint(t *testing.T) {
	humanErr := errors.New("render failed")
	tests := []struct {
		name    string
		json    bool
		data    any
		human   func(io.Writer) error
		want    string
		wantErr error
	}{
		{
			name:  "json envelope",
			json:  true,
			data:  map[string]string{"name": "a"},
			human: func(io.Writer) error { return errors.New("must not run") },
			want:  "{\n  \"schema\": 10,\n  \"command\": \"list\",\n  \"data\": {\n    \"name\": \"a\"\n  }\n}\n",
		},
		{
			name:  "human output",
			data:  nil,
			human: func(w io.Writer) error { _, err := fmt.Fprint(w, "hello\n"); return err },
			want:  "hello\n",
		},
		{
			name:    "human renderer error",
			human:   func(io.Writer) error { return humanErr },
			wantErr: humanErr,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var buf bytes.Buffer
			p := output.NewPrinter(tt.json, &buf)
			if p.JSON() != tt.json {
				t.Errorf("JSON() = %v", p.JSON())
			}
			err := p.Print("list", tt.data, tt.human)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("err = %v, want %v", err, tt.wantErr)
			}
			if buf.String() != tt.want {
				t.Errorf("output = %q, want %q", buf.String(), tt.want)
			}
		})
	}
}

func TestPrintJSONFailures(t *testing.T) {
	if err := output.NewPrinter(true, io.Discard).Print("x", make(chan int), nil); err == nil {
		t.Error("unmarshalable data: want error")
	}
	if err := output.NewPrinter(true, failWriter{}).Print("x", 1, nil); err == nil {
		t.Error("failing writer: want error")
	}
}

func TestPrintError(t *testing.T) {
	plain := errors.New("boom")
	coded := &output.Error{Code: "not-found", Message: "no such module"}
	tests := []struct {
		name string
		json bool
		err  error
		want string
	}{
		{
			name: "coded error",
			json: true,
			err:  coded,
			want: "{\n  \"schema\": 10,\n  \"command\": \"show\",\n  \"error\": {\n    \"message\": \"no such module\",\n    \"code\": \"not-found\"\n  }\n}\n",
		},
		{
			name: "wrapped coded error",
			json: true,
			err:  fmt.Errorf("wrap: %w", coded),
			want: "{\n  \"schema\": 10,\n  \"command\": \"show\",\n  \"error\": {\n    \"message\": \"wrap: no such module\",\n    \"code\": \"not-found\"\n  }\n}\n",
		},
		{
			name: "plain error",
			json: true,
			err:  plain,
			want: "{\n  \"schema\": 10,\n  \"command\": \"show\",\n  \"error\": {\n    \"message\": \"boom\",\n    \"code\": \"internal\"\n  }\n}\n",
		},
		{name: "human mode writes nothing", err: plain},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var buf bytes.Buffer
			got := output.NewPrinter(tt.json, &buf).PrintError("show", tt.err)
			if got != tt.err {
				t.Errorf("returned %v, want the error itself, %v", got, tt.err)
			}
			if buf.String() != tt.want {
				t.Errorf("output = %q, want %q", buf.String(), tt.want)
			}
		})
	}
}

func TestPrintErrorWriteFailureKeepsOriginal(t *testing.T) {
	orig := errors.New("boom")
	got := output.NewPrinter(true, failWriter{}).PrintError("show", orig)
	if !errors.Is(got, orig) {
		t.Errorf("returned %v, want it to wrap %v", got, orig)
	}
}

func TestErrorMessage(t *testing.T) {
	if got := (&output.Error{Code: "c", Message: "m"}).Error(); got != "m" {
		t.Errorf("Error() = %q", got)
	}
}
