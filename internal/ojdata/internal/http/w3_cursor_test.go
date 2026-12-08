package http

// W3 —— 排行榜游标的解码边界（契约：非法/过期游标 400 INVALID_ARGUMENT）。
//
// 同包测试：decodeRankCursor 是「非法游标 400」这条契约唯一的落点（服务层只收到
// 已解码的 rank），所以在这里断言而不是在 usecase 上传负数。

import (
	"errors"
	"testing"
	"time"

	"jufe-algo/internal/platform/httpkit"
	"jufe-algo/internal/platform/problem"
)

func requireInvalidArgument(t *testing.T, err error, what string) {
	t.Helper()
	if err == nil {
		t.Fatalf("%s: expected INVALID_ARGUMENT, got nil", what)
	}
	var coded *problem.Error
	if !errors.As(err, &coded) {
		t.Fatalf("%s: not a problem.Error: %v", what, err)
	}
	if coded.Code != "INVALID_ARGUMENT" {
		t.Fatalf("%s: code = %q, want INVALID_ARGUMENT (非法游标 400)", what, coded.Code)
	}
}

// TestDecodeRankCursorAcceptsRoundTrip 覆盖合法游标往返。
func TestDecodeRankCursorAcceptsRoundTrip(t *testing.T) {
	now := time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)
	encoded, err := httpkit.EncodeCursor("42", now.Add(httpkit.DefaultCursorTTL))
	if err != nil {
		t.Fatalf("encode cursor: %v", err)
	}
	rank, err := decodeRankCursor(encoded, now)
	if err != nil {
		t.Fatalf("decode valid cursor: %v", err)
	}
	if rank != 42 {
		t.Fatalf("rank = %d, want 42", rank)
	}
}

// TestDecodeRankCursorRejectsInvalid 覆盖非法/过期/负数游标一律 400。
//
// 分层说明（O-4，Lead 已裁决接受）：非法游标的 400 **只在这里**（HTTP 解码层）校验；
// usecase 的 RankingQuery.After 收到的是已解码的 rank 整数，因此 service 层不重复校验
// 不是漏测，而是有意的分层（若要 defense-in-depth，应先在规范里写明再两头都测）。
func TestDecodeRankCursorRejectsInvalid(t *testing.T) {
	now := time.Date(2026, 12, 8, 0, 0, 0, 0, time.UTC)

	if _, err := decodeRankCursor("not-a-cursor", now); err == nil {
		t.Fatalf("garbage cursor must be rejected")
	} else {
		requireInvalidArgument(t, err, "garbage cursor")
	}

	// 负数 rank 编码在合法信封里也必须拒绝。
	negative, err := httpkit.EncodeCursor("-5", now.Add(httpkit.DefaultCursorTTL))
	if err != nil {
		t.Fatalf("encode negative cursor: %v", err)
	}
	if _, err := decodeRankCursor(negative, now); err == nil {
		t.Fatalf("negative rank must be rejected")
	} else {
		requireInvalidArgument(t, err, "negative rank")
	}

	// 过期游标。
	expired, err := httpkit.EncodeCursor("10", now.Add(-time.Minute))
	if err != nil {
		t.Fatalf("encode expired cursor: %v", err)
	}
	if _, err := decodeRankCursor(expired, now); err == nil {
		t.Fatalf("expired cursor must be rejected")
	}
}
