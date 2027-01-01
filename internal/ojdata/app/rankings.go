package app

// Ranking snapshots: read through the read-model snapshot; a missing/expired
// snapshot is rebuilt synchronously once (cache loss must be recoverable) and the
// River worker refreshes every scope/period on a timer (《统计怎么算》, ADR-012).

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"jufe-algo/internal/ojdata/internal/domain"
	"jufe-algo/internal/platform/ids"
	"jufe-algo/internal/platform/problem"

	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/tx"
)

// SnapshotTTL is the read-model snapshot lifetime (《数据长什么样》: 60s refresh, retain a
// couple of rounds; 2 minutes keeps the last round readable while the next runs).
const SnapshotTTL = 2 * time.Minute

// RankingService reads rankings and rebuilds snapshots.
type RankingService struct {
	repo RankingRepo
	tx   tx.Runner
	ids  *ids.Generator
	log  *slog.Logger
	now  func() time.Time
}

// NewRankingService builds the rankings use case.
func NewRankingService(repo RankingRepo, tx tx.Runner, idGen *ids.Generator, clock clock.Clock, log *slog.Logger) *RankingService {
	if log == nil {
		log = slog.Default()
	}
	return &RankingService{repo: repo, tx: tx, ids: idGen, log: log, now: clock.Now}
}

// RankingCursor is the decoded continuation key: it pins the page to the
// snapshot it was minted from plus the last rank already returned (ADR-012).
//
// Without the snapshot the next request would read whatever snapshot the 60s
// refresh produced in the meantime, so a page boundary that moved would skip or
// repeat rows; with it, the window is immutable until the snapshot is cleaned.
type RankingCursor struct {
	SnapshotID string
	AfterRank  int
}

// RankingQuery is the validated read request.
type RankingQuery struct {
	Scope   string
	ScopeID string
	Period  string
	Limit   int
	// Cursor is nil on the first page (read the newest snapshot).
	Cursor *RankingCursor
}

// Get returns one keyset page of the snapshot the cursor pins, or of the newest
// valid snapshot when the request carries no cursor.
func (s *RankingService) Get(ctx context.Context, principal Principal, query RankingQuery) (RankingPage, error) {
	if principal.UserID == "" {
		return RankingPage{}, problem.ErrUnauthenticated("请先登录。")
	}
	scope := strings.ToUpper(strings.TrimSpace(query.Scope))
	period := strings.ToUpper(strings.TrimSpace(query.Period))
	if scope == "" {
		scope = "GLOBAL"
	}
	if period == "" {
		period = "CAREER"
	}
	if err := domain.ValidateRankingScope(scope, query.ScopeID); err != nil {
		return RankingPage{}, err
	}
	if !domain.ValidRankingPeriod(period) {
		return RankingPage{}, problem.ErrInvalid("period 必须是 CAREER/WEEK。")
	}
	if query.Limit < 1 || query.Limit > 100 {
		return RankingPage{}, problem.ErrInvalid("limit 必须在 1..100 之间。")
	}
	var snapshot *Snapshot
	var err error
	if query.Cursor != nil {
		snapshot, err = s.pinned(ctx, scope, query.ScopeID, period, *query.Cursor)
	} else {
		snapshot, err = s.openingSnapshot(ctx, scope, query.ScopeID, period)
	}
	if err != nil {
		return RankingPage{}, err
	}
	myRank, err := s.repo.GetRankingEntry(ctx, snapshot.ID, principal.UserID)
	if err != nil {
		return RankingPage{}, err
	}
	afterRank := 0
	if query.Cursor != nil {
		afterRank = query.Cursor.AfterRank
	}
	rows, err := s.repo.ListRankingEntries(ctx, snapshot.ID, afterRank, query.Limit)
	if err != nil {
		return RankingPage{}, err
	}
	total, err := s.repo.CountRankingEntries(ctx, snapshot.ID)
	if err != nil {
		return RankingPage{}, err
	}
	return RankingPage{Items: rows, GeneratedAt: snapshot.GeneratedAt, ExpiresAt: snapshot.ExpiresAt,
		SnapshotID: snapshot.ID, Total: total, MyRank: myRank}, nil
}

// openingSnapshot returns the newest unexpired snapshot, rebuilding one
// synchronously on cache loss (bounded work; ADR-012).
func (s *RankingService) openingSnapshot(ctx context.Context, scope, scopeID, period string) (*Snapshot, error) {
	snapshot, err := s.latest(ctx, scope, scopeID, period)
	if err != nil {
		return nil, err
	}
	if snapshot != nil {
		return snapshot, nil
	}
	if err := s.refreshOne(ctx, scope, scopeID, period, s.now()); err != nil {
		return nil, err
	}
	if snapshot, err = s.latest(ctx, scope, scopeID, period); err != nil {
		return nil, err
	}
	if snapshot == nil {
		return nil, problem.ErrInternal("排行榜快照生成失败。")
	}
	return snapshot, nil
}

