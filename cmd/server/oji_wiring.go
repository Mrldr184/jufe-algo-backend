package main

// OJI wiring: binding module construction and the role adapter it needs.
//
// The binding slice owns the oj schema writes for platform accounts; the sync-job slice
// (River) is wired separately in oji_river.go by its own owner.

import (
	"context"
	"log/slog"

	"jufe-algo/internal/iam"
	iamapp "jufe-algo/internal/iam/app"
	"jufe-algo/internal/oji"
	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/db"
	"jufe-algo/internal/platform/problem"
	"jufe-algo/internal/platform/session"
)

// iamRoleReader adapts IAM's profile lookup to OJI's narrow role port.
type iamRoleReader struct {
	profile *iamapp.ProfileService
}

// Principal resolves the caller's identity and role for OJI handlers.
func (r iamRoleReader) Principal(ctx context.Context, userID string) (authz.Principal, error) {
	if userID == "" {
		return authz.Principal{}, problem.ErrUnauthenticated("请先登录。")
	}
	user, err := r.profile.Get(ctx, userID)
	if err != nil {
		return authz.Principal{}, err
	}
	return authz.Principal{UserID: user.ID, Role: authz.Role(user.Role)}, nil
}

// newOJIBindingModule builds the OJI module (binding + sync jobs + contest matrix) for
// the composition root. purger and pageIngest are OJD's unbind purger and plugin-page
// ingest adapter; enqueuer is the River adapter; aggregates is OJD's contest read port.
func newOJIBindingModule(database *db.DB, logger *slog.Logger, sessions *session.Manager,
	iamModule *iam.Module, purger app.DataPurger, pageIngest app.PluginSyncPageIngest,
	enqueuer app.SyncEnqueuer, aggregates app.ContestAggregateReader) *oji.Module {
	return oji.New(oji.Deps{
		DB:                database,
		Sessions:          sessions,
		Roles:             iamRoleReader{profile: iamModule.Profile},
		Logger:            logger,
		Purger:            purger,
		PageIngest:        pageIngest,
		Enqueuer:          enqueuer,
		ContestAggregates: aggregates,
	})
}
