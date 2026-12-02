package service

import (
	"testing"

	kerrors "github.com/go-kratos/kratos/v2/errors"
)

// TestParseHeatmapRange 热力图日期格式与跨度上限（SEC-13 / API-05）。
func TestParseHeatmapRange(t *testing.T) {
	tests := []struct {
		name      string
		start     string
		end       string
		wantCode  int // kerrors.Code(nil) = 200（OK），业务错误 = 400
		wantStart string
		wantEnd   string
	}{
		{name: "正常区间", start: "2026-01-01", end: "2026-01-31", wantCode: 200, wantStart: "2026-01-01", wantEnd: "2026-01-31"},
		{name: "首尾空格归一化", start: " 2026-01-01 ", end: " 2026-01-02 ", wantCode: 200, wantStart: "2026-01-01", wantEnd: "2026-01-02"},
		{name: "单日区间", start: "2026-01-01", end: "2026-01-01", wantCode: 200, wantStart: "2026-01-01", wantEnd: "2026-01-01"},
		{name: "开始晚于结束", start: "2026-02-01", end: "2026-01-01", wantCode: 400},
		{name: "错误格式", start: "2026/01/01", end: "2026-01-31", wantCode: 400},
		{name: "非法日期", start: "2026-13-01", end: "2026-02-01", wantCode: 400},
		{name: "跨度恰好400天", start: "2025-01-01", end: "2026-02-04", wantCode: 200, wantStart: "2025-01-01", wantEnd: "2026-02-04"},
		{name: "跨度401天超限", start: "2025-01-01", end: "2026-02-05", wantCode: 400},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			start, end, err := parseHeatmapRange(tt.start, tt.end)
			if kerrors.Code(err) != tt.wantCode {
				t.Fatalf("code = %d, want %d (err=%v)", kerrors.Code(err), tt.wantCode, err)
			}
			if tt.wantCode != 200 {
				return
			}
			if start != tt.wantStart || end != tt.wantEnd {
				t.Fatalf("range = [%s, %s], want [%s, %s]", start, end, tt.wantStart, tt.wantEnd)
			}
		})
	}
}
