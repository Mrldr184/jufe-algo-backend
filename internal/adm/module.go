// Package adm is the ADM domain module: the single assembly entry point for
// the OPS surface (operation logs + system configs).
//
// Structure per 《代码怎么组织》: app (use cases + ports), internal/{domain,repo,http}.
// cmd/server constructs it explicitly; no init() and no package-level state.
package adm

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	admapp "jufe-algo/internal/adm/app"
	admhttp "jufe-algo/internal/adm/internal/http"
	"jufe-algo/internal/adm/internal/repo"
	admrepo "jufe-algo/internal/adm/internal/repo/db"
	"jufe-algo/internal/platform/audit"
	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/configreader"
	"jufe-algo/internal/platform/db"
	"jufe-algo/internal/platform/ids"
)

// Deps are the collaborators cmd/server injects.
type Deps struct {
	// Database is the tx-aware facade (repositories resolve the ambient tx).
	Database *db.DB
	// Clock drives cursor expiry and is the time seam for tests.
	Clock clock.Clock
	// IDs mints operation_logs UUIDv7 ids (platform/ids in production).
	IDs ids.Source
	// Audit is the writer config updates use; nil falls back to the module's
	// own writer (tests) so a forgotten injection cannot silently drop audits.
	Audit audit.Writer
	// Identities resolves user ids to role + display-name snapshots for list
	// rendering (implemented by IAM's Reader). nil degrades to 503, never to a
	// forged identity. The request's own operator is not looked up here: the
	// platform router puts the resolved principal in the request context.
	Identities admapp.UserReader
	// Health collects the system health snapshot for GET /api/admin/system/health.
	// cmd/server adapts httpapi.Snapshot onto it, so /healthz and the ADMIN endpoint
	// share one implementation. nil degrades to 503, never to a fake "ok".
	Health admapp.HealthProvider
	// Reports carries the per-domain read sources for GET /api/admin/period-reports.
	Reports admapp.PeriodReportSources
	// Logger is the structured logger.
	Logger *slog.Logger
}

// PrivateADMHandler is the ADM private-contract handler.
//
// The alias exists because cmd/server cannot import internal/adm/internal/http
// (Go internal rule), and the ADM suffix keeps the embedded field name distinct
// from the other domains' private handlers (same pattern as org/culture).
type PrivateADMHandler = admhttp.PrivateHandler

// Module exposes the ADM use cases, the private HTTP handler and the shared
// ops readers/writers the composition root may reuse for other domains.
type Module struct {
	Logs    *admapp.OperationLogService
	Configs *admapp.SystemConfigService
	// Reports is the ADMIN-only weekly/monthly report use case.
	Reports *admapp.PeriodReportService
	// Private is the operation-log/system-config private-contract handler.
	Private *PrivateADMHandler
	// Writer is the module-owned audit writer (platform/ids UUIDv7 seam).
	Writer *AuditWriter
	// Reader is the ops.system_configs reader IAM's teacher registration uses.
	Reader *ConfigReader
}

// New builds the module: repo -> use cases -> http adapter.
func New(deps Deps) *Module {
	if deps.Database == nil {
		panic("adm: Deps.Database is required")
	}
	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}
	src := func(ctx context.Context) admrepo.DBTX { return deps.Database.Querier(ctx) }
	writer := NewAuditWriterWithIDs(deps.Database.Pool(), logger, deps.IDs)
	auditWriter := deps.Audit
	if auditWriter == nil {
		auditWriter = writer
	}
	logs := admapp.NewOperationLogService(repo.NewOperationLogRepo(src), deps.Identities)
	configs := admapp.NewSystemConfigService(repo.NewSystemConfigRepo(src), deps.Identities, auditWriter, logger)
	clk := deps.Clock
	if clk == nil {
		clk = clock.System{}
	}
	if deps.Reports.IAM == nil {
		panic("adm: Deps.Reports is required (period report read sources)")
	}
	reports := admapp.NewPeriodReportService(clk, deps.Database, deps.Reports, logger)
	return &Module{
		Logs:    logs,
		Configs: configs,
		Reports: reports,
		Private: admhttp.NewPrivateHandler(logs, configs, deps.Clock, deps.Health, reports),
		Writer:  writer,
		Reader:  NewConfigReader(deps.Database.Pool()),
	}
}

// ConfigReader implements configreader.Reader on top of ops.system_configs.
type ConfigReader struct {
	pool *pgxpool.Pool
}

// NewConfigReader builds the ADM config reader.
func NewConfigReader(pool *pgxpool.Pool) *ConfigReader {
	return &ConfigReader{pool: pool}
}

var _ configreader.Reader = (*ConfigReader)(nil)

// Get returns the raw jsonb value for key, or configreader.ErrNotFound.
func (r *ConfigReader) Get(ctx context.Context, key string) (json.RawMessage, error) {
	if r == nil || r.pool == nil {
		return nil, errors.New("config reader: nil pool")
	}
	q := admrepo.New(r.pool)
	row, err := q.GetSystemConfig(ctx, key)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, configreader.ErrNotFound
	}
	if err != nil {
		return nil, err
	}
	return row.Value, nil
}
