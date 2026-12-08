// Package ojdata is the OJD domain module: the single assembly entry point.
//
// Structure per 03 §1.1: app (use cases) / internal/{domain,repo,http}. The
// composition root injects collaborators explicitly; no init(), no globals.
package ojdata

import (
	"context"

	"github.com/jackc/pgx/v5/pgxpool"

	"jufe-algo/internal/ojdata/app"
	ojdatahttp "jufe-algo/internal/ojdata/internal/http"
	"jufe-algo/internal/ojdata/internal/repo"
	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/ids"
)

// Deps are the collaborators cmd/server injects.
type Deps struct {
	Pool     *pgxpool.Pool
	Clock    clock.Clock
	IDs      *ids.Generator
	TxRunner app.TxRunner
	// Principal resolves the authenticated caller (session + IAM reader).
	Principal ojdatahttp.PrincipalResolver
}

// Module exposes the OJD HTTP handler and the read ports other domains use.
type Module struct {
	Handler     *ojdatahttp.Handler
	Private     *PrivateOJDHandler
	Submissions *app.SubmissionService
	Statistics  *app.StatisticsService
	Ingest      *app.IngestService
	Resolve     *app.ResolveService
}

// New builds the module: repo -> use cases -> http adapter.
func New(deps Deps) *Module {
	store := repo.New(deps.Pool)
	submissions := app.NewSubmissionService(store)
	statistics := app.NewStatisticsService(store, deps.Clock)
	ingest := app.NewIngestService(store, deps.TxRunner, deps.Clock, idAdapter{deps.IDs})
	resolve := app.NewResolveService()
	handler := ojdatahttp.New(submissions, statistics, resolve, deps.Principal, deps.Clock)
	return &Module{Handler: handler, Private: newPrivateOJDHandler(handler),
		Submissions: submissions, Statistics: statistics, Ingest: ingest, Resolve: resolve}
}

// idAdapter adapts platform/ids to the narrow app port.
type idAdapter struct{ generator *ids.Generator }

// NewID mints one UUIDv7 and returns its string form.
func (a idAdapter) NewID() (string, error) {
	value, err := a.generator.New()
	if err != nil {
		return "", err
	}
	return value.String(), nil
}

// WaitForReady is a compile-time artifact so ctx stays imported when the module
// grows worker wiring in later waves.
var _ = context.Background
