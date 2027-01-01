package main

// OJI wiring: binding module construction.
//
// The binding slice owns the oj schema writes for platform accounts; the sync-job
// slice (River) is wired separately in oji_river.go, and the server-fetch pipeline +
// contest calendar (W3c-08/09/10) are assembled here from the OJI domain's public
// assembly points (internal/oji/sync_wiring.go).

import (
	"log/slog"

	"jufe-algo/internal/iam"
	"jufe-algo/internal/ojdata"
	"jufe-algo/internal/oji"
	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/platform/audit"
	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/db"
)

// newOJIBindingModule builds the OJI module (binding + sync jobs + contest matrix) for
// the composition root. purger and pageIngest are OJD's unbind purger and plugin-page
// ingest adapter; ingest is OJD's server-fetch ingest (the module builds the sync
// pipeline itself); enqueuer is the River adapter; aggregates is OJD's contest read port.
func newOJIBindingModule(database *db.DB, logger *slog.Logger,
	iamModule *iam.Module, purger app.DataPurger, pageIngest app.PluginSyncPageIngest,
	ingest app.OJDIngest, enqueuer app.SyncEnqueuer,
	aggregates app.ContestAggregateReader, auditWriter audit.Writer,
	counts app.PlatformSubmissionCounter) *oji.Module {
	return oji.New(oji.Deps{
		DB:                database,
		Users:             iamModule.Reader,
		Logger:            logger,
		Audit:             auditWriter,
		Purger:            purger,
		SubmissionCounts:  counts,
		PageIngest:        pageIngest,
		Ingest:            ingest,
		Enqueuer:          enqueuer,
		ContestAggregates: aggregates,
	})
}

// ojiRuntime bundles every OJI piece the composition root hands to River and the router.
type ojiRuntime struct {
	module     *oji.Module
	jobState   ojiJobRunner
	syncer     ojiSyncRunner
	calendar   ojiCalendarRunner
	pluginSync ojiSessionCleaner
	clock      clock.Clock
	enqueuer   *ojiSyncEnqueuer
}

// newOJIRuntime builds the OJI module, which owns the server-fetch pipeline (《数据从哪里来》),
// and the contest-calendar sync (《数据从哪里来》). enqueuer is the SAME River adapter the domain
// set binds after the client exists, so job creation and compensation share one instance.
func newOJIRuntime(database *db.DB, logger *slog.Logger,
	iamModule *iam.Module, ojdataModule *ojdata.Module, enqueuer *ojiSyncEnqueuer,
	auditWriter audit.Writer) *ojiRuntime {
	module := newOJIBindingModule(database, logger, iamModule, ojdataModule.Purger,
		oji.OJDPluginPageIngest{Ingest: ojdataModule.Ingest}, ojdataModule.Ingest, enqueuer,
		ojdataModule.ContestAggregates, auditWriter, ojdataModule.SubmissionCounts)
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
