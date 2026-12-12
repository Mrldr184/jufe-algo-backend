package repo

// Keyword escaping for the roster scope query (08 §2.4, t19).
//
// Regression: keyword "%" must not turn into a LIKE wildcard — postRosterClear is
// destructive (DELETE_ROWS deletes the matched rows), so a wildcard there could
// wipe a whole roster file.

import "testing"

// TestEscapeLikeMakesMetacharactersLiteral pins the escaping table.
func TestEscapeLikeMakesMetacharactersLiteral(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"empty stays empty", "", ""},
		{"plain text untouched", "软件工程", "软件工程"},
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
