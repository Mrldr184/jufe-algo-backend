// Package oji is the OJI domain module: the single assembly entry point.
package oji

import (
	"context"
	"log/slog"

	privateapi "jufe-algo/api/gen/go/private"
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
}

// PrivateOJIBindingHandler is a named wrapper around the binding handler so the
// composition root can embed it without importing the internal/http package.
//
// It is a real type, not an alias: a named type keeps "who provides this method"
// explicit for the assembly gate and matches the other domain handlers (OJD wraps its
// handlers the same way). Methods are promoted from the embedded pointer.
type PrivateOJIBindingHandler struct{ *ojihttp.BindingHandler }

// Module exposes the OJI HTTP surfaces.
type Module struct {
	PrivateOJIBindingHandler *PrivateOJIBindingHandler
}

// New builds the module: repo -> use case -> HTTP adapter.
func New(deps Deps) *Module {
	accounts := ojirepo.NewAccountRepo(func(ctx context.Context) ojirepodb.DBTX {
		return deps.DB.Querier(ctx)
	})
	service := app.NewService(accounts, deps.DB, clock.System{}, ids.New(clock.System{}))
	handler := ojihttp.NewBindingHandler(deps.Sessions, deps.Roles, service)
	return &Module{PrivateOJIBindingHandler: &PrivateOJIBindingHandler{BindingHandler: handler}}
}
