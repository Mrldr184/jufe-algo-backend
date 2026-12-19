// Package culture is the CUL domain module: the single assembly entry point.
//
// Structure per 《代码怎么组织》: app (use cases + ports), internal/{domain,repo,http}.
// cmd/server constructs it explicitly; no init() and no package-level state.
package culture

import (
	"context"
	"log/slog"
	"strings"
	"time"

	"jufe-algo/internal/culture/app"
	culturehttp "jufe-algo/internal/culture/internal/http"
	"jufe-algo/internal/culture/internal/repo"
	culturerepo "jufe-algo/internal/culture/internal/repo/db"
	"jufe-algo/internal/culture/worker"
	"jufe-algo/internal/platform/audit"
	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/db"
)

// SessionReader is the narrow session seam (platform/session.Manager satisfies it).
// It is declared here so cmd/server does not import internal/culture/internal/http.
type SessionReader interface {
	UserID(ctx context.Context) string
}

// Deps are the collaborators cmd/server injects.
type Deps struct {
	// DB is the tx-aware facade (repositories resolve the ambient tx from ctx).
	DB *db.DB
	// Sessions identifies the current user (session cookie is validated upstream).
	Sessions SessionReader
	// Clock is the injectable time source (published_at stamps).
	Clock clock.Clock
	// IDs mints UUIDv7 ids for articles/assets/honors.
	IDs app.IDGenerator
	// Audit is the ADM audit writer (nil tolerated; writes are best-effort).
	Audit audit.Writer
	// IAMReader resolves author_name snapshots and honor member names.
	IAMReader app.IAMReader
	// UploadDir is the flat culture image directory (UPLOAD_DIR).
	UploadDir string
	// AssetGC carries the orphan-asset sweep policy (zero values use the defaults).
	AssetGC AssetGCPolicy
	// Logger is the structured logger.
	Logger *slog.Logger
}

// AssetGCPolicy is the configurable part of the orphan-asset sweep (zero values fall
// back to worker.DefaultAssetGC*). cmd/server owns the goroutine, not the cadence.
type AssetGCPolicy struct {
	Interval time.Duration
	Grace    time.Duration
	Batch    int
	DryRun   bool
}

// PrivateCultureHandler is the CUL private-contract handler.
//
// The alias exists because cmd/server cannot import internal/culture/internal/http
// (Go internal rule), and the Culture suffix keeps the embedded field name
// distinct from the other domains' private handlers.
type PrivateCultureHandler = culturehttp.PrivateHandler

// Module exposes the CUL use cases, the private HTTP handler, the account purger
// and the admin badge count.
type Module struct {
	Service *app.Service
	// Private is the culture private-contract handler.
	Private *PrivateCultureHandler
	// AssetGC is the orphan-asset sweep (cmd/server runs it as a background loop).
	AssetGC *worker.AssetGC
	// Report is CULTURE's read-only period-report source port.
	Report *app.ReportService
}

// New builds the module: repo -> use cases -> http adapter.
func New(deps Deps) *Module {
	src := func(ctx context.Context) culturerepo.DBTX { return deps.DB.Querier(ctx) }
	articles := repo.NewArticleRepo(src)
	interactions := repo.NewInteractionRepo(src)
	assets := repo.NewAssetRepo(src)
	honors := repo.NewHonorRepo(src)

	uploadDir := strings.TrimSpace(deps.UploadDir)
	if uploadDir == "" {
		uploadDir = "./data/uploads"
	}
	service := app.NewService(app.Deps{
		Articles: articles, Interactions: interactions, Assets: assets, Honors: honors,
		IAM: deps.IAMReader, Audit: deps.Audit, Clock: deps.Clock, IDs: deps.IDs,
		Tx: deps.DB, UploadDir: uploadDir, Logger: deps.Logger,
	})
	return &Module{
		Service: service,
		Private: culturehttp.NewPrivateHandler(service, deps.Sessions),
		Report:  app.NewReportService(repo.NewReportRepo(deps.DB)),
		AssetGC: worker.NewAssetGC(service, worker.AssetGCOptions{
			Interval: deps.AssetGC.Interval,
			Grace:    deps.AssetGC.Grace,
			Batch:    deps.AssetGC.Batch,
			DryRun:   deps.AssetGC.DryRun,
			Clock:    deps.Clock,
			Logger:   deps.Logger,
		}),
	}
}

// DeleteUserData implements IAM's DB-only Purger port for CUL (《用户与登录》).
func (m *Module) DeleteUserData(ctx context.Context, userID string) error {
	return m.Service.DeleteUserData(ctx, userID)
}

// CountPending returns the number of PENDING articles (admin review badge).
func (m *Module) CountPending(ctx context.Context) (int, error) {
	return m.Service.CountPending(ctx)
}
