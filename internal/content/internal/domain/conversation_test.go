package domain

import (
	"strings"
	"testing"

	"github.com/google/uuid"
)

// TestNormalizePair pins the user_a < user_b byte order used by the DB CHECK.
func TestNormalizePair(t *testing.T) {
	low := uuid.MustParse("018f0000-0000-7000-8000-000000000001")
	high := uuid.MustParse("018f0000-0000-7000-8000-000000000002")

	a, b := NormalizePair(high, low)
	if a != low || b != high {
		t.Fatalf("pair = (%s,%s), want (%s,%s)", a, b, low, high)
	}
	// The inverse order must normalize to the same pair.
	c, d := NormalizePair(low, high)
	if c != a || d != b {
		t.Fatalf("order-dependent pair: (%s,%s)", c, d)
	}
	if !lessUUID(a, b) {
		t.Fatal("normalized pair must satisfy user_a < user_b")
	}
}

// TestConversationPeerOf ensures both participants resolve their peer while an
// outsider is rejected (private handlers render 404, never 403).
func TestConversationPeerOf(t *testing.T) {
	a := uuid.MustParse("018f0000-0000-7000-8000-000000000001")
	b := uuid.MustParse("018f0000-0000-7000-8000-000000000002")
	outsider := uuid.MustParse("018f0000-0000-7000-8000-000000000003")
	conv := Conversation{UserAID: a, UserBID: b}

	if peer, ok := conv.PeerOf(a); !ok || peer != b {
		t.Fatalf("peer of a = (%s,%v), want b", peer, ok)
	}
	if peer, ok := conv.PeerOf(b); !ok || peer != a {
		t.Fatalf("peer of b = (%s,%v), want a", peer, ok)
	}
	if _, ok := conv.PeerOf(outsider); ok {
		t.Fatal("outsider must not be a participant")
	}
}

// TestValidatePeer rejects conversations with oneself as 422.
func TestValidatePeer(t *testing.T) {
	a := uuid.MustParse("018f0000-0000-7000-8000-000000000001")
	b := uuid.MustParse("018f0000-0000-7000-8000-000000000002")
	if err := ValidatePeer(a, a); err == nil {
		t.Fatal("self conversation must be rejected")
	} else {
		requireCode(t, err, CodeUnprocessable)
	}
	if err := ValidatePeer(a, b); err != nil {
		t.Fatalf("distinct peers must pass: %v", err)
	}
}

// TestValidateMessageBody pins trim-then-count semantics and the 422 class.
func TestValidateMessageBody(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		want    string
		wantErr bool
	}{
		{name: "empty", raw: "", wantErr: true},
		{name: "blank", raw: "  \t\n  ", wantErr: true},
		{name: "trimmed", raw: "  你好  ", want: "你好"},
		{name: "max 2000", raw: strings.Repeat("x", 2000), want: strings.Repeat("x", 2000)},
		{name: "too long 2001", raw: strings.Repeat("x", 2001), wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ValidateMessageBody(tc.raw)
			if tc.wantErr {
				requireCode(t, err, CodeUnprocessable)
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("body = %q, want %q", got, tc.want)
			}
		})
	}
}

// TestPreview pins the 80-Unicode-character truncation without an ellipsis.
func TestPreview(t *testing.T) {
	short := "短消息"
	if got := Preview(short); got != short {
		t.Fatalf("short preview = %q", got)
	}
	exact := strings.Repeat("字", 80)
	if got := Preview(exact); got != exact {
		t.Fatalf("exact preview changed: %q", got)
	}
	long := strings.Repeat("字", 81)
	got := Preview(long)
	if got != strings.Repeat("字", 80) {
		t.Fatalf("preview = %q, want 80 runes", got)
	}
	if strings.Contains(got, "…") || strings.Contains(got, "...") {
		t.Fatal("preview must not append an ellipsis")
	}
}
