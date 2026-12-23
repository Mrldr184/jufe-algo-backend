// Package oji is the OJI domain module: the single assembly entry point.
package oji

import (
	"context"
	"log/slog"
	"time"

	ojdataapp "jufe-algo/internal/ojdata/app"
	"jufe-algo/internal/oji/app"
	ojidomain "jufe-algo/internal/oji/internal/domain"
	ojihttp "jufe-algo/internal/oji/internal/http"
	ojimatrix "jufe-algo/internal/oji/internal/matrix"
	ojirepo "jufe-algo/internal/oji/internal/repo"
	ojirepodb "jufe-algo/internal/oji/internal/repo/db"
	"jufe-algo/internal/platform/audit"
	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/db"
	"jufe-algo/internal/platform/ids"
)

// Deps are the collaborators cmd/server injects.
type Deps struct {
	DB       *db.DB
	Sessions ojihttp.SessionReader
	Roles    ojihttp.RoleReader
	Logger   *slog.Logger
	// Audit is the ADM audit writer (nil tolerated; failures only warn). Unbind,
	// rebind and plugin-authorization changes write one ops.operation_logs row each
	// so a hard delete stays traceable (ADR-009).
	Audit audit.Writer
	// Clock overrides the business clock (tests); nil keeps the system clock.
	Clock clock.Clock

	// Purger deletes the OJD datasets of a (user, platform) pair on unbind (《用户与登录》).
	// Implemented by OJD's repo; OJI never touches the ojdata schema directly.
	Purger app.DataPurger
	// SubmissionCounts is OJD's read port for current per-platform submission counts
	// (unified overview confirmation numbers). Nil is tolerated only in unit tests.
	SubmissionCounts app.PlatformSubmissionCounter
	// Enqueuer inserts the River job inside the caller's transaction (wired in
	// cmd/server from *river.Client[pgx.Tx]; the domain never imports river).
	Enqueuer app.SyncEnqueuer
	// Users is IAM's cross-domain read port: sync-job responses show real
	// usernames/names and the `user` filter resolves name/username keywords.
	Users app.SyncJobUserReader
	// Ingest is OJD's server-fetch ingest port (《数据从哪里来》). The pipeline built here is
	// also the one binding uses to enqueue the first full sync (W7-R59).
	Ingest app.OJDIngest
	// PageIngest writes one plugin page into OJD's fact tables inside the ambient
	// transaction (《数据从哪里来》). Implemented by OJD's ingest use case; OJI never writes
	// the ojdata schema itself (ADR-019).
	PageIngest app.PluginSyncPageIngest
	// PluginLanguageBackfillUntil bounds plugin-resync language correction for
	// existing LUOGU submissions (zero disables it; see deploy/ENV.md).
	PluginLanguageBackfillUntil time.Time

	// ContestAggregates is OJD's site-aggregate reader for GET /api/contests/{id}/matrix
	// (《数据从哪里来》). External problem lists/ranks are fetched by OJI itself.
	ContestAggregates app.ContestAggregateReader
	// MatrixSources / RankSources override the external sources (tests). Nil keeps
	// the production CodeForces/AtCoder/NowCoder implementations.
	MatrixSources map[string]app.MatrixSource
	RankSources   map[string]app.RankSource
}

// PrivateOJIBindingHandler is a named wrapper around the binding handler so the
// composition root can embed it without importing the internal/http package.
//
// It is a real type, not an alias: a named type keeps "who provides this method"
// explicit for the assembly gate and matches the other domain handlers (OJD wraps its
// handlers the same way). Methods are promoted from the embedded pointer.
type PrivateOJIBindingHandler struct{ *ojihttp.BindingHandler }

// PrivateOJISyncJobHandler is the named wrapper around the sync-job handler.
type PrivateOJISyncJobHandler struct{ *ojihttp.SyncJobHandler }

// PrivateOJIEventHandler is the named wrapper around the plugin-authorization handler.
// It is a real type (not an alias) so the assembly gate can attribute every operation
// to the domain that provides it.
type PrivateOJIEventHandler struct{ *ojihttp.PluginAuthHandler }

// PrivateOJIMatrixHandler is the named wrapper around the contest-matrix handler.
type PrivateOJIMatrixHandler struct{ *ojihttp.MatrixHandler }

// PublicOJIEventHandler is the named wrapper for the five anonymous plugin operations:
// claim + token (slice A) and the three sync-session operations (slice B). Same rule:
// a real named type, never a type alias.
type PublicOJIEventHandler struct {
	*ojihttp.PluginAuthHandler
	*ojihttp.PluginSyncHandler
}

