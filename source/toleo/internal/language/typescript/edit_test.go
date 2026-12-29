package typescript

import (
	"strings"
	"testing"
)

func TestSkipSpaceStopsAtTheEndOfTheData(t *testing.T) {
	if got := skipSpace([]byte("a \n\t\r"), 1); got != 5 {
		t.Errorf("skipSpace = %d, want 5", got)
	}
}

func TestSkipValueEndsABareLiteralAtTheEndOfTheData(t *testing.T) {
	tests := map[string]int{"true": 4, "12,": 2, "null}": 4, "false ": 5, `"a\"b"`: 6, `{"a":"}"}`: 9, `[[1],{}]`: 8}
	for in, want := range tests {
		if got := skipValue([]byte(in), 0); got != want {
			t.Errorf("skipValue(%q) = %d, want %d", in, got, want)
		}
	}
}

func TestStringValueOfAnythingButAStringIsEmpty(t *testing.T) {
	data := []byte(`{"a":7,"b":"x"}`)
	top, err := parse(data)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := lookup(top, "a")
	if got, ok := stringValue(data, a.val); got != "" || ok {
		t.Errorf("stringValue of a number = %q, %v, want an empty string and false", got, ok)
	}
	b, _ := lookup(top, "b")
	if got, ok := stringValue(data, b.val); got != "x" || !ok {
		t.Errorf("stringValue = %q, %v", got, ok)
	}
}

func TestApplyEditsInAnyOrderOfTheSpans(t *testing.T) {
	data := []byte("aaaa bb cccc")
	first := edit{at: span{0, 4}, text: "A"}
	second := edit{at: span{5, 7}, text: "BBBBBB"}
	third := edit{at: span{8, 12}, text: ""}
	for _, edits := range [][]edit{{first, second, third}, {third, second, first}, {second, third, first}} {
		if got := string(apply(data, edits)); got != "A BBBBBB " {
			t.Errorf("apply = %q, want %q", got, "A BBBBBB ")
		}
	}
}

func TestManifestStrOfAMissingKeyIsEmpty(t *testing.T) {
	m, err := parseManifest([]byte(`{"name":"x"}`))
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := m.str("version"); got != "" || ok {
		t.Errorf("str = %q, %v, want an empty string and false", got, ok)
	}
}

func TestGetAndEntriesOfAMappingEndWithItsLastEntry(t *testing.T) {
	d, err := parseYAML([]byte("a: 1\nb: 2\n"))
	if err != nil {
		t.Fatal(err)
	}
	if n := get(d.top, "b"); n == nil || n.Value != "2" {
		t.Errorf("get b = %v", n)
	}
	if n := get(d.top, "c"); n != nil {
		t.Errorf("get c = %v, want nothing", n)
	}
	keys, vals := entries(d.top)
	if len(keys) != 2 || len(vals) != 2 {
		t.Errorf("entries = %d keys, %d values", len(keys), len(vals))
	}
}

func TestParseYAMLReadsTheLastDocumentAndNoneOfAnEmptyFile(t *testing.T) {
	for data, want := range map[string]string{
		"a: 1\n":                   "1",
		"---\na: 1\n":              "1",
		"---\na: 1\n\n---\na: 2\n": "2",
		"---\na: 1\n---\na: '2'\n": "2",
	} {
		d, err := parseYAML([]byte(data))
		if err != nil {
			t.Fatal(err)
		}
		n := get(d.top, "a")
		if n == nil || n.Value != want {
			t.Errorf("parseYAML(%q) a = %+v, want %s", data, n, want)
			continue
		}
		if at := d.inner(n); data[at.start:at.end] != want || at.start != strings.LastIndex(data, want) {
			t.Errorf("inner(%q) = %+v, want the last %s", data, at, want)
		}
	}
	for _, data := range []string{"", "\n", "# only a comment\n", "---\n", "a: 1\n---\n"} {
		if d, err := parseYAML([]byte(data)); err != nil || get(d.top, "a") != nil {
			t.Errorf("parseYAML(%q) = %+v, %v, want no entries", data, d, err)
		}
	}
}
