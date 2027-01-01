package domain_test

// 数据源新鲜度的四态判定（《数据从哪里来》）：ok / stale(滞后) / stale(连续空) / unknown。
// 只测纯函数：today/阈值全部由用例注入。

import (
	"strings"
	"testing"
	"time"

	"jufe-algo/internal/oji/internal/domain"
)

var sourceNow = time.Date(2026, 12, 13, 12, 0, 0, 0, time.UTC)

func instant(d time.Duration) *time.Time {
	at := sourceNow.Add(-d).UTC()
	return &at
}

func TestEvaluateSourceHealthFourStates(t *testing.T) {
	cfg := domain.DefaultSourceHealthConfig()
	cases := []struct {
		name         string
		prev         domain.SourceHealth
		obs          domain.SourceObservation
		want         domain.SourceStatus
		wantEmpty    int
		wantUpstream *time.Time
		wantErrKey   string
	}{
		{
			name: "ok：窗口内有新数据", obs: domain.SourceObservation{Newest: sourceNow.Add(-10 * time.Minute), Rows: 5},
			want: domain.SourceStatusOK, wantEmpty: 0, wantUpstream: instant(10 * time.Minute),
		},
		{
			name: "stale：有数据但滞后超过阈值", obs: domain.SourceObservation{Newest: sourceNow.Add(-7 * time.Hour), Rows: 3},
			want: domain.SourceStatusStale, wantEmpty: 0, wantUpstream: instant(7 * time.Hour), wantErrKey: "滞后",
		},
		{
			name: "stale：连续空窗口达阈值",
			prev: domain.SourceHealth{Platform: "ATCODER", Status: domain.SourceStatusOK, LastUpstreamAt: instant(1 * time.Hour), ConsecutiveEmpty: 2},
			obs:  domain.SourceObservation{}, want: domain.SourceStatusStale, wantEmpty: 3, wantUpstream: instant(1 * time.Hour), wantErrKey: "空窗口",
		},
		{
			name: "unknown：探测失败（保留上次的观测与空窗口计数）",
			prev: domain.SourceHealth{Platform: "ATCODER", Status: domain.SourceStatusOK, LastUpstreamAt: instant(1 * time.Hour), ConsecutiveEmpty: 1},
			obs:  domain.SourceObservation{Failure: "上游探测失败。"}, want: domain.SourceStatusUnknown, wantEmpty: 1,
			wantUpstream: instant(1 * time.Hour), wantErrKey: "探测失败",
		},
		{
			name: "空窗口但阈值内、且确认过上游 → 仍 ok",
			prev: domain.SourceHealth{Platform: "ATCODER", Status: domain.SourceStatusOK, LastUpstreamAt: instant(1 * time.Hour)},
			obs:  domain.SourceObservation{}, want: domain.SourceStatusOK, wantEmpty: 1, wantUpstream: instant(1 * time.Hour),
		},
		{
			name: "从未观测到数据 → unknown（不能冒充 ok）", obs: domain.SourceObservation{},
			want: domain.SourceStatusUnknown, wantEmpty: 1,
		},
		{
			name: "空窗口后既有最新数据也滞后 → stale",
			prev: domain.SourceHealth{Platform: "ATCODER", Status: domain.SourceStatusOK, LastUpstreamAt: instant(7 * time.Hour)},
			obs:  domain.SourceObservation{}, want: domain.SourceStatusStale, wantEmpty: 1,
			wantUpstream: instant(7 * time.Hour), wantErrKey: "滞后",
		},
		{
			name: "有数据即清零连续空计数",
			prev: domain.SourceHealth{Platform: "ATCODER", Status: domain.SourceStatusStale, LastUpstreamAt: instant(9 * time.Hour), ConsecutiveEmpty: 4},
			obs:  domain.SourceObservation{Newest: sourceNow.Add(-2 * time.Minute), Rows: 1},
			want: domain.SourceStatusOK, wantEmpty: 0, wantUpstream: instant(2 * time.Minute),
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			next := domain.EvaluateSourceHealth(testCase.prev, testCase.obs, sourceNow, cfg)
			if next.Status != testCase.want || next.ConsecutiveEmpty != testCase.wantEmpty {
				t.Fatalf("status/empty = %q/%d, want %q/%d", next.Status, next.ConsecutiveEmpty, testCase.want, testCase.wantEmpty)
			}
			assertInstant(t, "last_upstream_at", next.LastUpstreamAt, testCase.wantUpstream)
			if testCase.wantErrKey == "" {
				if next.LastError != nil {
					t.Fatalf("last_error = %q, want nil", *next.LastError)
				}
			} else if next.LastError == nil || !strings.Contains(*next.LastError, testCase.wantErrKey) {
				t.Fatalf("last_error = %v, want containing %q", next.LastError, testCase.wantErrKey)
			}
			if next.CheckedAt == nil || !next.CheckedAt.Equal(sourceNow) {
				t.Fatalf("checked_at = %v, want %v", next.CheckedAt, sourceNow)
			}
			if next.Platform != testCase.prev.Platform {
				t.Fatalf("platform = %q, want %q", next.Platform, testCase.prev.Platform)
			}
		})
	}
}

