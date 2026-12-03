package notes

import (
	"testing"

	"github.com/toleomoja/toleomoja/internal/commits"
)

func TestGenerateRender(t *testing.T) {
	p := func(subject, body string) commits.Message { return commits.Parse(subject, body) }
	tests := []struct {
		name string
		msgs []commits.Message
		shas []string
		want string
	}{
		{
			name: "no entries",
			want: "## 1.0.0 - 2026-01-02\n",
		},
		{
			name: "every group in order",
			msgs: []commits.Message{
				p("chore: tidy", ""),
				p("fix: repair", ""),
				p("feat: add one", ""),
				p("feat(api)!: drop old", ""),
				p("feat: add two", ""),
				p("Merge branch x", ""),
			},
			shas: []string{"1111111aaa", "2222222bbb", "3333333ccc", "4444444ddd", "5555555eee", "6666666fff"},
			want: "## 1.0.0 - 2026-01-02\n" +
				"\n### Breaking changes\n\n- **api:** drop old (4444444)\n" +
				"\n### Features\n\n- add one (3333333)\n- add two (5555555)\n" +
				"\n### Fixes\n\n- repair (2222222)\n" +
				"\n### Other changes\n\n- tidy (1111111)\n- Merge branch x (6666666)\n",
		},
		{
			name: "breaking footer lands only in breaking changes",
			msgs: []commits.Message{p("fix: change", "BREAKING CHANGE: gone")},
			shas: []string{"abc1234def"},
			want: "## 1.0.0 - 2026-01-02\n\n### Breaking changes\n\n- change (abc1234)\n",
		},
		{
			name: "scope prefix and short sha kept as is",
			msgs: []commits.Message{p("fix(cli): x", ""), p("docs: y", "")},
			shas: []string{"abc", "1234567"},
			want: "## 1.0.0 - 2026-01-02\n" +
				"\n### Fixes\n\n- **cli:** x (abc)\n" +
				"\n### Other changes\n\n- y (1234567)\n",
		},
		{
			name: "extra messages and shas are ignored",
			msgs: []commits.Message{p("feat: a", ""), p("feat: b", "")},
			shas: []string{"1111111"},
			want: "## 1.0.0 - 2026-01-02\n\n### Features\n\n- a (1111111)\n",
		},
		{
			name: "extra shas are ignored",
			msgs: []commits.Message{p("feat: a", "")},
			shas: []string{"1111111", "2222222"},
			want: "## 1.0.0 - 2026-01-02\n\n### Features\n\n- a (1111111)\n",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Generate("1.0.0", "2026-01-02", tt.msgs, tt.shas).String()
			if got != tt.want {
				t.Errorf("got:\n%q\nwant:\n%q", got, tt.want)
			}
		})
	}
}

func TestGenerateFields(t *testing.T) {
	s := Generate("2.0.0", "2026-03-04", nil, nil)
	if s.Version != "2.0.0" || s.Date != "2026-03-04" {
		t.Errorf("got %+v", s)
	}
}
