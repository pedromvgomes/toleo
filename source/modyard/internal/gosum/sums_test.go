package gosum

import (
	"testing"

	"golang.org/x/mod/module"
)

const modB = "example.com/repo.git/libs/b"

func entry(mod, version string) Entry {
	return Entry{Module: mod, Version: version, ZipHash: "h1:zip-" + version + "=", ModHash: "h1:mod-" + version + "="}
}

func TestUpdateSumsAddsBothLinesOfAPlannedVersion(t *testing.T) {
	got := string(UpdateSums(nil, []Entry{entry(modA, "v1.2.0")}))
	want := modA + " v1.2.0 h1:zip-v1.2.0=\n" +
		modA + " v1.2.0/go.mod h1:mod-v1.2.0=\n"
	if got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
}

func TestUpdateSumsOnEmptyInputWithoutEntriesIsEmpty(t *testing.T) {
	if got := UpdateSums([]byte{}, nil); len(got) != 0 {
		t.Fatalf("got %q, want empty", got)
	}
}

func TestUpdateSumsIsIdempotent(t *testing.T) {
	in := []byte("example.com/x v1.0.0 h1:x=\nexample.com/x v1.0.0/go.mod h1:xm=\n")
	entries := []Entry{entry(modA, "v1.2.0"), entry(modB, "v0.3.0")}
	once := UpdateSums(in, entries)
	twice := UpdateSums(once, entries)
	if string(once) != string(twice) {
		t.Fatalf("second application changed the file:\n%s\nthen\n%s", once, twice)
	}
}

func TestUpdateSumsReplacesADifferingHashInPlace(t *testing.T) {
	in := modA + " v1.2.0 h1:stale=\n" +
		"example.com/unrelated v0.1.0 h1:u=\n" +
		modA + " v1.2.0/go.mod h1:stalemod=\n"
	got := string(UpdateSums([]byte(in), []Entry{entry(modA, "v1.2.0")}))
	want := modA + " v1.2.0 h1:zip-v1.2.0=\n" +
		"example.com/unrelated v0.1.0 h1:u=\n" +
		modA + " v1.2.0/go.mod h1:mod-v1.2.0=\n"
	if got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
}

func TestUpdateSumsInsertsInCanonicalOrder(t *testing.T) {
	in := "example.com/aaa v1.0.0 h1:aaa=\n" +
		modA + " v0.9.0 h1:zip-v0.9.0=\n" +
		modA + " v0.9.0/go.mod h1:mod-v0.9.0=\n" +
		modA + " v0.11.0/go.mod h1:mod-v0.11.0=\n" +
		"example.com/zzz v1.0.0 h1:zzz=\n"
	entries := []Entry{entry(modB, "v0.2.0"), entry(modA, "v0.10.0"), entry(modA, "v0.11.0")}
	got := string(UpdateSums([]byte(in), entries))
	want := "example.com/aaa v1.0.0 h1:aaa=\n" +
		modA + " v0.9.0 h1:zip-v0.9.0=\n" +
		modA + " v0.9.0/go.mod h1:mod-v0.9.0=\n" +
		modA + " v0.10.0 h1:zip-v0.10.0=\n" +
		modA + " v0.10.0/go.mod h1:mod-v0.10.0=\n" +
		modA + " v0.11.0 h1:zip-v0.11.0=\n" +
		modA + " v0.11.0/go.mod h1:mod-v0.11.0=\n" +
		modB + " v0.2.0 h1:zip-v0.2.0=\n" +
		modB + " v0.2.0/go.mod h1:mod-v0.2.0=\n" +
		"example.com/zzz v1.0.0 h1:zzz=\n"
	if got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
}