// pinned returns the snapshot a cursor was minted from. A cleaned-up snapshot or
// a cursor reused under different filters is a client-input problem (400), never
// a silent re-read of the newest snapshot: that is what made pages skip/repeat.
func (s *RankingService) pinned(ctx context.Context, scope, scopeID, period string, cursor RankingCursor) (*Snapshot, error) {
	snapshot, err := s.repo.GetSnapshotByID(ctx, cursor.SnapshotID)
	if err != nil {
		return nil, err
	}
	if snapshot == nil {
		return nil, problem.ErrInvalid("参数 cursor 已失效（榜单已刷新），请从第一页重新浏览。")
	}
	if !snapshotMatches(snapshot, scope, scopeID, period) {
		return nil, problem.ErrInvalid("参数 cursor 与当前 scope/period 不匹配。")
	}
	return snapshot, nil
}

// snapshotMatches reports whether the snapshot belongs to the requested filters.
func snapshotMatches(snapshot *Snapshot, scope, scopeID, period string) bool {
	if !strings.EqualFold(snapshot.ScopeType, scope) || !strings.EqualFold(snapshot.Period, period) {
		return false
	}
	scopeOfSnapshot := ""
	if snapshot.ScopeID != nil {
		scopeOfSnapshot = *snapshot.ScopeID
	}
	return strings.EqualFold(scopeOfSnapshot, scopeID)
}

// latest returns the newest unexpired snapshot, or nil.
func (s *RankingService) latest(ctx context.Context, scope, scopeID, period string) (*Snapshot, error) {
	return s.repo.GetLatestSnapshot(ctx, scope, scopeID, period, s.now())
}

// RefreshAll rebuilds every scope/period snapshot and cleans expired rows.
//
// This is the River periodic job body: idempotent by construction (each target is
// delete+rebuild inside one transaction) and safe to retry.
func (s *RankingService) RefreshAll(ctx context.Context) error {
	now := s.now()
	if err := s.refreshOne(ctx, "GLOBAL", "", "CAREER", now); err != nil {
		return err
	}
	if err := s.refreshOne(ctx, "GLOBAL", "", "WEEK", now); err != nil {
		return err
	}
	classIDs, err := s.repo.ListActiveClassIDs(ctx)
	if err != nil {
		return err
	}
	for _, classID := range classIDs {
		for _, period := range []string{"CAREER", "WEEK"} {
			if err := s.refreshOne(ctx, "CLASS", classID, period, now); err != nil {
				return err
			}
		}
	}
	teamIDs, err := s.repo.ListActiveTeamIDs(ctx)
	if err != nil {
		return err
	}
	for _, teamID := range teamIDs {
		for _, period := range []string{"CAREER", "WEEK"} {
			if err := s.refreshOne(ctx, "TEAM", teamID, period, now); err != nil {
				return err
			}
		}
	}
	return s.repo.DeleteExpiredSnapshots(ctx, now)
}

// refreshOne rebuilds one snapshot inside a single transaction.
func (s *RankingService) refreshOne(ctx context.Context, scope, scopeID, period string, now time.Time) error {
	rows, err := s.build(ctx, scope, scopeID, period, now)
	if err != nil {
		return err
	}
	snapshotID, err := s.ids.New()
	if err != nil {
		return fmt.Errorf("ranking: snapshot id: %w", err)
	}
	snapshot := Snapshot{ID: snapshotID.String(), ScopeType: scope, Period: period,
		GeneratedAt: now, ExpiresAt: now.Add(SnapshotTTL)}
	if scopeID != "" {
		snapshot.ScopeID = &scopeID
	}
	return s.tx.WithTx(ctx, func(txCtx context.Context) error {
		// Keep the previous snapshot until it expires: a cursor minted from it
		// must stay readable for at least one refresh round (ADR-012).
		if err := s.repo.DeleteExpiredSnapshotsForScope(txCtx, scope, scopeID, period, now); err != nil {
			return err
		}
		if err := s.repo.InsertSnapshot(txCtx, snapshot); err != nil {
			return err
		}
		for rank, row := range rows {
			entry := SnapshotEntry{SnapshotID: snapshot.ID, Rank: rank + 1, UserID: row.UserID,
				Score: row.Score, WeekScore: row.WeekScore, LastSubmit: row.LastSubmit,
				Meta: RankMeta{Username: row.Username, Name: row.Name, Role: row.Role,
					ClassID: row.ClassID, ClassName: row.ClassName, TeamID: row.TeamID, TeamName: row.TeamName}}
			if err := s.repo.InsertRankingEntry(txCtx, entry); err != nil {
				return err
			}
		}
		return nil
	})
}

// build runs the full-set ranking query (ORDER BY happens in SQL, never per page).
func (s *RankingService) build(ctx context.Context, scope, scopeID, period string, now time.Time) ([]RankSourceRow, error) {
	weekStart, _ := domain.StartOfPeriod("WEEK", now)
	switch scope {
	case "CLASS":
		return s.repo.RankClass(ctx, scopeID, period, weekStart, now)
	case "TEAM":
		return s.repo.RankTeam(ctx, scopeID, period, weekStart, now)
	default:
		return s.repo.RankGlobal(ctx, period, weekStart, now)
	}
}
