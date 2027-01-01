package app

// 平台赛历抓取用例（W3c-10 / 《数据从哪里来》）。
//
// 口径沿用旧 v1 的事实（《数据从哪里来》、15 §7）：
//   - 单轮 45s、单平台 20s 预算：某平台慢/挂住不能吃掉整轮；
//   - 单平台失败只记日志并保留旧数据，绝不影响其它平台；
//   - **只 upsert 不删**：过期赛程行保留，历史赛程不会因为一次抓取失败而消失；
//   - 每个平台每轮只发 1 个请求、不并发、失败不原地重试（重试交给下一轮周期作业）。

import (
	"context"
	"log/slog"
	"math"
	"strings"
	"time"

	ojdataapp "jufe-algo/internal/ojdata/app"
	"jufe-algo/internal/oji/internal/calendar"

	"jufe-algo/internal/platform/clock"
)

const (
	// CalendarRoundBudget bounds one fetch round (legacy v1: 45s).
	CalendarRoundBudget = 45 * time.Second
	// CalendarPlatformBudget bounds one platform inside a round (legacy v1: 20s).
	CalendarPlatformBudget = 20 * time.Second
	// calendarDefaultKind is the stored kind for rows whose fetcher sets none.
	// The legacy task wrote "other"; ojdata.contest_calendar.kind defaults to ''.
	calendarDefaultKind = "other"
)

// CalendarSync fetches platform calendars and upserts them.
type CalendarSync struct {
	fetchers []CalendarFetcher
	sink     CalendarSink
	clock    clock.Clock
	logger   *slog.Logger
}

// NewCalendarSync builds the calendar use case.
func NewCalendarSync(fetchers []CalendarFetcher, sink CalendarSink, clock clock.Clock, logger *slog.Logger) *CalendarSync {
	if logger == nil {
		logger = slog.Default()
	}
	return &CalendarSync{fetchers: fetchers, sink: sink, clock: clock, logger: logger}
}

// Run fetches every registered platform (one full round).
func (c *CalendarSync) Run(ctx context.Context) error { return c.RunPlatforms(ctx, nil) }

// RunPlatforms fetches the named platforms (nil/empty = every platform).
//
// It never returns an error for a platform failure: the round is best-effort and the
// next periodic run retries it, which is what keeps a flaky upstream from filling
// River's retry queue (《数据从哪里来》 失败保留旧数据).
func (c *CalendarSync) RunPlatforms(ctx context.Context, platforms []string) error {
	if c.sink == nil || len(c.fetchers) == 0 {
		return nil
	}
	wanted := platformSet(platforms)
	roundCtx, cancel := context.WithTimeout(ctx, CalendarRoundBudget)
	defer cancel()
	for _, fetcher := range c.fetchers {
		platform := strings.ToUpper(strings.TrimSpace(fetcher.Platform()))
		if len(wanted) > 0 && !wanted[platform] {
			continue
		}
		c.syncOne(roundCtx, fetcher, platform)
	}
	return nil
}

// syncOne fetches and upserts one platform inside its own budget.
func (c *CalendarSync) syncOne(ctx context.Context, fetcher CalendarFetcher, platform string) {
	platformCtx, cancel := context.WithTimeout(ctx, CalendarPlatformBudget)
	contests, err := fetcher.Fetch(platformCtx)
	cancel()
	if err != nil {
		c.logger.WarnContext(ctx, "oji: calendar fetch failed", "platform", platform, "error", err)
		return
	}
	entries := toCalendarEntries(platform, contests, c.clock.Now())
	if len(entries) == 0 {
		c.logger.InfoContext(ctx, "oji: calendar empty", "platform", platform)
		return
	}
	if upsertErr := c.sink.UpsertCalendar(ctx, entries); upsertErr != nil {
		c.logger.WarnContext(ctx, "oji: calendar upsert failed", "platform", platform,
			"count", len(entries), "error", upsertErr)
		return
	}
	c.logger.InfoContext(ctx, "oji: calendar synced", "platform", platform, "count", len(entries))
}

// platformSet builds the platform filter (empty = all).
func platformSet(platforms []string) map[string]bool {
	if len(platforms) == 0 {
		return nil
	}
	set := make(map[string]bool, len(platforms))
	for _, platform := range platforms {
		trimmed := strings.ToUpper(strings.TrimSpace(platform))
		if trimmed != "" {
			set[trimmed] = true
		}
	}
	return set
}

// toCalendarEntries maps fetcher rows onto OJD's upsert contract.
// Rows without an identity or a start time are dropped (never synthesised).
func toCalendarEntries(platform string, contests []calendar.Contest, now time.Time) []ojdataapp.CalendarEntry {
	entries := make([]ojdataapp.CalendarEntry, 0, len(contests))
	for _, contest := range contests {
		externalID := strings.TrimSpace(contest.PlatformContestID)
		if externalID == "" || contest.StartAt.IsZero() {
			continue
		}
		entries = append(entries, ojdataapp.CalendarEntry{
			Platform:          platform,
			ExternalContestID: externalID,
			Title:             strings.TrimSpace(contest.Title),
			URL:               strings.TrimSpace(contest.URL),
			StartAt:           contest.StartAt.UTC(),
			DurationSeconds:   durationSeconds(contest.StartAt, contest.EndAt),
			EndAt:             contest.EndAt.UTC(),
			RuleType:          strings.TrimSpace(contest.RuleType),
			Kind:              calendarDefaultKind,
			Source:            strings.TrimSpace(contest.Source),
			LastSeenAt:        now.UTC(),
		})
	}
	return entries
}

// durationSeconds computes end-start in whole seconds, clamped to int32.
func durationSeconds(start, end time.Time) int32 {
	duration := end.Sub(start)
	if duration < 0 {
		return 0
	}
	seconds := int64(duration / time.Second)
	if seconds > math.MaxInt32 {
		return math.MaxInt32
	}
	return int32(seconds)
}