func TestUpdateSumsPreservesUnrelatedAndMalformedLines(t *testing.T) {
	in := "example.com/aaa v1.0.0   h1:spaced=\n" +
		"not a go.sum line at all\n" +
		"\n" +
		"example.com/zzz v1.0.0 h1:zzz="
	got := string(UpdateSums([]byte(in), []Entry{entry(modA, "v1.0.0")}))
	want := "example.com/aaa v1.0.0   h1:spaced=\n" +
		"not a go.sum line at all\n" +
		"\n" +
		modA + " v1.0.0 h1:zip-v1.0.0=\n" +
		modA + " v1.0.0/go.mod h1:mod-v1.0.0=\n" +
		"example.com/zzz v1.0.0 h1:zzz="
	if got != want {
		t.Fatalf("got\n%q\nwant\n%q", got, want)
	}
}

func TestPruneSumsDropsUnrequiredWorkspaceVersions(t *testing.T) {
	in := modA + " v0.9.0 h1:a9=\n" +
		modA + " v0.9.0/go.mod h1:a9m=\n" +
		modA + " v0.10.0 h1:a10=\n" +
		modA + " v0.10.0/go.mod h1:a10m=\n" +
		modB + " v0.1.0/go.mod h1:b1m=\n" +
		"example.com/other v0.1.0 h1:o1=\n" +
		"example.com/other v0.1.0/go.mod h1:o1m=\n" +
		"malformed line\n"
	got := string(PruneSums([]byte(in), []string{modA, modB}, []module.Version{{Path: modA, Version: "v0.10.0"}}))
	want := modA + " v0.10.0 h1:a10=\n" +
		modA + " v0.10.0/go.mod h1:a10m=\n" +
		"example.com/other v0.1.0 h1:o1=\n" +
		"example.com/other v0.1.0/go.mod h1:o1m=\n" +
		"malformed line\n"
	if got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
}

func TestPruneSumsKeepsAStillRequiredOldVersion(t *testing.T) {
	in := modA + " v0.9.0 h1:a9=\n" +
		modA + " v0.9.0/go.mod h1:a9m=\n" +
		modA + " v0.10.0 h1:a10=\n" +
		modA + " v0.10.0/go.mod h1:a10m=\n"
	required := []module.Version{{Path: modA, Version: "v0.9.0"}, {Path: modA, Version: "v0.10.0"}}
	if got := string(PruneSums([]byte(in), []string{modA}, required)); got != in {
		t.Fatalf("got\n%s\nwant unchanged\n%s", got, in)
	}
}

func TestPruneSumsNeverTouchesNonWorkspaceModules(t *testing.T) {
	in := "example.com/other v0.1.0 h1:o1=\nexample.com/other v0.1.0/go.mod h1:o1m="
	if got := string(PruneSums([]byte(in), []string{modA}, nil)); got != in {
		t.Fatalf("got %q, want unchanged %q", got, in)
	}
}

func TestPruneSumsRemovingEveryLineLeavesAnEmptyFile(t *testing.T) {
	in := modA + " v0.9.0 h1:a9=\n" + modA + " v0.9.0/go.mod h1:a9m=\n"
	if got := PruneSums([]byte(in), []string{modA}, nil); len(got) != 0 {
		t.Fatalf("got %q, want empty", got)
	}
	if got := PruneSums(nil, []string{modA}, nil); len(got) != 0 {
		t.Fatalf("got %q, want empty", got)
	}
}

func TestSumLessOrdersByPathThenSemverThenGoModSuffix(t *testing.T) {
	ordered := []module.Version{
		{Path: "example.com/a", Version: "v0.9.0"},
		{Path: "example.com/a", Version: "v0.9.0/go.mod"},
		{Path: "example.com/a", Version: "v0.10.0"},
		{Path: "example.com/a", Version: "v0.10.0/go.mod"},
		{Path: "example.com/b", Version: "v0.1.0"},
	}
	for i := range ordered {
		for j := range ordered {
			if got, want := sumLess(ordered[i], ordered[j]), i < j; got != want {
				t.Errorf("sumLess(%v, %v) = %v, want %v", ordered[i], ordered[j], got, want)
			}
		}
	}
}
