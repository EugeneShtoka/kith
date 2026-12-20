package domain

import "testing"

func TestMatchQuery(t *testing.T) {
	t.Parallel()

	tests := []struct {
		in   string
		want string
	}{
		// A single word narrows as you type.
		{"deploy", `"deploy"*`},
		// Several words are ANDed; only the last is still being typed.
		{"code review", `"code" "review"*`},
		{"  code   review  ", `"code" "review"*`},
		// A closed phrase stays whole and is not prefix-matched.
		{`"code review"`, `"code review"`},
		{`"code review" later`, `"code review" "later"*`},
		{`deploy "on friday"`, `"deploy" "on friday"`},
		// An unterminated phrase is mid-typing, so it still searches.
		{`"code rev`, `"code rev"*`},
		// Punctuation is quoted, never interpreted.
		{"what?", `"what?"*`},
		{"-x", `"-x"*`},
		{"foo(", `"foo("*`},
		{"a*", `"a*"*`},
		{"NEAR", `"NEAR"*`},
		{"AND OR NOT", `"AND" "OR" "NOT"*`},
		// An embedded quote is doubled, which is FTS5's own escape.
		{`say "hi`, `"say" "hi"*`},
		{`a"b`, `"a" "b"*`}, // a quote delimits a phrase wherever it appears
		// Nothing searchable.
		{"", ""},
		{"   ", ""},
		{`""`, ""},
		{`" "`, `" "`},
	}
	for _, tc := range tests {
		if got := MatchQuery(tc.in); got != tc.want {
			t.Errorf("MatchQuery(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}
