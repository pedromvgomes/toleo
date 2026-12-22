package gosum

import (
	"testing"

	"golang.org/x/mod/module"
)

const modB = "example.com/repo.git/libs/b"

func entry(mod, version string) Entry {
	return Entry{Module: mod, Version: version, ZipHash: "h1:zip-" + version + "=", ModHash: "h1:mod-" + version + "="}
}

func hashes(entries ...Entry) map[module.Version]string {
	out := map[module.Version]string{}
	for _, e := range entries {
		e.AddTo(out)
	}
	return out
}

func TestRewriteSumsReplacesTheHashesOfTheLinesThatAreThere(t *testing.T) {
	in := modA + " v1.2.0 h1:stale=\n" +
		"example.com/unrelated v0.1.0   h1:spaced=\n" +
		"not a go.sum line at all\n" +
		modA + " v1.1.0 h1:old=\n" +
		modA + " v1.2.0/go.mod h1:stalemod=\n" +
		modB + " v0.3.0/go.mod h1:stalemod=\n"
	got := string(RewriteSums([]byte(in), hashes(entry(modA, "v1.2.0"), entry(modB, "v0.3.0"))))
	want := modA + " v1.2.0 h1:zip-v1.2.0=\n" +
		"example.com/unrelated v0.1.0   h1:spaced=\n" +
		"not a go.sum line at all\n" +
		modA + " v1.1.0 h1:old=\n" +
		modA + " v1.2.0/go.mod h1:mod-v1.2.0=\n" +
		modB + " v0.3.0/go.mod h1:mod-v0.3.0=\n"
	if got != want {
		t.Fatalf("got\n%q\nwant\n%q", got, want)
	}
}

func TestRewriteSumsInsertsNoLine(t *testing.T) {
	for _, in := range []string{"", "example.com/x v1.0.0 h1:x="} {
		if got := string(RewriteSums([]byte(in), hashes(entry(modA, "v1.2.0")))); got != in {
			t.Errorf("got %q, want %q", got, in)
		}
	}
}