// ProtocolOK reports whether a client X-Plugin-Protocol-Version is acceptable
// (《数据从哪里来》). Exported here so the composition root can gate /api/plugin/* without
// importing the domain package across the layer boundary.
func ProtocolOK(version int) bool { return ojidomain.ProtocolOK(version) }

// Module exposes the OJI HTTP surfaces and the sync-job use case (River workers need it).
type Module struct {
	PrivateOJIBindingHandler *PrivateOJIBindingHandler
	PrivateOJISyncJobHandler *PrivateOJISyncJobHandler

	// Plugin surface (《数据从哪里来》): 3 private operations behind the session and 5 public
	// ones (claim/token + the three sync-session operations) behind the protocol gate only.
	PrivateOJIEventHandler *PrivateOJIEventHandler
	PublicOJIEventHandler  *PublicOJIEventHandler

	// Contest matrix (《数据从哪里来》): OJI now owns the endpoint OJD used to serve.
	PrivateOJIMatrixHandler *PrivateOJIMatrixHandler

	// SyncJobs is the job state machine the composition root registers as a River runner.
	SyncJobs *app.SyncJobService
	// ServerSync is the server-fetch pipeline (《数据从哪里来》). The composition root registers it
	// as a River runner; binding already holds it as its BindSyncEnqueuer (W7-R59).
	ServerSync *app.ServerSync
	// PluginSync is the browser-plugin session state machine. The composition root only
	// needs its TTL sweep (ExpireSessions) for the periodic cleanup job (《数据从哪里来》).
	PluginSync *app.PluginSyncService

	// Reader is OJI's cross-domain read surface (《任务》): the site-wide OJ sync
	// watermark TASK renders as「数据同步至」. Read-only; OJI's business stays here.
	Reader *app.Reader

	// Purger removes a user's bindings/authorizations/sync state on account deletion
	// (《用户与登录》). IAM's DeleteService orchestrates it inside the deletion transaction.
	Purger *app.UserPurger
	// Report is OJI's read-only period-report source port.
	Report *app.ReportService
	// Overview is the unified six-platform sync overview use case.
	Overview *app.SyncOverviewService
}

// NewSyncJobService builds the sync-job use case (repos + optional River enqueuer).
//
// It is exported because the composition root wires it BEFORE the River client exists
// (the service is a River worker) and integration tests need the same construction.
func NewSyncJobService(database *db.DB, enqueuer app.SyncEnqueuer, logger *slog.Logger,
	users app.SyncJobUserReader) *app.SyncJobService {
	return app.NewSyncJobService(ojirepo.NewSyncJobRepo(database.Pool()), database, enqueuer, users,
		clock.System{}, ids.New(clock.System{}), logger)
}

// New builds the module: repos -> use cases -> HTTP adapters.
func New(deps Deps) *Module {
	clk := deps.Clock
	if clk == nil {
		clk = clock.System{}
	}
	accounts := ojirepo.NewAccountRepoWithClock(func(ctx context.Context) ojirepodb.DBTX {
		return deps.DB.Querier(ctx)
	}, clk)
	// The pipeline is built FIRST: binding Create enqueues its first full sync through
	// ServerSync.EnqueueBind (W7-R59); the composition root reuses this instance.
	serverSync := NewServerSync(deps.DB, deps.Ingest, deps.Enqueuer, deps.Logger)
	binding := app.NewService(accounts, deps.DB, clk, ids.New(clk),
		deps.Purger, serverSync, deps.Audit, deps.Logger)

	jobs := NewSyncJobService(deps.DB, deps.Enqueuer, deps.Logger, deps.Users)

	// deps.DB is the composition root's TxRunner (platform/db): CreateGrant and
	// Exchange serialize on the (user, platform) advisory lock inside it.
	pluginAuth := app.NewPluginAuthService(ojirepo.NewPluginRepo(deps.DB.Pool()), deps.DB,
		clk, ids.New(clk), deps.Audit, deps.Logger)

	syncRepo := ojirepo.NewPluginSyncRepo(deps.DB.Pool())
	pluginSync := newPluginSyncService(deps, syncRepo, clk)

	overview := app.NewSyncOverviewService(ojirepo.NewOverviewRepo(deps.DB.Pool()), deps.SubmissionCounts, clk)

	reader := app.NewReader(ojirepo.NewSyncStateReader(deps.DB.Pool()), accounts, accounts)

	sources, ranks := resolveMatrixSources(deps)
	matrixService := app.NewMatrixService(deps.ContestAggregates, accounts, sources, ranks,
		clk, deps.Logger)

	bindingHandler := ojihttp.NewBindingHandler(deps.Sessions, deps.Roles, binding, overview, clk)
	jobHandler := ojihttp.NewSyncJobHandler(deps.Sessions, deps.Roles, jobs)
	pluginHandler := ojihttp.NewPluginAuthHandler(deps.Sessions, deps.Roles, pluginAuth, clk)
	syncHandler := ojihttp.NewPluginSyncHandler(pluginSync)
	matrixHandler := ojihttp.NewMatrixHandler(deps.Sessions, deps.Roles, matrixService)

	return &Module{
		PrivateOJIBindingHandler: &PrivateOJIBindingHandler{BindingHandler: bindingHandler},
		PrivateOJISyncJobHandler: &PrivateOJISyncJobHandler{SyncJobHandler: jobHandler},
		PrivateOJIEventHandler:   &PrivateOJIEventHandler{PluginAuthHandler: pluginHandler},
		PublicOJIEventHandler: &PublicOJIEventHandler{
			PluginAuthHandler: pluginHandler,
			PluginSyncHandler: syncHandler,
		},
		PrivateOJIMatrixHandler: &PrivateOJIMatrixHandler{MatrixHandler: matrixHandler},
		SyncJobs:                jobs,
		ServerSync:              serverSync,
		PluginSync:              pluginSync,
		Reader:                  reader,
		Purger:                  app.NewUserPurger(accounts),
		Report:                  app.NewReportService(ojirepo.NewReportRepo(func(ctx context.Context) ojirepodb.DBTX { return deps.DB.Querier(ctx) })),
		Overview:                overview,
	}
}

