package service

// 同步导出限流器单测（03 §11.1：第 7 次/分钟 → 429、窗口滑动恢复、并发信号量第 3 个被拒）。

import (
	"strings"
	"testing"
	"time"
)

func TestExportLimiterPerUserWindow(t *testing.T) {
	now := time.Date(2026, 12, 6, 18, 0, 0, 0, time.UTC)
	limiter := newExportLimiter(2, 10)
	limiter.now = func() time.Time { return now }

	if err := limiter.acquire(1); err != nil {
		t.Fatalf("第 1 次应放行: %v", err)
	}
	limiter.release()
	if err := limiter.acquire(1); err != nil {
		t.Fatalf("第 2 次应放行: %v", err)
	}
	limiter.release()
	err := limiter.acquire(1)
	exportErr := mustExportError(t, err, 429, "第 3 次超限")
	if exportErr.Code != ExportCodeRateLimited || exportErr.RetryAfter != 60 {
		t.Fatalf("429 = %+v, want RetryAfter 60", exportErr)
	}
	// 其他用户不受影响。
	if err := limiter.acquire(2); err != nil {
		t.Fatalf("其他用户不应被限流: %v", err)
	}
	limiter.release()
	// 窗口滑动 61 秒后恢复。
	now = now.Add(61 * time.Second)
	if err := limiter.acquire(1); err != nil {
		t.Fatalf("窗口滑动后应恢复: %v", err)
	}
	limiter.release()
}

func TestExportLimiterInFlight(t *testing.T) {
	limiter := newExportLimiter(0, 1) // 关闭频率限制，只测并发信号量
	if err := limiter.acquire(1); err != nil {
		t.Fatalf("第 1 个并发应放行: %v", err)
	}
	err := limiter.acquire(2)
	exportErr := mustExportError(t, err, 429, "第 2 个并发")
	if !strings.Contains(exportErr.Message, "繁忙") || exportErr.RetryAfter != 1 {
		t.Fatalf("并发超限 = %+v", exportErr)
	}
	limiter.release()
	if err := limiter.acquire(2); err != nil {
		t.Fatalf("释放后应可再次进入: %v", err)
	}
	limiter.release()
	// 多余 release 不 panic。
	limiter.release()
}

func TestExportLimiterNil(t *testing.T) {
	var limiter *exportLimiter
	if err := limiter.acquire(1); err != nil {
		t.Fatalf("nil 限流器应直接放行: %v", err)
	}
	limiter.release()
}

// TestExportWindowLimiterRetryAfter 覆盖 P2-4：异步创建 429 的 Retry-After 返回滑动窗口剩余秒数。
func TestExportWindowLimiterRetryAfter(t *testing.T) {
	current := time.Date(2026, 12, 6, 18, 0, 0, 0, time.UTC)
	limiter := newExportWindowLimiter(1, time.Hour)
	limiter.now = func() time.Time { return current }

	if allowed, retryAfter := limiter.allow(7); !allowed || retryAfter != 0 {
		t.Fatalf("首次 allow = %v/%d, want true/0", allowed, retryAfter)
	}
	current = current.Add(10 * time.Minute)
	allowed, retryAfter := limiter.allow(7)
	if allowed {
		t.Fatal("窗口内第 2 次应被限流")
	}
	if retryAfter != 3000 {
		t.Fatalf("retryAfter = %d, want 3000（窗口 3600s - 已过 600s）", retryAfter)
	}
	// 窗口滑出后可再次放行。
	current = current.Add(51 * time.Minute)
	if allowed, retryAfter := limiter.allow(7); !allowed || retryAfter != 0 {
		t.Fatalf("窗口滑出后 allow = %v/%d, want true/0", allowed, retryAfter)
	}
}
