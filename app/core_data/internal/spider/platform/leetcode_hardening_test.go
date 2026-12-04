package platform

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/time/rate"
)

// withLeetCodeTestClient 用 httptest 客户端替换包级 HTTP 客户端、关掉请求延迟与真实睡眠，
// 并把全局限速替换成无限速，避免单测被限速/退避拖慢。所有改动的包级变量都在 Cleanup 中恢复。
func withLeetCodeTestClient(t *testing.T, client *http.Client) *[]time.Duration {
	t.Helper()
	oldClient, oldDelay := lcHTTPClient, lcRequestDelay
	oldSleep, oldJitter := lcRetrySleep, lcRetryJitter
	oldLimiter := lcGlobalLimiterForRequest
	sleeps := make([]time.Duration, 0, 4)
	lcHTTPClient = client
	lcRequestDelay = 0
	lcRetryJitter = func() time.Duration { return 0 }
	lcRetrySleep = func(d time.Duration) { sleeps = append(sleeps, d) }
	lcGlobalLimiterForRequest = func() *rate.Limiter { return rate.NewLimiter(rate.Inf, 1) }
	resetLeetCodeConsecutiveFailures()
	t.Cleanup(func() {
		lcHTTPClient = oldClient
		lcRequestDelay = oldDelay
		lcRetrySleep = oldSleep
		lcRetryJitter = oldJitter
		lcGlobalLimiterForRequest = oldLimiter
		resetLeetCodeConsecutiveFailures()
	})
	return &sleeps
}

func newLeetCodeJSONRequest(t *testing.T, url string) *http.Request {
	t.Helper()
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, url, strings.NewReader("{}"))
	if err != nil {
		t.Fatalf("构造请求失败: %v", err)
	}
	return req
}

// TestIsLeetCodeRetryableStatus 验证 429/403 分类：只有这两个状态码触发退避重试。
func TestIsLeetCodeRetryableStatus(t *testing.T) {
	cases := map[int]bool{
		http.StatusOK:                  false,
		http.StatusFound:               false,
		http.StatusUnauthorized:        false,
		http.StatusForbidden:           true,
		http.StatusNotFound:            false,
		http.StatusTooManyRequests:     true,
		http.StatusInternalServerError: false,
	}
	for status, want := range cases {
		if got := isLeetCodeRetryableStatus(status); got != want {
			t.Fatalf("isLeetCodeRetryableStatus(%d) = %v, want %v", status, got, want)
		}
	}
}

// TestLeetCodeRetryDelaySchedule 验证指数退避 1s → 2s → 4s 封顶（抖动固定 0）。
func TestLeetCodeRetryDelaySchedule(t *testing.T) {
	oldBase, oldMax, oldJitter := lcRetryBaseDelay, lcRetryMaxDelay, lcRetryJitter
	lcRetryBaseDelay, lcRetryMaxDelay = time.Second, 4*time.Second
	lcRetryJitter = func() time.Duration { return 0 }
	t.Cleanup(func() {
		lcRetryBaseDelay, lcRetryMaxDelay, lcRetryJitter = oldBase, oldMax, oldJitter
	})
	want := []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 4 * time.Second}
	for i, expected := range want {
		if got := leetCodeRetryDelay(i + 1); got != expected {
			t.Fatalf("leetCodeRetryDelay(%d) = %v, want %v", i+1, got, expected)
		}
	}
	// 抖动必须落在 [0,250ms) 内且不为负。
	lcRetryJitter = func() time.Duration { return 200 * time.Millisecond }
	if got := leetCodeRetryDelay(1); got != 1200*time.Millisecond {
		t.Fatalf("带抖动退避 = %v, want 1.2s", got)
	}
}

// TestLeetCodeRateLimitConfig 验证全局限速配置解析（默认 30、上限 120、非法回退）。
func TestLeetCodeRateLimitConfig(t *testing.T) {
	cases := []struct {
		raw  string
		want int
	}{
		{"", 30}, {"30", 30}, {"10", 10}, {"120", 120}, {"999", 120},
		{"0", 30}, {"-5", 30}, {"abc", 30}, {" 12 ", 12},
	}
	for _, tc := range cases {
		getenv := func(key string) string {
			if key != lcRateLimitPerMinuteEnv {
				t.Fatalf("getenv(%q) 不应被调用", key)
			}
			return tc.raw
		}
		if got := lcRateLimitPerMinuteFromEnv(getenv); got != tc.want {
			t.Fatalf("lcRateLimitPerMinuteFromEnv(%q) = %d, want %d", tc.raw, got, tc.want)
		}
	}
	limiter := newLeetCodeRateLimiter(60)
	if got := float64(limiter.Limit()); got < 0.99 || got > 1.01 {
		t.Fatalf("60 req/min 的令牌桶速率 = %v, want ≈1 req/s", got)
	}
	if got := limiter.Burst(); got != lcRateLimitBurst {
		t.Fatalf("burst = %d, want %d", got, lcRateLimitBurst)
	}
}

