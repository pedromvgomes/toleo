package github

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestRepoString(t *testing.T) {
	if got := (Repo{Owner: "o", Name: "r"}).String(); got != "o/r" {
		t.Fatalf("got %q", got)
	}
}

func TestParseRemoteURL(t *testing.T) {
	for _, raw := range []string{
		"https://github.com/o/r.git",
		"https://github.com/o/r",
		"https://github.com/o/r/",
		"git@github.com:o/r.git",
		"git@github.com:o/r",
		"ssh://git@github.com/o/r.git",
		"ssh://git@github.com/o/r",
		"ssh://git@github.com/o/r/",
		"  https://github.com/o/r.git\n",
	} {
		got, err := ParseRemoteURL(raw)
		if err != nil || got != (Repo{Owner: "o", Name: "r"}) {
			t.Errorf("%q: got %v, %v", raw, got, err)
		}
	}
}

func TestParseRemoteURLRejects(t *testing.T) {
	for _, raw := range []string{
		"", "nonsense", "/local/path", "github.com/o/r", "https://github.com/o",
		"https://github.com/", "https://", "git@github.com:o", "git@github.com:",
		"https://github.com/o/r/extra/", "://bad", "ssh://git@github.com/../r",
	} {
		if _, err := ParseRemoteURL(raw); err == nil {
			t.Errorf("%q: want error", raw)
		}
	}
}

func TestRemoteURLErrorsOmitCredentials(t *testing.T) {
	const secret = "s3cr3t-token"
	for _, raw := range []string{
		"https://x-access-token:" + secret + "@github.com/o/r/extra",
		"https://x-access-token:" + secret + "@github.com/o",
		"https://x-access-token:" + secret + "@/o/r",
		"https://x-access-token:" + secret + "@github.com:bad port/o/r",
		"ssh://git:" + secret + "@github.com/../r",
		secret + "@github.com/o/r",
		"git:" + secret + "@github.com",
		"x:" + secret + "@host:o",
	} {
		_, err := ParseRemoteURL(raw)
		if err == nil {
			t.Errorf("%q: want error", raw)
			continue
		}
		if strings.Contains(err.Error(), secret) {
			t.Errorf("ParseRemoteURL error leaks the secret: %v", err)
		}
		_, err = ResolveRepo(env(nil), func() (string, error) { return raw, nil })
		if err == nil || strings.Contains(err.Error(), secret) {
			t.Errorf("ResolveRepo error = %v", err)
		}
	}
	_, err := ResolveRepo(env(map[string]string{"GITHUB_REPOSITORY": secret}), nil)
	if err == nil || strings.Contains(err.Error(), secret) {
		t.Errorf("GITHUB_REPOSITORY error = %v", err)
	}
}

func TestResolveRepoPrefersEnv(t *testing.T) {
	called := false
	got, err := ResolveRepo(env(map[string]string{"GITHUB_REPOSITORY": "a/b"}), func() (string, error) {
		called = true
		return "https://github.com/x/y", nil
	})
	if err != nil || got != (Repo{Owner: "a", Name: "b"}) || called {
		t.Fatalf("got %v, %v, called=%v", got, err, called)
	}
}

func TestResolveRepoRejectsBadEnv(t *testing.T) {
	for _, v := range []string{"nope", "a/", "/b", "a/b/c"} {
		if _, err := ResolveRepo(env(map[string]string{"GITHUB_REPOSITORY": v}), nil); err == nil {
			t.Errorf("%q: want error", v)
		}
	}
}

func TestResolveRepoFromRemote(t *testing.T) {
	got, err := ResolveRepo(env(nil), func() (string, error) { return "git@github.com:o/r.git", nil })
	if err != nil || got != (Repo{Owner: "o", Name: "r"}) {
		t.Fatalf("got %v, %v", got, err)
	}
}

func TestResolveRepoRemoteErrors(t *testing.T) {
	boom := errors.New("boom")
	if _, err := ResolveRepo(env(nil), func() (string, error) { return "", boom }); !errors.Is(err, boom) {
		t.Fatalf("got %v", err)
	}
	if _, err := ResolveRepo(env(nil), func() (string, error) { return "junk", nil }); err == nil {
		t.Fatal("want error")
	}
}

