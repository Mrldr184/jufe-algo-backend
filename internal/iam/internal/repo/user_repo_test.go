package repo

// Admin user-list keyword escaping (08 §2.19, t20).
//
// Regression: keyword "%" must not become a LIKE wildcard. The SELECT is read-only
// and ADMIN-only, but keeping the pattern literal here (same rule as the ORG roster
// and TEAM list queries) stops the old unescaped form from being copied into a
// future write path.

import "testing"

// TestEscapeLikeKeepsKeywordLiteral pins the escaping table.
func TestEscapeLikeKeepsKeywordLiteral(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"empty stays empty", "", ""},
		{"plain text untouched", "zhangsan", "zhangsan"},
		{"percent is literal", "%", `\%`},
		{"underscore is literal", "2202_1", `2202\_1`},
		{"backslash is escaped first", `\`, `\\`},
		{"mixed", `a%b_c\d`, `a\%b\_c\\d`},
	}
	for _, tc := range cases {
		if got := escapeLike(tc.in); got != tc.want {
			t.Errorf("%s: escapeLike(%q) = %q, want %q", tc.name, tc.in, got, tc.want)
		}
	}
}
