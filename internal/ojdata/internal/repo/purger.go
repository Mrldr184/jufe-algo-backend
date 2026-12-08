package repo

// PlatformDataPurger implementation: deletes the five (user, platform) OJD
// datasets inside the caller's transaction (OJI unbind/rebind, 08 §2.6-3).

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"jufe-algo/internal/ojdata/app"
	"jufe-algo/internal/platform/tx"
)

var _ app.PlatformDataPurger = (*Repo)(nil)

// purgeStatements are executed in order inside the ambient transaction.
//
// contest_participations has no platform column: the platform comes from
// ojdata.contests (contest_id FK-less logical reference), hence the USING join.
var purgeStatements = []string{
	"DELETE FROM ojdata.submissions WHERE user_id = $1 AND platform = $2",
	"DELETE FROM ojdata.solved_problems WHERE user_id = $1 AND platform = $2",
	"DELETE FROM ojdata.platform_stats WHERE user_id = $1 AND platform = $2",
	"DELETE FROM ojdata.platform_daily_stats WHERE user_id = $1 AND platform = $2",
	`DELETE FROM ojdata.contest_participations p
USING ojdata.contests c
WHERE p.contest_id = c.id AND p.user_id = $1 AND c.platform = $2`,
}

// PurgePlatformData deletes one user's rows for one platform.
//
// It resolves the ambient transaction from ctx (platform/tx); when called
// outside a transaction it falls back to the pool, which keeps standalone
// cleanup/idempotency tests possible but loses atomicity with the caller's
// business writes — production callers MUST wrap it in db.WithTx.
//
// platform is the stored enum value (uppercase: CODEFORCES/ATCODER/...), matching
// the platform CHECK constraints in 07 §3.6; callers pass the enum they store.
//
// Every statement filters user_id AND platform, so a purge can never touch
// another user's or another platform's data. Zero rows affected is success.
func (r *Repo) PurgePlatformData(ctx context.Context, userID string, platform string) error {
	uid, err := uuid.Parse(userID)
	if err != nil {
		return fmt.Errorf("ojdata: purge user id %q: %w", userID, err)
	}
	exec := func(sql string) error {
		if ambient, ok := tx.FromContext(ctx); ok {
			_, err := ambient.Exec(ctx, sql, uid, platform)
			return err
		}
		_, err := r.pool.Exec(ctx, sql, uid, platform)
		return err
	}
	for _, statement := range purgeStatements {
		if err := exec(statement); err != nil {
			return fmt.Errorf("ojdata: purge platform data: %w", err)
		}
	}
	return nil
}