func noSeam(t *testing.T) func() (string, error) {
	return func() (string, error) {
		t.Helper()
		t.Fatal("seam called")
		return "", nil
	}
}

func TestResolveTokenPrecedence(t *testing.T) {
	got, err := ResolveToken(env(map[string]string{"GH_TOKEN": " gh-secret\n", "GITHUB_TOKEN": "gt-secret"}), noSeam(t))
	if err != nil || got != "gh-secret" {
		t.Fatalf("got %q, %v", got, err)
	}
	got, err = ResolveToken(env(map[string]string{"GITHUB_TOKEN": "gt-secret"}), noSeam(t))
	if err != nil || got != "gt-secret" {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestResolveTokenFromSeam(t *testing.T) {
	got, err := ResolveToken(env(map[string]string{"GH_TOKEN": "  "}), func() (string, error) { return " seam-secret\n", nil })
	if err != nil || got != "seam-secret" {
		t.Fatalf("got %q, %v", got, err)
	}
}

func TestResolveTokenNone(t *testing.T) {
	tok, err := ResolveToken(env(nil), func() (string, error) { return "  \n", nil })
	if !errors.Is(err, ErrNoToken) || tok != "" {
		t.Fatalf("got %q, %v", tok, err)
	}
	boom := errors.New("gh missing")
	tok, err = ResolveToken(env(nil), func() (string, error) { return "", boom })
	if !errors.Is(err, ErrNoToken) || !strings.Contains(err.Error(), "gh missing") || tok != "" {
		t.Fatalf("got %q, %v", tok, err)
	}
}

func TestResolveTokenErrorsNeverHoldToken(t *testing.T) {
	const secret = "ghp_supersecret"
	_, err := ResolveToken(env(map[string]string{"GH_TOKEN": "  "}), func() (string, error) { return "", errors.New("failed") })
	if err == nil || strings.Contains(err.Error(), secret) {
		t.Fatalf("got %v", err)
	}
	_, err = ResolveToken(env(nil), func() (string, error) { return " ", nil })
	if err == nil || strings.Contains(err.Error(), secret) {
		t.Fatalf("got %v", err)
	}
}

func TestGhAuthTokenRunner(t *testing.T) {
	var gotArgs []string
	tok, err := ghAuthToken(func(args ...string) ([]byte, error) {
		gotArgs = args
		return []byte("tok\n"), nil
	})
	if err != nil || tok != "tok" || strings.Join(gotArgs, " ") != "auth token" {
		t.Fatalf("got %q, %v, %v", tok, err, gotArgs)
	}
	tok, err = ghAuthToken(func(...string) ([]byte, error) { return nil, errors.New("no") })
	if err == nil || tok != "" {
		t.Fatalf("got %q, %v", tok, err)
	}
	tok, err = ghAuthToken(func(...string) ([]byte, error) { return []byte("\n"), nil })
	if err != nil || tok != "" {
		t.Fatalf("got %q, %v", tok, err)
	}
}

// fakeGh puts a gh script on PATH that runs body.
func fakeGh(t *testing.T, body string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte("#!/bin/sh\n"+body+"\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
}

func TestGhAuthTokenExecutes(t *testing.T) {
	fakeGh(t, `[ "$1 $2" = "auth token" ] && echo fake-token`)
	tok, err := GhAuthToken()
	if err != nil || tok != "fake-token" {
		t.Fatalf("got %q, %v", tok, err)
	}
}

func TestGhAuthTokenFailureCarriesStderr(t *testing.T) {
	fakeGh(t, `echo "not logged in" >&2; exit 1`)
	_, err := GhAuthToken()
	if err == nil || !strings.Contains(err.Error(), "not logged in") {
		t.Fatalf("got %v", err)
	}
}

func TestGhAuthTokenFailureWithoutStderr(t *testing.T) {
	fakeGh(t, `exit 1`)
	if _, err := GhAuthToken(); err == nil {
		t.Fatal("want error")
	}
}
