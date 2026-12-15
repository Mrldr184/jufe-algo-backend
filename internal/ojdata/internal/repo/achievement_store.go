package repo

// AchievementStore persists ojdata.achievement_unlocks (appendix G).
//
// Raw pgx SQL lives here (like the rest of the repo adapter); the achievement
// rules themselves are pure (internal/ojdata/internal/achievement).

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"jufe-algo/internal/ojdata/internal/achievement"
)

// AchievementStore implements achievement.Store on PostgreSQL.
type AchievementStore struct {
	pool *pgxpool.Pool
	now  func() time.Time
}

// NewAchievementStore binds the store to the shared pool and an injected clock.
func NewAchievementStore(pool *pgxpool.Pool, now func() time.Time) *AchievementStore {
	if now == nil {
		now = func() time.Time { return time.Time{} }
	}
	return &AchievementStore{pool: pool, now: now}
}

var _ achievement.Store = (*AchievementStore)(nil)

// UpsertUnlocks writes unlocked badges idempotently.
//
// Persistence contract (integration tests assert exactly these rules):
//   - idempotency key: PRIMARY KEY (user_id, achievement_key); re-running the
//     evaluator never creates a second row;
//   - unlocked_at: FIRST write wins (ON CONFLICT uses LEAST(existing, excluded)),
//     so recomputation cannot rewrite the display time of an old unlock;
//   - progress: GREATEST(existing, excluded) — progress only grows; recomputes
//     or threshold changes never shrink shown progress;
//   - rule_version: overwritten with the evaluating rule set (latest wins) so
//     "which rules produced this row last" is answerable; historical versions are
//     intentionally not kept (appendix 《成就规则目录》);
//   - source: set on INSERT only; the ON CONFLICT branch does not touch it, so an
//     ADMIN/BACKFILL grant keeps its source across recomputation;
//   - computed_at: overwritten on every run (last-evaluated marker).
//
// All rows of one call are written in a single transaction.
func (s *AchievementStore) UpsertUnlocks(ctx context.Context, userID string, unlocks []achievement.Unlock) error {
	if len(unlocks) == 0 {
		return nil
	}
	id, err := uuid.Parse(userID)
	if err != nil {
		return fmt.Errorf("ojdata: achievement user id %q: %w", userID, err)
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("ojdata: begin achievement upsert: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	const query = `
INSERT INTO ojdata.achievement_unlocks
  (user_id, achievement_key, rule_version, unlocked_at, progress, source, computed_at)
VALUES ($1, $2, $3, $4, $5, $6, $7)
ON CONFLICT (user_id, achievement_key) DO UPDATE
SET rule_version = EXCLUDED.rule_version,
    progress = GREATEST(ojdata.achievement_unlocks.progress, EXCLUDED.progress),
    unlocked_at = LEAST(ojdata.achievement_unlocks.unlocked_at, EXCLUDED.unlocked_at),
    computed_at = EXCLUDED.computed_at`
	for _, unlock := range unlocks {
		source := unlock.Source
		if source == "" {
			source = "ALGO"
		}
		unlockedAt := unlock.UnlockedAt
		if unlockedAt.IsZero() {
			unlockedAt = s.now()
		}
		computedAt := unlock.ComputedAt
		if computedAt.IsZero() {
			computedAt = unlockedAt
		}
		if _, err := tx.Exec(ctx, query, id, unlock.Key, unlock.RuleVersion,
			unlockedAt, unlock.Progress, source, computedAt); err != nil {
			return fmt.Errorf("ojdata: upsert achievement %q: %w", unlock.Key, err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("ojdata: commit achievement upsert: %w", err)
	}
	return nil
}

// ListUnlocks returns the user's unlocked badges.
func (s *AchievementStore) ListUnlocks(ctx context.Context, userID string) ([]achievement.Unlock, error) {
	id, err := uuid.Parse(userID)
	if err != nil {
		return nil, fmt.Errorf("ojdata: achievement user id %q: %w", userID, err)
	}
	const query = `
SELECT achievement_key, rule_version, progress, source, unlocked_at, computed_at
FROM ojdata.achievement_unlocks
WHERE user_id = $1
ORDER BY achievement_key`
	rows, err := s.pool.Query(ctx, query, id)
	if err != nil {
		return nil, fmt.Errorf("ojdata: list achievement unlocks: %w", err)
	}
	defer rows.Close()
	var out []achievement.Unlock
	for rows.Next() {
		var unlock achievement.Unlock
		if err := rows.Scan(&unlock.Key, &unlock.RuleVersion, &unlock.Progress,
			&unlock.Source, &unlock.UnlockedAt, &unlock.ComputedAt); err != nil {
			return nil, fmt.Errorf("ojdata: scan achievement unlock: %w", err)
		}
		out = append(out, unlock)
	}
	return out, rows.Err()
}