func TestEvaluateSourceHealthThresholdsAreConfigurable(t *testing.T) {
	short := domain.SourceHealthConfig{Window: 2 * time.Hour, LagThreshold: 30 * time.Minute, EmptyThreshold: 2, ProbeInterval: time.Hour}
	long := domain.SourceHealthConfig{Window: 2 * time.Hour, LagThreshold: 24 * time.Hour, EmptyThreshold: 10, ProbeInterval: time.Hour}
	prev := domain.SourceHealth{Platform: "ATCODER", Status: domain.SourceStatusOK, LastUpstreamAt: instant(1 * time.Hour), ConsecutiveEmpty: 1}
	observation := domain.SourceObservation{Newest: sourceNow.Add(-1 * time.Hour), Rows: 1}
	checks := []struct {
		name string
		cfg  domain.SourceHealthConfig
		obs  domain.SourceObservation
		want domain.SourceStatus
	}{
		{"short lag threshold", short, observation, domain.SourceStatusStale},
		{"short empty threshold", short, domain.SourceObservation{}, domain.SourceStatusStale},
		{"long lag threshold", long, observation, domain.SourceStatusOK},
		{"long empty threshold", long, domain.SourceObservation{}, domain.SourceStatusOK},
	}
	for _, check := range checks {
		if got := domain.EvaluateSourceHealth(prev, check.obs, sourceNow, check.cfg); got.Status != check.want {
			t.Fatalf("%s: status = %q, want %q", check.name, got.Status, check.want)
		}
	}
}

// TestEvaluateSourceHealthEmptyStreakFromNoObservation covers 线上事故口径：镜像停更后
// 一直返回 200 + []，而且从未观测到过数据；未达阈值前 unknown，达阈值才 stale。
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
			t.Fatalf("round %d: checked_at = %v, want %v", round, next.CheckedAt, now)
		}
		if next.LastUpstreamAt != nil {
			t.Fatalf("round %d: last_upstream_at = %v, want nil", round, next.LastUpstreamAt)
		}
		if round < cfg.EmptyThreshold {
			if next.Status != domain.SourceStatusUnknown || next.LastError != nil {
				t.Fatalf("round %d: status/error = %q/%v, want unknown/nil", round, next.Status, next.LastError)
			}
			prev = next
			continue
		}
		if next.Status != domain.SourceStatusStale {
			t.Fatalf("round %d: status = %q, want stale", round, next.Status)
		}
		if next.LastError == nil || !strings.Contains(*next.LastError, "至今未观测到上游数据") {
			t.Fatalf("round %d: last_error = %v, want never-observed reason", round, next.LastError)
		}
	}
}

