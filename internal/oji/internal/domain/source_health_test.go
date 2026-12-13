package domain_test

// 数据源新鲜度的四态判定（08 §2.7-8）。
//
// 口径来源：08 §2.7-8「连续 N 次空窗口或滞后超过阈值 → stale；stale 时本轮不得记为成功」。
// 这里只测纯函数：不碰网络、不碰数据库，now/阈值全部由用例注入。

import (
	"strings"
	"testing"
	"time"

	"jufe-algo/internal/oji/internal/domain"
)

// sourceNow is the fixed instant every case evaluates at.
var sourceNow = time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)

// instant returns a pointer to now-d (UTC), the shape stored in last_upstream_at.
func instant(d time.Duration) *time.Time {
	at := sourceNow.Add(-d).UTC()
	return &at
}

// TestEvaluateSourceHealthFourStates covers ok / stale(滞后) / stale(连续空) / unknown.
func TestEvaluateSourceHealthFourStates(t *testing.T) {
	cfg := domain.DefaultSourceHealthConfig()
	cases := []struct {
		name         string
		prev         domain.SourceHealth
		obs          domain.SourceObservation
		want         domain.SourceStatus
		wantEmpty    int
		wantUpstream *time.Time
		wantErrKey   string // 期望 last_error 含的关键字；空 = 必须是 nil
	}{
		{
			name: "ok：窗口内有新数据",
			obs:  domain.SourceObservation{Newest: sourceNow.Add(-10 * time.Minute), Rows: 5},
			want: domain.SourceStatusOK, wantEmpty: 0,
			wantUpstream: instant(10 * time.Minute),
		},
		{
			name: "stale：有数据但滞后超过阈值",
			obs:  domain.SourceObservation{Newest: sourceNow.Add(-7 * time.Hour), Rows: 3},
			want: domain.SourceStatusStale, wantEmpty: 0,
			wantUpstream: instant(7 * time.Hour),
			wantErrKey:   "滞后",
		},
		{
			name: "stale：连续空窗口达阈值",
			prev: domain.SourceHealth{Platform: "ATCODER", Status: domain.SourceStatusOK,
				LastUpstreamAt: instant(1 * time.Hour), ConsecutiveEmpty: 2},
			obs:  domain.SourceObservation{},
			want: domain.SourceStatusStale, wantEmpty: 3,
			wantUpstream: instant(1 * time.Hour),
			wantErrKey:   "空窗口",
		},
		{
			name: "unknown：探测失败（保留上次的观测与空窗口计数）",
			prev: domain.SourceHealth{Platform: "ATCODER", Status: domain.SourceStatusOK,
				LastUpstreamAt: instant(1 * time.Hour), ConsecutiveEmpty: 1},
			obs:  domain.SourceObservation{Failure: "上游探测失败。"},
			want: domain.SourceStatusUnknown, wantEmpty: 1,
			wantUpstream: instant(1 * time.Hour),
			wantErrKey:   "探测失败",
		},
		{
			name: "空窗口但阈值内、且确认过上游 → 仍 ok",
			prev: domain.SourceHealth{Platform: "ATCODER", Status: domain.SourceStatusOK,
				LastUpstreamAt: instant(1 * time.Hour)},
			obs:  domain.SourceObservation{},
			want: domain.SourceStatusOK, wantEmpty: 1,
			wantUpstream: instant(1 * time.Hour),
		},
		{
			name: "从未观测到数据 → unknown（不能冒充 ok）",
			obs:  domain.SourceObservation{},
			want: domain.SourceStatusUnknown, wantEmpty: 1,
		},
		{
			name: "空窗口后既有最新数据也滞后 → stale",
			prev: domain.SourceHealth{Platform: "ATCODER", Status: domain.SourceStatusOK,
				LastUpstreamAt: instant(7 * time.Hour)},
			obs:  domain.SourceObservation{},
			want: domain.SourceStatusStale, wantEmpty: 1,
			wantUpstream: instant(7 * time.Hour),
			wantErrKey:   "滞后",
		},
		{
			name: "有数据即清零连续空计数",
			prev: domain.SourceHealth{Platform: "ATCODER", Status: domain.SourceStatusStale,
				LastUpstreamAt: instant(9 * time.Hour), ConsecutiveEmpty: 4},
			obs:  domain.SourceObservation{Newest: sourceNow.Add(-2 * time.Minute), Rows: 1},
			want: domain.SourceStatusOK, wantEmpty: 0,
			wantUpstream: instant(2 * time.Minute),
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			next := domain.EvaluateSourceHealth(testCase.prev, testCase.obs, sourceNow, cfg)
			if next.Status != testCase.want {
				t.Fatalf("status = %q, want %q", next.Status, testCase.want)
			}
			if next.ConsecutiveEmpty != testCase.wantEmpty {
				t.Fatalf("consecutive_empty = %d, want %d", next.ConsecutiveEmpty, testCase.wantEmpty)
			}
			assertInstant(t, "last_upstream_at", next.LastUpstreamAt, testCase.wantUpstream)
			if testCase.wantErrKey == "" {
				if next.LastError != nil {
					t.Fatalf("last_error = %q, want nil", *next.LastError)
				}
			} else if next.LastError == nil || !strings.Contains(*next.LastError, testCase.wantErrKey) {
				t.Fatalf("last_error = %v, want a message containing %q", next.LastError, testCase.wantErrKey)
			}
			if next.CheckedAt == nil || !next.CheckedAt.Equal(sourceNow) {
				t.Fatalf("checked_at = %v, want %v", next.CheckedAt, sourceNow)
			}
			if next.Platform != testCase.prev.Platform {
				t.Fatalf("platform = %q, want %q（判定不改平台）", next.Platform, testCase.prev.Platform)
			}
		})
	}
}

