package http

import (
	"testing"
	"time"
)

func TestDecodeRankCursorRejectsGarbage(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, raw := range []string{"not-base64!!", "YWJj"} {
		_, err := decodeRankCursor(raw, now)
		requireInvalidArgument(t, err, "decodeRankCursor("+raw+")")
	}
}

func TestDecodeContestCursorRejectsBadKey(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	cursor, err := encodeCursorKeyTest("garbage-without-pipe", now)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	_, err = decodeContestCursor(cursor, now)
	requireInvalidArgument(t, err, "decodeContestCursor")
}
