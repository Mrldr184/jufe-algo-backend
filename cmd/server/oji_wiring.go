package main

// OJI wiring: binding module construction and the role adapter it needs.
//
// The binding slice owns the oj schema writes for platform accounts; the sync-job
// slice (River) is wired separately in oji_river.go, and the server-fetch pipeline +
// contest calendar (W3c-08/09/10) are assembled here from the OJI domain's public
// assembly points (internal/oji/sync_wiring.go).

import (
	"context"
	"log/slog"

	"jufe-algo/internal/iam"
	iamapp "jufe-algo/internal/iam/app"
	"jufe-algo/internal/ojdata"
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

// newOJIBindingModule builds the OJI module (binding + sync jobs) for the composition
// root. purger is OJD's platform-data purger (unbind), enqueuer is the River adapter.
func newOJIBindingModule(database *db.DB, logger *slog.Logger, sessions *session.Manager,
	iamModule *iam.Module, purger app.DataPurger, enqueuer app.SyncEnqueuer) *oji.Module {
	return oji.New(oji.Deps{
		DB:       database,
		Sessions: sessions,
		Roles:    iamRoleReader{profile: iamModule.Profile},
		Logger:   logger,
		Purger:   purger,
		Enqueuer: enqueuer,
	})
}

// ojiRuntime bundles every OJI piece the composition root hands to River and the router.
type ojiRuntime struct {
	module   *oji.Module
	jobState ojiJobRunner
	syncer   ojiSyncRunner
	calendar ojiCalendarRunner
	enqueuer *ojiSyncEnqueuer
}

// newOJIRuntime builds the OJI module, the server-fetch pipeline (08 §2.7) and the
// contest-calendar sync (08 §2.16). Extracted from runServe so that function stays
// inside the 60-line budget (附录 I).
func newOJIRuntime(database *db.DB, logger *slog.Logger, sessions *session.Manager,
	iamModule *iam.Module, ojdataModule *ojdata.Module) *ojiRuntime {
	enqueuer := newOJISyncEnqueuer(logger)
	module := newOJIBindingModule(database, logger, sessions, iamModule, ojdataModule.Purger, enqueuer)
	return &ojiRuntime{
		module:   module,
		jobState: module.SyncJobs,
		syncer:   oji.NewServerSync(database, ojdataModule.Ingest, enqueuer, logger),
		calendar: oji.NewCalendarSync(ojdataModule.Contests, logger),
		enqueuer: enqueuer,
	}
}
