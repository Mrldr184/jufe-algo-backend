// Package oji is the OJI domain module: the single assembly entry point.
package oji

import (
	"context"
	"log/slog"

	"jufe-algo/internal/oji/app"
	ojidomain "jufe-algo/internal/oji/internal/domain"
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

// PrivateOJIEventHandler is the named wrapper around the plugin-authorization handler.
// It is a real type (not an alias) so the assembly gate can attribute every operation
// to the domain that provides it.
type PrivateOJIEventHandler struct{ *ojihttp.PluginAuthHandler }

// PublicOJIEventHandler is the named wrapper for the two anonymous plugin operations
// (claim + token). Same rule: a real named type, never a type alias.
type PublicOJIEventHandler struct{ *ojihttp.PluginAuthHandler }

// ProtocolOK reports whether a client X-Plugin-Protocol-Version is acceptable
// (08 §2.9). Exported here so the composition root can gate /api/plugin/* without
// importing the domain package across the layer boundary.
func ProtocolOK(version int) bool { return ojidomain.ProtocolOK(version) }

// Module exposes the OJI HTTP surfaces and the sync-job use case (River workers need it).
type Module struct {
	PrivateOJIBindingHandler *PrivateOJIBindingHandler
	PrivateOJISyncJobHandler *PrivateOJISyncJobHandler

	// Plugin surface (08 §2.8): 3 private operations behind the session, 2 public ones
	// (claim/token) behind the protocol gate only.
	PrivateOJIEventHandler *PrivateOJIEventHandler
	PublicOJIEventHandler  *PublicOJIEventHandler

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

	pluginAuth := app.NewPluginAuthService(ojirepo.NewPluginRepo(deps.DB.Pool()),
		clock.System{}, ids.New(clock.System{}), deps.Logger)

	bindingHandler := ojihttp.NewBindingHandler(deps.Sessions, deps.Roles, binding)
	jobHandler := ojihttp.NewSyncJobHandler(deps.Sessions, deps.Roles, jobs)
	pluginHandler := ojihttp.NewPluginAuthHandler(deps.Sessions, deps.Roles, pluginAuth)

	return &Module{
		PrivateOJIBindingHandler: &PrivateOJIBindingHandler{BindingHandler: bindingHandler},
		PrivateOJISyncJobHandler: &PrivateOJISyncJobHandler{SyncJobHandler: jobHandler},
		PrivateOJIEventHandler:   &PrivateOJIEventHandler{PluginAuthHandler: pluginHandler},
		PublicOJIEventHandler:    &PublicOJIEventHandler{PluginAuthHandler: pluginHandler},
		SyncJobs:                 jobs,
	}
}
