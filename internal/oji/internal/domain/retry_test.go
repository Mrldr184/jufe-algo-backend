package domain_test

// 定时同步的失败退避序列（08 §2.7-5）。锁的是「第 n 次失败后等多久」，不是实现。

import (
	"testing"
	"time"

	"jufe-algo/internal/oji/internal/domain"
)

// TestRetryDelaySequence covers the documented schedule: 1h, 2h, 4h, 8h, 16h, then a
// 24h cap. A never-succeeded binding must not be re-enqueued every hour.
func TestRetryDelaySequence(t *testing.T) {
	cases := []struct {
		consecutiveFail int
		want            time.Duration
	}{
		{consecutiveFail: 0, want: time.Hour},
		{consecutiveFail: 1, want: time.Hour},
		{consecutiveFail: 2, want: 2 * time.Hour},
		{consecutiveFail: 3, want: 4 * time.Hour},
		{consecutiveFail: 4, want: 8 * time.Hour},
		{consecutiveFail: 5, want: 16 * time.Hour},
		{consecutiveFail: 6, want: 24 * time.Hour},
		{consecutiveFail: 7, want: 24 * time.Hour},
		{consecutiveFail: 100, want: 24 * time.Hour},
	}
	for _, test := range cases {
		if got := domain.RetryDelay(test.consecutiveFail); got != test.want {
			t.Errorf("RetryDelay(%d) = %v, want %v", test.consecutiveFail, got, test.want)
		}
	}
}

// TestRetryDelayIsMonotonic guards the shape: growth never shrinks and never exceeds the cap.
func TestRetryDelayIsMonotonic(t *testing.T) {
	previous := time.Duration(0)
	for failures := 1; failures <= 40; failures++ {
		delay := domain.RetryDelay(failures)
		if delay < previous {
			t.Fatalf("RetryDelay(%d) = %v < previous %v", failures, delay, previous)
		}
		if delay > domain.RetryMaxDelay {
			t.Fatalf("RetryDelay(%d) = %v exceeds cap %v", failures, delay, domain.RetryMaxDelay)
		}
		previous = delay
	}
}
