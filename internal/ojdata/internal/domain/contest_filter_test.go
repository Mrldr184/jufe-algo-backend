package domain

import (
	"strings"
	"testing"
	"time"
)

func TestNormalizeContestScope(t *testing.T) {
	cases := map[string]string{"": ContestScopeMine, "mine": ContestScopeMine, " ALL ": ContestScopeAll, "all": ContestScopeAll}
	for raw, want := range cases {
		got, err := NormalizeContestScope(raw)
		if err != nil || got != want {
			t.Errorf("NormalizeContestScope(%q) = %q, %v; want %q", raw, got, err, want)
		}
	}
	if _, err := NormalizeContestScope("OTHER"); err == nil {
		t.Fatal("NormalizeContestScope(OTHER) must be rejected")
	}
}

func TestValidateContestSearch(t *testing.T) {
	if err := ValidateContestSearch(strings.Repeat("题", MaxContestSearchLen)); err != nil {
		t.Fatalf("100 runes must be accepted: %v", err)
	}
	if err := ValidateContestSearch(strings.Repeat("题", MaxContestSearchLen+1)); err == nil {
		t.Fatal("101 runes must be rejected")
	}
}

func TestContestNamePatternEscapesLikeWildcards(t *testing.T) {
	cases := map[string]string{
		"":             "",
		"   ":          "",
		" Codeforces ": "%Codeforces%",
		"100%":         `%100\%%`,
		"a_b":          `%a\_b%`,
		`c:\dir\x`:     `%c:\\dir\\x%`,
		"%_\\":         `%\%\_\\%`,
	}
	for input, want := range cases {
		if got := ContestNamePattern(input); got != want {
			t.Errorf("ContestNamePattern(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestValidateContestRange(t *testing.T) {
	from := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	to := time.Date(2026, 12, 2, 0, 0, 0, 0, time.UTC)
	if err := ValidateContestRange(nil, nil); err != nil {
		t.Fatalf("empty range: %v", err)
	}
	if err := ValidateContestRange(&from, nil); err != nil {
		t.Fatalf("from only: %v", err)
	}
	if err := ValidateContestRange(&from, &to); err != nil {
		t.Fatalf("from<to: %v", err)
	}
	if err := ValidateContestRange(&from, &from); err != nil {
		t.Fatalf("from==to (inclusive) must be accepted: %v", err)
	}
	if err := ValidateContestRange(&to, &from); err == nil {
		t.Fatal("to before from must be rejected")
	}
}