// TestEvaluateSourceHealthThresholdsAreConfigurable pins 阈值可配: the same observation
// flips verdict with a different EmptyThreshold / LagThreshold.
func TestEvaluateSourceHealthThresholdsAreConfigurable(t *testing.T) {
	short := domain.SourceHealthConfig{
		Window: 2 * time.Hour, LagThreshold: 30 * time.Minute,
		EmptyThreshold: 2, ProbeInterval: time.Hour,
	}
	long := domain.SourceHealthConfig{
		Window: 2 * time.Hour, LagThreshold: 24 * time.Hour,
		EmptyThreshold: 10, ProbeInterval: time.Hour,
	}
	prev := domain.SourceHealth{Platform: "ATCODER", Status: domain.SourceStatusOK,
		LastUpstreamAt: instant(1 * time.Hour), ConsecutiveEmpty: 1}
	observation := domain.SourceObservation{Newest: sourceNow.Add(-1 * time.Hour), Rows: 1}

	if got := domain.EvaluateSourceHealth(prev, observation, sourceNow, short); got.Status != domain.SourceStatusStale {
		t.Fatalf("short lag threshold: status = %q, want stale", got.Status)
	}
	if got := domain.EvaluateSourceHealth(prev, domain.SourceObservation{}, sourceNow, short); got.Status != domain.SourceStatusStale {
		t.Fatalf("short empty threshold: status = %q, want stale", got.Status)
	}
	if got := domain.EvaluateSourceHealth(prev, observation, sourceNow, long); got.Status != domain.SourceStatusOK {
		t.Fatalf("long lag threshold: status = %q, want ok", got.Status)
	}
	if got := domain.EvaluateSourceHealth(prev, domain.SourceObservation{}, sourceNow, long); got.Status != domain.SourceStatusOK {
		t.Fatalf("long empty threshold: status = %q, want ok（还有更早的观测，未达阈值）", got.Status)
	}
}

// TestEvaluateSourceHealthEmptyStreakFromNoObservation covers 线上事故口径：镜像停更后
// 一直返回 200 + []，而且从未观测到过数据。前两次空只能是 unknown（既不冒充 ok，也还
// 没到停更阈值），第三次空达阈值才 stale，理由里写明「至今未观测到上游数据」。
func TestEvaluateSourceHealthEmptyStreakFromNoObservation(t *testing.T) {
	cfg := domain.DefaultSourceHealthConfig()
	prev := domain.SourceHealth{Platform: "ATCODER", Status: domain.SourceStatusUnknown}
	for round := 1; round <= cfg.EmptyThreshold; round++ {
		now := sourceNow.Add(time.Duration(round) * time.Hour)
		next := domain.EvaluateSourceHealth(prev, domain.SourceObservation{}, now, cfg)
		if next.ConsecutiveEmpty != round {
			t.Fatalf("round %d: consecutive_empty = %d, want %d", round, next.ConsecutiveEmpty, round)
		}
		if next.CheckedAt == nil || !next.CheckedAt.Equal(now) {
			t.Fatalf("round %d: checked_at = %v, want %v（每轮都必须刷新）", round, next.CheckedAt, now)
		}
		if next.LastUpstreamAt != nil {
			t.Fatalf("round %d: last_upstream_at = %v, want nil（空窗口不推进上游时间）",
				round, next.LastUpstreamAt)
		}
		if round < cfg.EmptyThreshold {
			if next.Status != domain.SourceStatusUnknown {
				t.Fatalf("round %d: status = %q, want unknown（未达阈值不冒充停更）", round, next.Status)
			}
			if next.LastError != nil {
				t.Fatalf("round %d: last_error = %q, want nil（未停更不算异常）", round, *next.LastError)
			}
			prev = next
			continue
		}
		if next.Status != domain.SourceStatusStale {
			t.Fatalf("round %d: status = %q, want stale", round, next.Status)
		}
		if next.LastError == nil || !strings.Contains(*next.LastError, "至今未观测到上游数据") {
			t.Fatalf("round %d: last_error = %v, want the never-observed reason", round, next.LastError)
		}
	}
}

