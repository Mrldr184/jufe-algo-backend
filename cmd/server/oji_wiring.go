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
	"time"

	"jufe-algo/internal/iam"
	iamapp "jufe-algo/internal/iam/app"
	"jufe-algo/internal/ojdata"
	"jufe-algo/internal/oji"
	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/platform/audit"
	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/clock"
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
	// OJI's audit rows carry the display-name snapshot, so fill it here once instead
	// of issuing a second IAM read per audited write.
	name := user.Name
	if name == "" {
		name = user.Username
	}
	return authz.Principal{UserID: user.ID, Role: authz.Role(user.Role), Name: name}, nil
}

// newOJIBindingModule builds the OJI module (binding + sync jobs + contest matrix) for
// the composition root. purger and pageIngest are OJD's unbind purger and plugin-page
// ingest adapter; ingest is OJD's server-fetch ingest (the module builds the sync
// pipeline itself); enqueuer is the River adapter; aggregates is OJD's contest read port.
func newOJIBindingModule(database *db.DB, logger *slog.Logger, sessions *session.Manager,
	iamModule *iam.Module, purger app.DataPurger, pageIngest app.PluginSyncPageIngest,
	ingest app.OJDIngest, enqueuer app.SyncEnqueuer,
	aggregates app.ContestAggregateReader, auditWriter audit.Writer,
	languageBackfillUntil time.Time, counts app.PlatformSubmissionCounter) *oji.Module {
	return oji.New(oji.Deps{
		DB:                          database,
		Sessions:                    sessions,
		Roles:                       iamRoleReader{profile: iamModule.Profile},
		Users:                       iamModule.Reader,
		Logger:                      logger,
		Audit:                       auditWriter,
		Purger:                      purger,
		SubmissionCounts:            counts,
		PageIngest:                  pageIngest,
		PluginLanguageBackfillUntil: languageBackfillUntil,
		Ingest:                      ingest,
		Enqueuer:                    enqueuer,
		ContestAggregates:           aggregates,
	})
}

// ojiRuntime bundles every OJI piece the composition root hands to River and the router.
type ojiRuntime struct {
	module     *oji.Module
	jobState   ojiJobRunner
	syncer     ojiSyncRunner
	calendar   ojiCalendarRunner
	pluginSync ojiSessionCleaner
	clock      app.Clock
	enqueuer   *ojiSyncEnqueuer
}

// newOJIRuntime builds the OJI module, which owns the server-fetch pipeline (《数据从哪里来》),
// and the contest-calendar sync (《数据从哪里来》). enqueuer is the SAME River adapter the domain
// set binds after the client exists, so job creation and compensation share one instance.
func newOJIRuntime(database *db.DB, logger *slog.Logger, sessions *session.Manager,
	iamModule *iam.Module, ojdataModule *ojdata.Module, enqueuer *ojiSyncEnqueuer,
	auditWriter audit.Writer, languageBackfillUntil time.Time) *ojiRuntime {
	module := newOJIBindingModule(database, logger, sessions, iamModule, ojdataModule.Purger,
		oji.OJDPluginPageIngest{Ingest: ojdataModule.Ingest}, ojdataModule.Ingest, enqueuer,
		ojdataModule.ContestAggregates, auditWriter, languageBackfillUntil, ojdataModule.SubmissionCounts)
	return &ojiRuntime{
		module:     module,
		jobState:   module.SyncJobs,
		syncer:     module.ServerSync,
		calendar:   oji.NewCalendarSync(ojdataModule.Contests, logger),
		pluginSync: module.PluginSync,
		clock:      clock.System{},
		enqueuer:   enqueuer,
	}
}
