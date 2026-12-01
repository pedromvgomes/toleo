package notes

import (
	"errors"
	"testing"
)

func section(version string) Section {
	return Section{Version: version, Date: "2026-05-06", Features: []string{"- new in " + version + " (1234567)"}}
}

func TestPrepend(t *testing.T) {
	const v2 = "## 2.0.0 - 2026-05-06\n\n### Features\n\n- new in 2.0.0 (1234567)\n"
	tests := []struct {
		name     string
		existing string
		want     string
	}{
		{
			name: "empty file",
			want: "# Changelog\n\n" + v2,
		},
		{
			name:     "blank file",
			existing: "\n  \n",
			want:     "# Changelog\n\n" + v2,
		},
		{
			name:     "title only",
			existing: "# Changelog\n",
			want:     "# Changelog\n\n" + v2,
		},
		{
			name:     "older sections stay below",
			existing: "# Changelog\n\n## 1.1.0 - 2026-02-03\n\n- b\n\n## 1.0.0 - 2026-01-02\n\n- a\n",
			want: "# Changelog\n\n" + v2 +
				"\n## 1.1.0 - 2026-02-03\n\n- b\n\n## 1.0.0 - 2026-01-02\n\n- a\n",
		},
		{
			name:     "extra blank lines collapse to one around the new section",
			existing: "# Changelog\n\n\n\n## 1.0.0 - 2026-01-02\n\n- a",
			want:     "# Changelog\n\n" + v2 + "\n## 1.0.0 - 2026-01-02\n\n- a\n",
		},
		{
			name:     "preamble stays above the new section",
			existing: "# Changelog\n\nAll notable changes.\n\n## 1.0.0 - 2026-01-02\n\n- a\n",
			want:     "# Changelog\n\nAll notable changes.\n\n" + v2 + "\n## 1.0.0 - 2026-01-02\n\n- a\n",
		},
		{
			name:     "sections without a title get one",
			existing: "\n## 1.0.0 - 2026-01-02\n\n- a\n",
			want:     "# Changelog\n\n" + v2 + "\n## 1.0.0 - 2026-01-02\n\n- a\n",
		},
		{
			name:     "text before an untitled first section stays above the new section",
			existing: "Some notes.\n\n## 1.0.0 - 2026-01-02\n\n- a\n",
			want:     "# Changelog\n\nSome notes.\n\n" + v2 + "\n## 1.0.0 - 2026-01-02\n\n- a\n",
		},
		{
			name:     "text without any section stays above the new section",
			existing: "Some notes.",
			want:     "# Changelog\n\nSome notes.\n\n" + v2,
		},
		{
			name: "same version replaced, neighbours untouched",
			existing: "# Changelog\n\n## 3.0.0 - 2026-07-08\n\n- c  \n\n\n" +
				"## 2.0.0 - 2026-04-04\n\n- stale\n\n\n" +
				"## 1.0.0 - 2026-01-02\n\n- a\n",
			want: "# Changelog\n\n## 3.0.0 - 2026-07-08\n\n- c  \n\n\n" + v2 +
				"\n## 1.0.0 - 2026-01-02\n\n- a\n",
		},
		{
			name:     "same version as the last section without a date",
			existing: "# Changelog\n\n## 3.0.0\n\n- c\n\n## 2.0.0\n\n- stale",
			want:     "# Changelog\n\n## 3.0.0\n\n- c\n\n" + v2,
		},
		{
			name:     "version prefix is a different version",
			existing: "# Changelog\n\n## 2.0.0-rc.1 - 2026-04-04\n\n- rc\n\n## 2.0.01\n\n- odd\n",
			want:     "# Changelog\n\n" + v2 + "\n## 2.0.0-rc.1 - 2026-04-04\n\n- rc\n\n## 2.0.01\n\n- odd\n",
		},
		{
			name: "heading inside a code fence is not a section",
			existing: "# Changelog\n\n## 1.0.0 - 2026-01-02\n\n```\n## 2.0.0 - old\n```\n\n" +
				"~~~\n## 2.0.0\n~~~\n",
			want: "# Changelog\n\n" + v2 + "\n## 1.0.0 - 2026-01-02\n\n```\n## 2.0.0 - old\n```\n\n" +
				"~~~\n## 2.0.0\n~~~\n",
		},
		{
			name: "longer fence holds shorter fences and headings",
			existing: "# Changelog\n\n## 1.0.0 - 2026-01-02\n\n````md\n```\n## 2.0.0 - old\n```\n" +
				"~~~~\n## 2.0.0\n````\n",
			want: "# Changelog\n\n" + v2 + "\n## 1.0.0 - 2026-01-02\n\n````md\n```\n## 2.0.0 - old\n```\n" +
				"~~~~\n## 2.0.0\n````\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := string(Prepend([]byte(tt.existing), section("2.0.0")))
			if got != tt.want {
				t.Errorf("got:\n%q\nwant:\n%q", got, tt.want)
			}
			again := string(Prepend([]byte(got), section("2.0.0")))
			if again != got {
				t.Errorf("second Prepend changed the result:\n%q\nfirst:\n%q", again, got)
			}
		})
	}
}

