// Package export is the EXP domain module: the single assembly entry point.
//
// Structure per 《代码怎么组织》: app (use cases + ports), internal/{domain,repo,filefmt,http},
// worker (River-free job bodies). cmd/server constructs it explicitly; no init()
// and no package-level state. The River client is injected as a narrow Enqueuer.
package export

import (
	"context"
	"fmt"
	"log/slog"

	"jufe-algo/internal/export/app"
	exporterhttp "jufe-algo/internal/export/internal/http"
	"jufe-algo/internal/export/internal/repo"
	exportrepo "jufe-algo/internal/export/internal/repo/db"
	"jufe-algo/internal/export/worker"
	"jufe-algo/internal/platform/audit"
	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/db"
	"jufe-algo/internal/platform/httpapi"
)

// Deps are the collaborators cmd/server (or a wire slice) injects.
type Deps struct {
	// Database is the shared pool + transaction facade (EXP writes export.* only).
	Database *db.DB
	// Clock is the injectable time source (expiry/rate windows/test seams).
	Clock clock.Clock
	// IDs mints UUIDv7 primary keys (platform/ids.Generator).
	IDs app.IDs
	// Audit is the ADM audit writer (nil tolerated; failures only warn).
	Audit audit.Writer
	// Sessions resolves the authenticated user id from the request context.
	Sessions exporterhttp.SessionReader
	// Identities is IAM's cross-domain reader (actor + export file names).
	Identities app.IdentitySource
	// Org is ORG's cross-domain reader (CLASS members, assistant scope).
	Org app.OrgSource
	// Team is TEAM's cross-domain reader (TEAM member resolution).
	Team app.TeamSource
	// Task is TASK's cross-domain reader (TASK member resolution, snapshot-aware).
	Task app.TaskSource
	// Submissions is OJD's export read model (real rows only, zero fake rows).
	Submissions app.SubmissionSource
	// Enqueuer inserts the River job inside the caller's ambient transaction.
	Enqueuer app.Enqueuer
	// ExportDir is EXPORT_DIR (owned by EXP; files land 0600 below it).
	ExportDir string
	// Logger is the structured logger.
	Logger *slog.Logger
}

// PrivateExportHandler is the EXP private-contract handler (distinct type name so
// the composition root can embed it next to the other domain handlers).
type PrivateExportHandler = exporterhttp.PrivateHandler

// Purger is IAM's DB-only account-deletion hook (structurally iam/app.Purger).
type Purger interface {
	DeleteUserData(ctx context.Context, userID string) error
}

// FilePurger is IAM's after-commit file hook (structurally iam/app.FilePurger).
type FilePurger interface {
	DeleteUserFiles(ctx context.Context, userID string) error
}

// Module exposes the EXP HTTP surface, worker bodies and deletion hooks.
type Module struct {
	// Private implements the four export operations.
	Private *PrivateExportHandler
	// Runner executes one export job (cmd/server adapts it to River).
	Runner *worker.Runner
	// Cleanup runs the periodic expired-file/job sweep.
	Cleanup *worker.Cleaner
	// Purger deletes job rows inside IAM's deletion transaction.
	Purger Purger
	// FilePurger deletes EXPORT_DIR/<user> after commit.
	FilePurger FilePurger
	// Service is the use-case facade (kept for focused tests/wiring).
	Service *app.Service
	// Report is EXPORT's read-only period-report source port.
	Report *app.ReportService
}

// New builds the module: repo -> use cases -> handler + workers.
func New(deps Deps) *Module {
	files, err := app.NewFiles(deps.ExportDir)
	if err != nil {
		panic(fmt.Sprintf("export: %v", err))
	}
	source := func(ctx context.Context) exportrepo.DBTX { return deps.Database.Querier(ctx) }
	store := repo.New(source)
	service := app.NewService(app.Deps{
		Repo: store, Identities: deps.Identities, Org: deps.Org, Team: deps.Team,
		Task: deps.Task, Submissions: deps.Submissions,
		Enqueuer: deps.Enqueuer, Tx: deps.Database, Clock: deps.Clock, IDs: deps.IDs,
		Audit: deps.Audit, Files: files, Logger: deps.Logger,
	})
	idempotency := httpapi.NewIdempotencyStore(deps.Database.Pool(), deps.Clock)
	return &Module{
		Private:    exporterhttp.NewPrivateHandler(deps.Sessions, service, idempotency, deps.Clock, deps.Logger),
		Runner:     worker.NewRunner(service, deps.Logger),
		Cleanup:    worker.NewCleaner(service, deps.Logger),
		Purger:     service,
		FilePurger: service,
		Service:    service,
		Report:     app.NewReportService(repo.NewReportRepo(deps.Database)),
	}
}