// TestEvaluateSourceHealthFailureStreakReachesStale covers 探测失败达阈值才升 stale。
func TestEvaluateSourceHealthFailureStreakReachesStale(t *testing.T) {
	cfg := domain.DefaultSourceHealthConfig()
	lastData := instant(2 * time.Hour)
	state := domain.SourceHealth{Platform: "ATCODER", Status: domain.SourceStatusOK, LastUpstreamAt: lastData}
	for round := 1; round <= cfg.FailureThreshold; round++ {
		next := domain.EvaluateSourceHealth(state, domain.SourceObservation{Failure: "上游探测超时。"}, sourceNow, cfg)
		if next.ConsecutiveFailed != round {
			t.Fatalf("round %d: consecutive_failed = %d, want %d", round, next.ConsecutiveFailed, round)
		}
		if next.CheckedAt == nil || !next.CheckedAt.Equal(sourceNow) || next.LastError == nil {
			t.Fatalf("round %d: checked_at/last_error not recorded: %+v", round, next)
		}
		if next.LastUpstreamAt == nil || !next.LastUpstreamAt.Equal(*lastData) {
			t.Fatalf("round %d: last_upstream_at = %v, want %v", round, next.LastUpstreamAt, lastData)
		}
		state = next
		if round < cfg.FailureThreshold {
			if next.Status != domain.SourceStatusUnknown {
				t.Fatalf("round %d: status = %q, want unknown", round, next.Status)
			}
			continue
		}
		if next.Status != domain.SourceStatusStale || !strings.Contains(*next.LastError, "上次有数据：") {
			t.Fatalf("round %d: stale/error = %q/%q, want stale with last-data instant", round, next.Status, *next.LastError)
		}
	}
	// 探通一次（哪怕窗口为空）就清零失败计数。
	if recovered := domain.EvaluateSourceHealth(state, domain.SourceObservation{}, sourceNow, cfg); recovered.ConsecutiveFailed != 0 {
		t.Fatalf("consecutive_failed = %d after reachable probe, want 0", recovered.ConsecutiveFailed)
	}
}

func TestProbeDueThrottles(t *testing.T) {
	cfg := domain.DefaultSourceHealthConfig()
	if !(domain.SourceHealth{}).ProbeDue(sourceNow, cfg) {
		t.Fatal("never-probed source must be due")
	}
	checked := sourceNow.Add(-30 * time.Minute)
	if (domain.SourceHealth{CheckedAt: &checked}).ProbeDue(sourceNow, cfg) {
		t.Fatal("probe 30m ago must stay inside the 1h interval")
	}
	checked = sourceNow.Add(-90 * time.Minute)
	if !(domain.SourceHealth{CheckedAt: &checked}).ProbeDue(sourceNow, cfg) {
		t.Fatal("probe 90m ago must be due again")
	}
	always := domain.SourceHealthConfig{Window: time.Hour, LagThreshold: time.Hour, EmptyThreshold: 1, ProbeInterval: time.Nanosecond}
	momentsAgo := sourceNow.Add(-time.Millisecond)
	if !(domain.SourceHealth{CheckedAt: &momentsAgo}).ProbeDue(sourceNow, always) {
		t.Fatal("explicit tiny ProbeInterval must mean probe on every call")
	}
}

func TestNormalizeFillsDefaults(t *testing.T) {
	if cfg, defaults := (domain.SourceHealthConfig{}).Normalize(), domain.DefaultSourceHealthConfig(); cfg != defaults {
		t.Fatalf("Normalize() = %+v, want %+v", cfg, defaults)
	}
	custom := domain.SourceHealthConfig{Window: time.Minute, LagThreshold: time.Minute, EmptyThreshold: 7, ProbeInterval: time.Minute}.Normalize()
	if custom.EmptyThreshold != 7 || custom.ProbeInterval != time.Minute {
		t.Fatalf("Normalize() overrode configured values: %+v", custom)
	}
}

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
