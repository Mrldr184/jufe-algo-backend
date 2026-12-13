package app

// 数据源新鲜度编排（08 §2.7-8）。
//
// Check：命中缓存（checked_at 在 ProbeInterval 内）直接返回存库状态，不打上游；
// 到期才探测一次，用 domain.EvaluateSourceHealth 折叠成新状态并落库，状态真正变化时
// WARN 一次（不刷屏）。**进程内串行**：多个用户作业同轮并发时只有一个真的发请求，
// 其余读到刚写入的 checked_at 直接命中缓存——外部请求频率 = 每平台每 ProbeInterval 一次。
//
// Snapshot：只读存库状态，绝不在请求路径上探测（后台健康接口要快、要能离线）。

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"jufe-algo/internal/oji/internal/domain"
)

// SourceHealthService is the freshness use case for every server-scraped platform.
type SourceHealthService struct {
	store  SourceHealthStore
	probes SourceProbeRegistry
	clock  Clock
	logger *slog.Logger
	config domain.SourceHealthConfig
	// mu serializes in-process probes so one sync round cannot fan out N upstream calls.
	mu sync.Mutex
}

// NewSourceHealthService builds the use case; a nil logger falls back to the default.
func NewSourceHealthService(store SourceHealthStore, probes SourceProbeRegistry, clk Clock,
	logger *slog.Logger, config domain.SourceHealthConfig) *SourceHealthService {
	if logger == nil {
		logger = slog.Default()
	}
	return &SourceHealthService{store: store, probes: probes, clock: clk, logger: logger,
		config: config.Normalize()}
}

// Check returns the platform's freshness, probing upstream at most once per interval.
//
// 探测失败不返回业务错误（状态记 unknown 后继续同步）；只有状态读写失败才返回 error，
// 由调用方决定降级——闸门是附加保护，不能把整条同步链路拖死。
func (s *SourceHealthService) Check(ctx context.Context, platform string) (domain.SourceHealth, error) {
	code := strings.ToUpper(strings.TrimSpace(platform))
	s.mu.Lock()
	defer s.mu.Unlock()

	prev, existed, err := s.store.GetSourceHealth(ctx, code)
	if err != nil {
		return domain.SourceHealth{Platform: code, Status: domain.SourceStatusUnknown},
			fmt.Errorf("oji: read source health %s: %w", code, err)
	}
	prev.Platform = code
	if !existed {
		// 表里没有这一行：状态就是 unknown，不是零值 ""。
		prev.Status = domain.SourceStatusUnknown
	}
	now := s.clock.Now().UTC()
	if !prev.ProbeDue(now, s.config) {
		return prev, nil // 缓存命中：本轮不再请求上游
	}
	probe, ok := s.probes.Lookup(code)
	if !ok {
		return prev, nil // 该平台没有接线探测：状态保持 unknown，不伪造 ok
	}
	next := domain.EvaluateSourceHealth(prev, s.observe(ctx, probe, now), now, s.config)
	if err := s.store.UpsertSourceHealth(ctx, next); err != nil {
		return next, fmt.Errorf("oji: write source health %s: %w", code, err)
	}
	s.logTransition(ctx, prev, existed, next)
	return next, nil
}

// Snapshot returns one reading per wired platform (unknown before the first probe).
func (s *SourceHealthService) Snapshot(ctx context.Context) ([]domain.SourceHealth, error) {
	stored, err := s.store.ListSourceHealth(ctx)
	if err != nil {
		return nil, fmt.Errorf("oji: list source health: %w", err)
	}
	byPlatform := make(map[string]domain.SourceHealth, len(stored))
	for _, row := range stored {
		byPlatform[row.Platform] = row
	}
	out := make([]domain.SourceHealth, 0, len(s.probes))
	for _, platform := range s.probes.Platforms() {
		row, ok := byPlatform[platform]
		if !ok {
			row = domain.SourceHealth{Platform: platform, Status: domain.SourceStatusUnknown}
		}
		out = append(out, row)
	}
	return out, nil
}

// observe runs one upstream probe and translates its error into a sanitized observation.
func (s *SourceHealthService) observe(ctx context.Context, probe SourceProbe, now time.Time) domain.SourceObservation {
	newest, rows, err := probe.ProbeNewestSince(ctx, now.Add(-s.config.Window))
	if err != nil {
		// 详细错误只进日志（定位用）；落库/接口只放固定文案（08 §2.7-5）。
		s.logger.WarnContext(ctx, "oji: source probe failed", "platform", probe.Platform(), "error", err)
		return domain.SourceObservation{Failure: sourceProbeFailure(err)}
	}
	return domain.SourceObservation{Newest: newest, Rows: rows}
}

// logTransition WARNs once per real status change (a first write is not a change).
func (s *SourceHealthService) logTransition(ctx context.Context, prev domain.SourceHealth,
	existed bool, next domain.SourceHealth) {
	if !existed || prev.Status == next.Status {
		return
	}
	attrs := []any{"platform", next.Platform, "from", string(prev.Status), "to", string(next.Status),
		"consecutive_empty", next.ConsecutiveEmpty}
	if next.LastUpstreamAt != nil {
		attrs = append(attrs, "last_upstream_at", *next.LastUpstreamAt)
	}
	if next.Status == domain.SourceStatusStale {
		s.logger.WarnContext(ctx, "oji: upstream data source is stale", attrs...)
		return
	}
	s.logger.WarnContext(ctx, "oji: upstream data source recovered", attrs...)
}

// sourceProbeFailure maps a probe error onto a fixed, sanitized message.
func sourceProbeFailure(err error) string {
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		return "上游探测超时。"
	case errors.Is(err, context.Canceled):
		return "上游探测被取消。"
	default:
		return "上游探测失败。"
	}
}
