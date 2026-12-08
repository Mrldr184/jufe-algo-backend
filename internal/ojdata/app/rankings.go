package app

// Ranking snapshots: read through the read-model snapshot; a missing/expired
// snapshot is rebuilt synchronously once (cache loss must be recoverable) and the
// River worker refreshes every scope/period on a timer (08 §1, ADR-012).

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"jufe-algo/internal/ojdata/internal/domain"
	"jufe-algo/internal/platform/ids"
	"jufe-algo/internal/platform/problem"
)

// SnapshotTTL is the read-model snapshot lifetime (07 §6: 60s refresh, retain a
// couple of rounds; 2 minutes keeps the last round readable while the next runs).
const SnapshotTTL = 2 * time.Minute

// RankingService reads rankings and rebuilds snapshots.
type RankingService struct {
	repo RankingRepo
	tx   TxRunner
	ids  *ids.Generator
	log  *slog.Logger
	now  func() time.Time
}

// NewRankingService builds the rankings use case.
func NewRankingService(repo RankingRepo, tx TxRunner, idGen *ids.Generator, clock Clock, log *slog.Logger) *RankingService {
	if log == nil {
		log = slog.Default()
	}
	return &RankingService{repo: repo, tx: tx, ids: idGen, log: log, now: clock.Now}
}

// RankingQuery is the validated read request.
type RankingQuery struct {
	Scope   string
	ScopeID string
	Period  string
	Limit   int
	After   int
}

// Get returns one keyset page from the newest valid snapshot.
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
	if query.Limit <= 0 || query.Limit > 100 {
		query.Limit = 20
	}
	snapshot, err := s.latest(ctx, scope, query.ScopeID, period)
	if err != nil {
		return RankingPage{}, err
	}
	if snapshot == nil {
		// Cache loss: rebuild this one scope synchronously (bounded work).
		if err := s.refreshOne(ctx, scope, query.ScopeID, period, s.now()); err != nil {
			return RankingPage{}, err
		}
		if snapshot, err = s.latest(ctx, scope, query.ScopeID, period); err != nil {
			return RankingPage{}, err
		}
		if snapshot == nil {
			return RankingPage{}, problem.ErrInternal("排行榜快照生成失败。")
		}
	}
	rows, err := s.repo.ListRankingEntries(ctx, snapshot.ID, query.After, query.Limit)
	if err != nil {
		return RankingPage{}, err
	}
	return RankingPage{Items: rows, GeneratedAt: snapshot.GeneratedAt, ExpiresAt: snapshot.ExpiresAt}, nil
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
		if err := s.repo.DeleteSnapshotsForScope(txCtx, scope, scopeID, period); err != nil {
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
