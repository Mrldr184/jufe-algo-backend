package http

import (
	"errors"
	"testing"
	"time"

	"jufe-algo/internal/platform/problem"
)

func TestDecodeRankCursorRejectsGarbage(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for _, raw := range []string{"not-base64!!", "YWJj", ""} {
		if _, err := decodeRankCursor(raw, now); raw != "" && err == nil {
			t.Fatalf("decodeRankCursor(%q) accepted garbage", raw)
		} else if raw != "" && !isInvalid(err) {
			t.Fatalf("decodeRankCursor(%q) err=%v, want 400 INVALID_ARGUMENT", raw, err)
		}
	}
}

func TestDecodeContestCursorRejectsBadKey(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	cursor, err := encodeCursorKeyTest("garbage-without-pipe", now)
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	if _, err := decodeContestCursor(cursor, now); !isInvalid(err) {
		t.Fatalf("decodeContestCursor err=%v, want 400", err)
	}
}

func isInvalid(err error) bool {
	var perr *problem.Error
	if !errors.As(err, &perr) {
		return false
	}
	return perr.Code == problem.InvalidArgument
}
