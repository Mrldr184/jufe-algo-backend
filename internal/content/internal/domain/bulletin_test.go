package domain

import (
	"strings"
	"testing"
)

// TestValidateBulletinTitle pins the 1..200 character rule after trimming.
func TestValidateBulletinTitle(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		want    string
		wantErr bool
	}{
		{name: "empty", raw: "", wantErr: true},
		{name: "blank", raw: "   \t\n ", wantErr: true},
		{name: "trimmed", raw: "  公告  ", want: "公告"},
		{name: "max 200", raw: strings.Repeat("字", 200), want: strings.Repeat("字", 200)},
		{name: "too long 201", raw: strings.Repeat("字", 201), wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ValidateBulletinTitle(tc.raw)
			if tc.wantErr {
				requireInvalidArgument(t, err)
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

// TestValidateBulletinContent pins the required 1..200000 character rule.
func TestValidateBulletinContent(t *testing.T) {
	max := strings.Repeat("x", 200000)
	tests := []struct {
		name    string
		raw     string
		want    string
		wantErr bool
	}{
		{name: "empty", raw: "", wantErr: true},
		{name: "blank", raw: " \r\n\t", wantErr: true},
		{name: "trimmed", raw: "  # 标题  ", want: "# 标题"},
		{name: "max 200000", raw: max, want: max},
		{name: "too long 200001", raw: max + "x", wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ValidateBulletinContent(tc.raw)
			if tc.wantErr {
				requireInvalidArgument(t, err)
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("content length = %d, want %d", len(got), len(tc.want))
			}
		})
	}
}

// requireInvalidArgument asserts a 400-class rule failure.
func requireInvalidArgument(t *testing.T, err error) {
	t.Helper()
	requireCode(t, err, CodeInvalidArgument)
}
