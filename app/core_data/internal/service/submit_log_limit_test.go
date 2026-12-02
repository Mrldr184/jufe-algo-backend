package service

import "testing"

// TestNormalizeSubmitLogLimit 提交记录接口 limit 上限 200（API-05 / SEC-13）。
func TestNormalizeSubmitLogLimit(t *testing.T) {
	tests := []struct {
		in, want int64
	}{
		{-1, defaultSubmitLogLimit},
		{0, defaultSubmitLogLimit},
		{1, 1},
		{200, 200},
		{201, maxSubmitLogLimit},
		{10000, maxSubmitLogLimit},
	}
	for _, tt := range tests {
		if got := normalizeSubmitLogLimit(tt.in); got != tt.want {
			t.Fatalf("normalizeSubmitLogLimit(%d) = %d, want %d", tt.in, got, tt.want)
		}
	}
}