func TestPrependThenHandEditRoundTrips(t *testing.T) {
	log := Prepend(nil, section("1.0.0"))
	log = Prepend(log, section("1.1.0"))
	edited := "Hand-written intro,  with trailing spaces  \n\n### Highlights\n\n" +
		"- custom bullet\n\n\n```sh\n## not a heading\n```"
	text := string(log)
	b := parse(text)[0]
	text = text[:b.body] + "\n\n" + edited + "\n\n\n" + text[b.end:]

	got, err := Extract([]byte(text), "1.1.0")
	if err != nil {
		t.Fatal(err)
	}
	if got != edited {
		t.Errorf("got:\n%q\nwant:\n%q", got, edited)
	}
	older, err := Extract([]byte(text), "1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	if want := "### Features\n\n- new in 1.0.0 (1234567)"; older != want {
		t.Errorf("got %q, want %q", older, want)
	}
}

func TestExtract(t *testing.T) {
	log := []byte("# Changelog\n\n## 1.2.0-rc.1\n\n- rc\n\n## 1.2.01 - 2026-01-01\n\n- odd\n\n" +
		"## \n\n- untitled\n\n## 1.2.0 - 2026-01-02\n\n\n")
	tests := []struct {
		version string
		want    string
	}{
		{"1.2.0-rc.1", "- rc"},
		{"1.2.01", "- odd"},
		{"", "- untitled"},
		{"1.2.0", ""},
	}
	for _, tt := range tests {
		t.Run(tt.version, func(t *testing.T) {
			got, err := Extract(log, tt.version)
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestExtractIgnoresHeadingsInLongerFence(t *testing.T) {
	log := []byte("# Changelog\n\n## 1.0.0\n\n````md\n```\n## 9.9.9\n```\n````\n\n## 0.9.0\n\n- a\n")
	if _, err := Extract(log, "9.9.9"); !errors.As(err, new(NotFoundError)) {
		t.Fatalf("got %v, want a NotFoundError", err)
	}
	got, err := Extract(log, "1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	if want := "````md\n```\n## 9.9.9\n```\n````"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestExtractMissingVersion(t *testing.T) {
	got, err := Extract([]byte("# Changelog\n\n## 1.2.0-rc.1\n\n- rc\n"), "1.2.0")
	if got != "" {
		t.Errorf("got %q, want an empty string", got)
	}
	var nf NotFoundError
	if !errors.As(err, &nf) {
		t.Fatalf("got %v, want a NotFoundError", err)
	}
	if nf.Version != "1.2.0" {
		t.Errorf("Version = %q", nf.Version)
	}
	if want := "changelog has no section for version 1.2.0"; err.Error() != want {
		t.Errorf("Error() = %q, want %q", err.Error(), want)
	}
}

func TestFenceRun(t *testing.T) {
	tests := []struct {
		line string
		char byte
		n    int
	}{
		{"", 0, 0},
		{"text", 0, 0},
		{"# heading", 0, 0},
		{"`", '`', 1},
		{"```", '`', 3},
		{"~~~~ md", '~', 4},
		{"``~", '`', 2},
	}
	for _, tt := range tests {
		char, n := fenceRun(tt.line)
		if char != tt.char || n != tt.n {
			t.Errorf("fenceRun(%q) = (%q, %d), want (%q, %d)", tt.line, char, n, tt.char, tt.n)
		}
	}
}

func TestExtractUnterminatedFenceWithoutNewline(t *testing.T) {
	got, err := Extract([]byte("# Changelog\n\n## 1.0.0\n\n- a\n```"), "1.0.0")
	if err != nil {
		t.Fatal(err)
	}
	if want := "- a\n```"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}
