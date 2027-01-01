package app

// Contests and the contest calendar (《数据从哪里来》). The site matrix
// aggregation lives in contest_aggregates.go (owned by ContestAggregateService).

import (
	"context"
	"fmt"
	"strings"
	"time"

	"jufe-algo/internal/ojdata/internal/domain"
	"jufe-algo/internal/platform/problem"

	"jufe-algo/internal/platform/clock"
)

// ContestService serves the contests list and the contest calendar.
type ContestService struct {
	contests ContestRepo
	calendar CalendarRepo
	now      func() time.Time
}

// NewContestService builds the contest/calendar use case.
func NewContestService(contests ContestRepo, calendar CalendarRepo, clock clock.Clock) *ContestService {
	return &ContestService{contests: contests, calendar: calendar, now: clock.Now}
}

// ContestItem is one API contest row (phase computed, not stored).
type ContestItem struct {
	Row   ContestRow
	Phase string
}

// ContestPage is one keyset page plus the snapshot that produced it (the next
// cursor advances within this same snapshot).
type ContestPage struct {
	Items    []ContestItem
	Snapshot time.Time
	HasMore  bool
}

// ListContests returns the user's contests in C0 order: not-finished rows
// (RUNNING/UPCOMING, end_at NULL, end_at == snapshot) first by start_at ASC,
// then finished rows by start_at DESC. A cursor reuses its snapshot for the
// bucket, phase filter and phase mapping so stage flips cannot skip or repeat rows.
func (s *ContestService) ListContests(ctx context.Context, principal Principal, query ContestQuery) (ContestPage, error) {
	query, err := NormalizeContestQuery(principal, query)
	if err != nil {
		return ContestPage{}, err
	}
	if query.After != nil && query.After.Filters != "" &&
		query.After.Filters != ContestFilterFingerprint(query) {
		return ContestPage{}, problem.ErrInvalid("参数 cursor 与筛选条件不一致。")
	}
	snapshot := s.now()
	if query.After != nil && !query.After.Snapshot.IsZero() {
		snapshot = query.After.Snapshot
	}
	snapshot = snapshot.UTC()
	limit := query.Limit
	query.Limit = limit + 1
	rows, err := s.contests.ListContests(ctx, query, snapshot)
	if err != nil {
		return ContestPage{}, err
	}
	hasMore := len(rows) > limit
	if hasMore {
		rows = rows[:limit]
	}
	items := make([]ContestItem, 0, len(rows))
	for _, row := range rows {
		items = append(items, ContestItem{Row: row, Phase: domain.ContestPhase(row.StartAt, row.EndAt, snapshot)})
	}
	return ContestPage{Items: items, Snapshot: snapshot, HasMore: hasMore}, nil
}

// Calendar page bounds mirrored by the OpenAPI contract (limit 1..200, default 50).
const (
	CalendarDefaultLimit = 50
	CalendarMaxLimit     = 200
)

// CalendarQueryView is the validated calendar request.
type CalendarQueryView struct {
	From     time.Time
	To       time.Time
	Platform string
	Phase    string
	Limit    int
	After    *CalendarCursor
}

// CalendarPage is one keyset page (newest rows retained, never deleted).
type CalendarPage struct {
	Items    []CalendarEntry
	Snapshot time.Time
	HasMore  bool
}

// ListCalendar returns the calendar between from/to in C0 order (same bucket
// shape as ListContests; ties break by platform, external id in the same
// direction). The snapshot, not the current clock, drives a continuation page.
// A zero Limit means the default; an out-of-range one is 400, never clamped.
func (s *ContestService) ListCalendar(ctx context.Context, principal Principal, view CalendarQueryView) (CalendarPage, error) {
	if principal.UserID == "" {
		return CalendarPage{}, problem.ErrUnauthenticated("请先登录。")
	}
	snapshot := s.now()
	if view.After != nil && !view.After.Snapshot.IsZero() {
		snapshot = view.After.Snapshot
	}
	snapshot = snapshot.UTC()
	from := view.From
	if from.IsZero() {
		from = snapshot.Add(-7 * 24 * time.Hour)
	}
	to := view.To
	if to.IsZero() {
		to = snapshot.Add(30 * 24 * time.Hour)
	}
	if to.Before(from) {
		return CalendarPage{}, problem.ErrInvalid("区间非法：to 必须不早于 from。")
	}
	if view.Phase != "" && !domain.ValidPhase(view.Phase) {
		return CalendarPage{}, problem.ErrInvalid("phase 必须是 UPCOMING/RUNNING/FINISHED。")
	}
	limit := view.Limit
	if limit == 0 {
		limit = CalendarDefaultLimit
	}
	if limit < 1 || limit > CalendarMaxLimit {
		return CalendarPage{}, problem.ErrInvalid(fmt.Sprintf("limit 必须在 1..%d 之间。", CalendarMaxLimit))
	}
	entries, err := s.calendar.ListCalendar(ctx, CalendarQuery{
		From: from, To: to, Platform: strings.ToUpper(view.Platform),
		Phase: strings.ToUpper(view.Phase), After: view.After, Limit: limit + 1,
	}, snapshot)
	if err != nil {
		return CalendarPage{}, err
	}
	hasMore := len(entries) > limit
	if hasMore {
		entries = entries[:limit]
	}
	return CalendarPage{Items: entries, Snapshot: snapshot, HasMore: hasMore}, nil
}

// UpsertCalendar upserts fetched calendar rows; it never deletes (《数据从哪里来》:
// 旧赛程保留 is a business requirement, so add is safe by design).
func (s *ContestService) UpsertCalendar(ctx context.Context, entries []CalendarEntry) error {
	now := s.now()
	for _, entry := range entries {
		if err := s.calendar.UpsertCalendarEntry(ctx, entry, now); err != nil {
			return err
		}
	}
	return nil
}