// TestEvaluateSourceHealthFailureStreakReachesStale covers 探测失败达阈值才升 stale：
// 单次超时只记 unknown（同步照常），第三次失败判 stale 并写明上次有数据时间。
func TestEvaluateSourceHealthFailureStreakReachesStale(t *testing.T) {
	cfg := domain.DefaultSourceHealthConfig()
	lastData := instant(2 * time.Hour)
	state := domain.SourceHealth{Platform: "ATCODER", Status: domain.SourceStatusOK, LastUpstreamAt: lastData}
	for round := 1; round <= cfg.FailureThreshold; round++ {
		next := domain.EvaluateSourceHealth(state,
			domain.SourceObservation{Failure: "上游探测超时。"}, sourceNow, cfg)
		if next.ConsecutiveFailed != round {
			t.Fatalf("round %d: consecutive_failed = %d, want %d", round, next.ConsecutiveFailed, round)
		}
		if next.CheckedAt == nil || !next.CheckedAt.Equal(sourceNow) {
			t.Fatalf("round %d: checked_at = %v, want %v（失败也要刷新）", round, next.CheckedAt, sourceNow)
		}
		if next.LastError == nil {
			t.Fatalf("round %d: last_error must record the failure reason", round)
		}
		if next.LastUpstreamAt == nil || !next.LastUpstreamAt.Equal(*lastData) {
			t.Fatalf("round %d: last_upstream_at = %v, want the last real observation", round, next.LastUpstreamAt)
		}
		state = next
		if round < cfg.FailureThreshold {
			if next.Status != domain.SourceStatusUnknown {
				t.Fatalf("round %d: status = %q, want unknown（单次探不懂不等于停更）", round, next.Status)
			}
			continue
		}
		if next.Status != domain.SourceStatusStale {
			t.Fatalf("round %d: status = %q, want stale", round, next.Status)
		}
		if !strings.Contains(*next.LastError, "上次有数据：") {
			t.Fatalf("round %d: last_error = %q, want the last-data instant", round, *next.LastError)
		}
	}

	// 探通一次（哪怕窗口为空）就清零失败计数。
	recovered := domain.EvaluateSourceHealth(state, domain.SourceObservation{}, sourceNow, cfg)
	if recovered.ConsecutiveFailed != 0 {
		t.Fatalf("consecutive_failed = %d after a reachable probe, want 0", recovered.ConsecutiveFailed)
	}
}

// TestProbeDueThrottles covers 外部请求频率：同一个 TTL 内只探测一次。
func TestProbeDueThrottles(t *testing.T) {
	cfg := domain.DefaultSourceHealthConfig()
	if !(domain.SourceHealth{}).ProbeDue(sourceNow, cfg) {
		t.Fatal("a never-probed source must be due")
	}
	checked := sourceNow.Add(-30 * time.Minute)
	if (domain.SourceHealth{CheckedAt: &checked}).ProbeDue(sourceNow, cfg) {
		t.Fatal("a probe 30m ago must still be inside the 1h interval")
	}
	checked = sourceNow.Add(-90 * time.Minute)
	if !(domain.SourceHealth{CheckedAt: &checked}).ProbeDue(sourceNow, cfg) {
		t.Fatal("a probe 90m ago must be due again")
	}
	// 要「每次都探测」得显式给一个极小间隔：0 按默认 1h 处理（忘配置不放大请求量）。
	always := domain.SourceHealthConfig{Window: time.Hour, LagThreshold: time.Hour,
		EmptyThreshold: 1, ProbeInterval: time.Nanosecond}
	momentsAgo := sourceNow.Add(-time.Millisecond)
	if !(domain.SourceHealth{CheckedAt: &momentsAgo}).ProbeDue(sourceNow, always) {
		t.Fatal("an explicit tiny ProbeInterval must mean 'probe on every call'")
	}
}

// TestNormalizeFillsDefaults keeps a partially configured struct safe.
func TestNormalizeFillsDefaults(t *testing.T) {
	cfg := domain.SourceHealthConfig{}.Normalize()
	defaults := domain.DefaultSourceHealthConfig()
	if cfg != defaults {
		t.Fatalf("Normalize() = %+v, want %+v", cfg, defaults)
	}
	custom := domain.SourceHealthConfig{Window: time.Minute, LagThreshold: time.Minute,
		EmptyThreshold: 7, ProbeInterval: time.Minute}.Normalize()
	if custom.EmptyThreshold != 7 || custom.ProbeInterval != time.Minute {
		t.Fatalf("Normalize() overrode configured values: %+v", custom)
	}
}

// assertInstant compares an optional instant.
func assertInstant(t *testing.T, label string, got, want *time.Time) {
	t.Helper()
	if got == nil || want == nil {
		if got != nil || want != nil {
			t.Fatalf("%s = %v, want %v", label, got, want)
		}
		return
	}
	if !got.Equal(*want) {
		t.Fatalf("%s = %v, want %v", label, *got, *want)
	}
}
