package commits

import (
	"reflect"
	"testing"
)

func TestParse(t *testing.T) {
	tests := []struct {
		name          string
		subject, body string
		want          Message
	}{
		{
			name:    "type scope and bang",
			subject: "feat(api)!: x",
			want:    Message{Type: "feat", Scope: "api", Breaking: true, Description: "x", Conventional: true, Subject: "feat(api)!: x"},
		},
		{
			name:    "plain fix",
			subject: "fix: y",
			want:    Message{Type: "fix", Description: "y", Conventional: true, Subject: "fix: y"},
		},
		{
			name:    "breaking change footer",
			subject: "fix: y",
			body:    "details\n\nBREAKING CHANGE: z",
			want: Message{Type: "fix", Breaking: true, Description: "y", Conventional: true, Subject: "fix: y",
				Footers: []Footer{{"BREAKING CHANGE", "z"}}},
		},
		{
			name:    "breaking-change footer",
			subject: "fix: y",
			body:    "BREAKING-CHANGE: z",
			want: Message{Type: "fix", Breaking: true, Description: "y", Conventional: true, Subject: "fix: y",
				Footers: []Footer{{"BREAKING-CHANGE", "z"}}},
		},
		{
			name:    "upper-case type is lowered",
			subject: "FEAT: x",
			want:    Message{Type: "feat", Description: "x", Conventional: true, Subject: "FEAT: x"},
		},
		{
			name:    "merge commit",
			subject: "Merge branch 'x'",
			want:    Message{Subject: "Merge branch 'x'"},
		},
		{
			name:    "free text",
			subject: "update stuff",
			want:    Message{Subject: "update stuff"},
		},
		{
			name:    "empty description",
			subject: "feat:  ",
			want:    Message{Subject: "feat:"},
		},
		{
			name:    "squash bullets do not alter the type",
			subject: "fix: y (#1)",
			body:    "* feat: a\n* feat!: b\n* chore: c",
			want:    Message{Type: "fix", Description: "y (#1)", Conventional: true, Subject: "fix: y (#1)"},
		},
		{
			name:    "squash bullets then trailer paragraph",
			subject: "fix: y (#1)",
			body:    "* feat!: a\n\nCo-authored-by: A <a@b.c>",
			want: Message{Type: "fix", Description: "y (#1)", Conventional: true, Subject: "fix: y (#1)",
				Footers: []Footer{{"Co-authored-by", "A <a@b.c>"}}},
		},
		{
			name:    "multi-line footer value and issue reference",
			subject: "feat: x",
			body:    "body text\r\n\r\nRefs #12\r\nBREAKING CHANGE: first\r\ncontinues here  \r\nAcked-by: B",
			want: Message{Type: "feat", Breaking: true, Description: "x", Conventional: true, Subject: "feat: x",
				Footers: []Footer{{"Refs", "12"}, {"BREAKING CHANGE", "first\ncontinues here"}, {"Acked-by", "B"}}},
		},
		{
			name:    "prose last paragraph has no footers",
			subject: "feat: x",
			body:    "just prose\nRefs #1",
			want:    Message{Type: "feat", Description: "x", Conventional: true, Subject: "feat: x"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Parse(tt.subject, tt.body)
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("Parse(%q, %q)\n got %+v\nwant %+v", tt.subject, tt.body, got, tt.want)
			}
		})
	}
}

func FuzzParse(f *testing.F) {
	for _, s := range [][2]string{
		{"feat(api)!: x", ""},
		{"fix: y", "BREAKING CHANGE: z"},
		{"FEAT: x", "Refs #12\ncontinued"},
		{"Merge branch 'x'", ""},
		{"fix: y (#1)", "* feat: a\n\nCo-authored-by: A"},
	} {
		f.Add(s[0], s[1])
	}
	f.Fuzz(func(t *testing.T, subject, body string) {
		m := Parse(subject, body)
		if !m.Conventional && (m.Type != "" || m.Breaking || m.Footers != nil) {
			t.Errorf("non-conventional message carries data: %+v", m)
		}
	})
}
