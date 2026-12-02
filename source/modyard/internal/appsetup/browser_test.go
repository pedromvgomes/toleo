package appsetup

import (
	"errors"
	"reflect"
	"testing"
)

func TestNewOpenerUsesThePlatformHandler(t *testing.T) {
	const u = "http://127.0.0.1:1234/start?a=1&b=$(touch x)"
	for _, tc := range []struct {
		goos string
		want []string
	}{
		{"darwin", []string{"open", u}},
		{"linux", []string{"xdg-open", u}},
		{"freebsd", []string{"xdg-open", u}},
		{"windows", []string{"rundll32", "url.dll,FileProtocolHandler", u}},
	} {
		var got []string
		open := NewOpener(tc.goos, func(name string, args ...string) error {
			got = append([]string{name}, args...)
			return nil
		})
		if err := open(u); err != nil {
			t.Fatalf("%s: %v", tc.goos, err)
		}
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: started %q, want %q", tc.goos, got, tc.want)
		}
	}
}

func TestNewOpenerReturnsTheStartError(t *testing.T) {
	boom := errors.New("boom")
	open := NewOpener("linux", func(string, ...string) error { return boom })
	if err := open("https://example.test/"); !errors.Is(err, boom) {
		t.Fatalf("err = %v, want boom", err)
	}
}

func TestNewOpenerRefusesNonHTTPURLs(t *testing.T) {
	open := NewOpener("darwin", func(string, ...string) error {
		t.Fatal("start must not run")
		return nil
	})
	for _, u := range []string{"--help", "file:///etc/passwd", "javascript:alert(1)", ""} {
		if err := open(u); err == nil {
			t.Errorf("%q: want error", u)
		}
	}
}
