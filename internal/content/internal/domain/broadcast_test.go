package domain

import (
	"strings"
	"testing"
)

// TestValidateBroadcastTitle pins the 1..200 character title rule.
func TestValidateBroadcastTitle(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		want    string
		wantErr bool
	}{
		{name: "empty", raw: "", wantErr: true},
		{name: "blank", raw: " \n ", wantErr: true},
		{name: "trimmed", raw: " 通知 ", want: "通知"},
		{name: "max 200", raw: strings.Repeat("字", 200), want: strings.Repeat("字", 200)},
		{name: "too long 201", raw: strings.Repeat("字", 201), wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ValidateBroadcastTitle(tc.raw)
			if tc.wantErr {
				requireCode(t, err, CodeInvalidArgument)
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("title = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestValidateBroadcastBody pins the 1..20000 character Markdown body rule.
func TestValidateBroadcastBody(t *testing.T) {
	max := strings.Repeat("x", 20000)
	if got, err := ValidateBroadcastBody("  " + max + "  "); err != nil || got != max {
		t.Fatalf("max body = (%d,%v), want trimmed 20000", len(got), err)
	}
	if _, err := ValidateBroadcastBody(""); err == nil {
		t.Fatal("empty body must be rejected")
	} else {
		requireCode(t, err, CodeInvalidArgument)
	}
	if _, err := ValidateBroadcastBody(max + "x"); err == nil {
		t.Fatal("20001 characters must be rejected")
	}
}