// TestValidateLeetCodeUsername 验证「仅支持中国站」与「用户不存在/资料未公开」两类文案不同。
func TestValidateLeetCodeUsername(t *testing.T) {
	if err := validateLeetCodeUsername("Mrldr"); err != nil {
		t.Fatalf("合法用户名被拒绝: %v", err)
	}
	if err := validateLeetCodeUsername(""); err == nil || !strings.Contains(err.Error(), "不能为空") {
		t.Fatalf("空用户名错误 = %v", err)
	}
	for _, input := range []string{"https://leetcode.com/u/Mrldr/", "leetcode.com/Mrldr", "LEETCODE.COM/u/x"} {
		err := validateLeetCodeUsername(input)
		if err == nil || !strings.Contains(err.Error(), "仅支持力扣中国站") {
			t.Fatalf("国际站输入 %q 错误 = %v, want 仅支持中国站", input, err)
		}
	}
	if msg := leetCodeProfileNotFoundError("Mrldr").Error(); !strings.Contains(msg, "用户不存在或资料未公开") {
		t.Fatalf("用户不存在文案 = %q", msg)
	}
	notFoundMsg := leetCodeProfileNotFoundError("Mrldr").Error()
	if strings.Contains(notFoundMsg, "仅支持力扣中国站") {
		t.Fatalf("用户不存在文案不应混入国际站提示: %q", notFoundMsg)
	}
}

// TestLeetCodeRequestRetriesOn429And403 验证 429/403 会按退避重试并最终成功。
func TestLeetCodeRequestRetriesOn429And403(t *testing.T) {
	for _, retryStatus := range []int{http.StatusTooManyRequests, http.StatusForbidden} {
		t.Run(http.StatusText(retryStatus), func(t *testing.T) {
			var calls int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				if atomic.AddInt32(&calls, 1) <= 2 {
					w.WriteHeader(retryStatus)
					return
				}
				w.WriteHeader(http.StatusOK)
				_, _ = w.Write([]byte("ok"))
			}))
			defer server.Close()
			sleeps := withLeetCodeTestClient(t, server.Client())

			body, status, err := doLeetCodeRequest(newLeetCodeJSONRequest(t, server.URL))
			if err != nil || status != http.StatusOK || string(body) != "ok" {
				t.Fatalf("重试后应成功，body=%q status=%d err=%v", body, status, err)
			}
			if got := atomic.LoadInt32(&calls); got != 3 {
				t.Fatalf("请求次数 = %d, want 3（首次 + 2 次重试）", got)
			}
			if len(*sleeps) != 2 {
				t.Fatalf("退避次数 = %d, want 2", len(*sleeps))
			}
			if (*sleeps)[0] != time.Second || (*sleeps)[1] != 2*time.Second {
				t.Fatalf("退避序列 = %v, want [1s 2s]", *sleeps)
			}
			if got := lcConsecutiveTransientFailures.Load(); got != 0 {
				t.Fatalf("成功后连续失败计数 = %d, want 0", got)
			}
		})
	}
}

// TestLeetCodeRequestGivesUpAfterMaxAttempts 验证连续 429 最多重试 3 次后放弃并记录告警计数。
func TestLeetCodeRequestGivesUpAfterMaxAttempts(t *testing.T) {
	var calls int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer server.Close()
	sleeps := withLeetCodeTestClient(t, server.Client())

	_, status, err := doLeetCodeRequest(newLeetCodeJSONRequest(t, server.URL))
	if err == nil {
		t.Fatal("连续 429 最终应返回错误")
	}
	if status != http.StatusTooManyRequests {
		t.Fatalf("最后状态码 = %d, want 429", status)
	}
	if got := atomic.LoadInt32(&calls); got != int32(lcRetryMaxAttempts) {
		t.Fatalf("请求次数 = %d, want %d", got, lcRetryMaxAttempts)
	}
	if len(*sleeps) != lcRetryMaxAttempts-1 {
		t.Fatalf("退避次数 = %d, want %d", len(*sleeps), lcRetryMaxAttempts-1)
	}
	if got := lcConsecutiveTransientFailures.Load(); got < lcFailureAlertThreshold {
		t.Fatalf("连续失败计数 = %d, want >= %d（触发 Error 告警）", got, lcFailureAlertThreshold)
	}
}

// TestLeetCodeRequestDoesNotRetryNonTransientStatus 验证 401 等非 429/403 状态码不重试。
func TestLeetCodeRequestDoesNotRetryNonTransientStatus(t *testing.T) {
	var calls int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer server.Close()
	sleeps := withLeetCodeTestClient(t, server.Client())

	_, status, err := doLeetCodeRequest(newLeetCodeJSONRequest(t, server.URL))
	if err != nil || status != http.StatusUnauthorized {
		t.Fatalf("401 应直接返回，status=%d err=%v", status, err)
	}
	if got := atomic.LoadInt32(&calls); got != 1 {
		t.Fatalf("请求次数 = %d, want 1（不重试）", got)
	}
	if len(*sleeps) != 0 {
		t.Fatalf("退避次数 = %d, want 0", len(*sleeps))
	}
}