// newPluginSyncService wires the page-ingest backfill deadline into the plugin sync
// service (zero keeps history backfill disabled).
func newPluginSyncService(deps Deps, syncRepo *ojirepo.PluginSyncRepo, clk clock.Clock) *app.PluginSyncService {
	return app.NewPluginSyncService(syncRepo, syncRepo,
		app.WithLanguageBackfillUntil(deps.PageIngest, deps.PluginLanguageBackfillUntil),
		deps.DB, clk, ids.New(clk))
}

// resolveMatrixSources applies the default production sources when tests inject none.
func resolveMatrixSources(deps Deps) (map[string]app.MatrixSource, map[string]app.RankSource) {
	sources := deps.MatrixSources
	if sources == nil {
		sources = defaultMatrixSources()
	}
	ranks := deps.RankSources
	if ranks == nil {
		ranks = defaultRankSources()
	}
	return sources, ranks
}

// defaultMatrixSources builds the production external problem-list sources.
func defaultMatrixSources() map[string]app.MatrixSource {
	return map[string]app.MatrixSource{
		app.PlatformCodeforces: ojimatrix.NewCodeforcesSource(),
		app.PlatformAtCoder:    ojimatrix.NewAtCoderTaskSource(),
		app.PlatformNowCoder:   ojimatrix.NewNowCoderSource(),
	}
}

// defaultRankSources builds the production per-user official-rank sources.
func defaultRankSources() map[string]app.RankSource {
	return map[string]app.RankSource{
		app.PlatformAtCoder: ojimatrix.NewAtCoderHistorySource(),
	}
}

// OJDPluginPageIngest adapts OJD's ingest use case to the OJI page-ingest port. The
// cross-domain boundary stays explicit: OJI passes records in, OJD owns validation and
// writes only ojdata.submissions in the caller's transaction.
type OJDPluginPageIngest struct{ Ingest *ojdataapp.IngestService }

// IngestPluginPage maps the OJI payload onto OJD's plugin page contract.
func (a OJDPluginPageIngest) IngestPluginPage(ctx context.Context,
	in app.PluginSyncPageIngestInput) (app.PluginSyncPageIngestResult, error) {
	records := make([]ojdataapp.PluginPageRecord, 0, len(in.Records))
	for _, record := range in.Records {
		records = append(records, ojdataapp.PluginPageRecord{
			ExternalSubmitID: record.ExternalSubmitID,
			ProblemKey:       record.ProblemKey,
			ProblemName:      record.ProblemName,
			Verdict:          record.Verdict,
			Language:         record.Language,
			ContestID:        record.ContestID,
			SubmittedAt:      record.SubmittedAt,
		})
	}
	accepted, err := a.Ingest.IngestPluginPage(ctx, in.UserID, in.Platform, records,
		in.LanguageBackfillUntil)
	if err != nil {
		return app.PluginSyncPageIngestResult{}, err
	}
	return app.PluginSyncPageIngestResult{Accepted: accepted}, nil
}
