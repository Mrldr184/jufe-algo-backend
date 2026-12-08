package domain

import (
	"testing"

	"jufe-algo/internal/platform/problem"
)

// TestValidateLoginInput pins the uniform-failure rule: bad shape must not reveal
// which field was wrong (08 §2.1 #5 防用户枚举).
func TestValidateLoginInput(t *testing.T) {
	cases := []struct {
		name     string
		username string
		password string
		wantErr  bool
	}{
		{"valid", "s20230001", "correct-horse-battery", false},
		{"empty username", "  ", "correct-horse-battery", true},
		{"short password", "s20230001", "short", true},
		{"long password", "s20230001", repeat("a", MaxPasswordLen+1), true},
		{"min length ok", "s20230001", repeat("a", MinPasswordLen), false},
		{"max length ok", "s20230001", repeat("a", MaxPasswordLen), false},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			err := ValidateLoginInput(testCase.username, testCase.password)
			if testCase.wantErr {
				if err == nil {
					t.Fatal("expected error")
				}
				if code := problem.AsError(err).Code; code != problem.Unauthenticated {
					t.Fatalf("code = %s, want UNAUTHENTICATED (must not leak which field is wrong)", code)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

// TestCheckLoginState pins that every non-ACTIVE status is rejected identically.
func TestCheckLoginState(t *testing.T) {
	cases := []struct {
		name    string
		status  string
		wantErr bool
	}{
		{"active", StatusActive, false},
		{"disabled", StatusDisabled, true},
		{"left", StatusLeft, true},
		{"graduated", StatusGraduated, true},
		{"unknown", "WHATEVER", true},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			err := CheckLoginState(testCase.status)
			if testCase.wantErr != (err != nil) {
				t.Fatalf("status=%s err=%v wantErr=%v", testCase.status, err, testCase.wantErr)
			}
			if err != nil && err != ErrInvalidCredentials {
				t.Fatalf("every failure must be the single credentials error, got %v", err)
			}
		})
	}
}

// TestValidatePasswordPolicy is for creation paths (not login).
func TestValidatePasswordPolicy(t *testing.T) {
	if err := ValidatePasswordPolicy(repeat("a", MinPasswordLen)); err != nil {
		t.Fatalf("min length rejected: %v", err)
	}
	if err := ValidatePasswordPolicy("short"); err == nil {
		t.Fatal("short password accepted")
	}
	if err := ValidatePasswordPolicy(repeat("a", MaxPasswordLen+1)); err == nil {
		t.Fatal("over-long password accepted")
	}
}

// TestNormalizeUsername trims only; folding happens in SQL (lower(username)).
func TestNormalizeUsername(t *testing.T) {
	if got := NormalizeUsername("  AbC "); got != "AbC" {
		t.Fatalf("got %q", got)
	}
}

func repeat(s string, n int) string {
	out := make([]byte, 0, len(s)*n)
	for i := 0; i < n; i++ {
		out = append(out, s...)
	}
	return string(out)
}
