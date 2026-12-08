package repo

// UserDataPurger implementation: account-deletion cleanup (08 §2.18 / 06 W2-07).
//
// Unlike PlatformDataPurger (OJI unbind, one platform), this deletes ALL of a
// user's OJD rows, including the user-scoped read-model tables. It runs inside the
// caller's IAM deletion transaction via queriesFor(ctx), so a rollback restores
// everything and a retry is a harmless no-op.

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"jufe-algo/internal/ojdata/app"
)

var _ app.UserDataPurger = (*Repo)(nil)

// DeleteUserData removes every OJD row of one user inside the ambient transaction.
//
// Every statement filters user_id only, so other users' rows are untouched. There
// are no foreign keys between these tables, so the order is irrelevant; deleting
// zero rows is success (idempotent account deletion).
func (r *Repo) DeleteUserData(ctx context.Context, userID string) error {
	uid, err := uuid.Parse(userID)
	if err != nil {
		return fmt.Errorf("ojdata: purge user id %q: %w", userID, err)
	}
	queries := r.queriesFor(ctx)
	steps := []struct {
		table string
		run   func() error
	}{
		{"submissions", func() error { return queries.DeleteSubmissionsByUser(ctx, uid) }},
		{"solved_problems", func() error { return queries.DeleteSolvedProblemsByUser(ctx, uid) }},
		{"platform_stats", func() error { return queries.DeletePlatformStatsByUser(ctx, uid) }},
		{"platform_daily_stats", func() error { return queries.DeletePlatformDailyStatsByUser(ctx, uid) }},
		{"contest_participations", func() error { return queries.DeleteContestParticipationsByUser(ctx, uid) }},
		{"achievement_unlocks", func() error { return queries.DeleteAchievementUnlocksByUser(ctx, uid) }},
	}
	for _, step := range steps {
		if err := step.run(); err != nil {
			return fmt.Errorf("ojdata: delete user %s: %w", step.table, err)
		}
	}
	return nil
}
