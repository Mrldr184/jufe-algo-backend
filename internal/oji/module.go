// Package oji is the OJI domain module: the single assembly entry point.
package oji

import (
	"context"
	"log/slog"

	"jufe-algo/internal/oji/app"
	ojihttp "jufe-algo/internal/oji/internal/http"
	ojirepo "jufe-algo/internal/oji/internal/repo"
	ojirepodb "jufe-algo/internal/oji/internal/repo/db"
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

	// Purger deletes the OJD datasets of a (user, platform) pair on unbind (08 §2.6-3).
	// Implemented by OJD's repo; OJI never touches the ojdata schema directly.
	Purger app.DataPurger
	// Enqueuer inserts the River job inside the caller's transaction (wired in
	// cmd/server from *river.Client[pgx.Tx]; the domain never imports river).
	Enqueuer app.SyncEnqueuer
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

// Module exposes the OJI HTTP surfaces and the sync-job use case (River workers need it).
type Module struct {
	PrivateOJIBindingHandler *PrivateOJIBindingHandler
	PrivateOJISyncJobHandler *PrivateOJISyncJobHandler

	// SyncJobs is the job state machine the composition root registers as a River runner.
	SyncJobs *app.SyncJobService
}

// NewSyncJobService builds the sync-job use case (repos + optional River enqueuer).
//
// It is exported because the composition root wires it BEFORE the River client exists
// (the service is a River worker) and integration tests need the same construction.
func NewSyncJobService(database *db.DB, enqueuer app.SyncEnqueuer, logger *slog.Logger) *app.SyncJobService {
	return app.NewSyncJobService(ojirepo.NewSyncJobRepo(database.Pool()), database, enqueuer,
		clock.System{}, ids.New(clock.System{}), logger)
}

// New builds the module: repos -> use cases -> HTTP adapters.
func New(deps Deps) *Module {
	accounts := ojirepo.NewAccountRepo(func(ctx context.Context) ojirepodb.DBTX {
		return deps.DB.Querier(ctx)
	})
	binding := app.NewService(accounts, deps.DB, clock.System{}, ids.New(clock.System{}), deps.Purger)

	jobs := NewSyncJobService(deps.DB, deps.Enqueuer, deps.Logger)

	bindingHandler := ojihttp.NewBindingHandler(deps.Sessions, deps.Roles, binding)
	jobHandler := ojihttp.NewSyncJobHandler(deps.Sessions, deps.Roles, jobs)

	return &Module{
		PrivateOJIBindingHandler: &PrivateOJIBindingHandler{BindingHandler: bindingHandler},
		PrivateOJISyncJobHandler: &PrivateOJISyncJobHandler{SyncJobHandler: jobHandler},
		SyncJobs:                 jobs,
	}
}
