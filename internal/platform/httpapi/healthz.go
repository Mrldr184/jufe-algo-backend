package httpapi

import (
	"context"
	"net/http"
	"time"

	"jufe-algo/internal/platform/httpkit"
)

// healthTimeout bounds the whole health check so probes fail fast.
const healthTimeout = 2 * time.Second

// MigrationStatus reports whether the schema matches the expected goose version.
type MigrationStatus struct {
	Version int64 `json:"version"`
	OK      bool  `json:"ok"`
}

// RiverStatus reports the River queue depth (running state of the job system).
type RiverStatus struct {
	Queued int64 `json:"queued"`
}

// SourceStatus is one upstream data-source freshness reading (《数据从哪里来》).
//
// 只有鉴权后台接口会填它：/healthz 的 body 保持 《用户与登录》 的五个字段不变（Sources 为 nil
// 时 omitempty 不输出任何新键），所以探针与部署脚本看到的形状保持一致。
type SourceStatus struct {
	Platform string `json:"platform"`
	// Status is ok / stale / unknown (the oj.source_health vocabulary).
	Status           string     `json:"status"`
	LastUpstreamAt   *time.Time `json:"last_upstream_at"`
	CheckedAt        *time.Time `json:"checked_at"`
	ConsecutiveEmpty int        `json:"consecutive_empty"`
	LastError        *string    `json:"last_error"`
}

// HealthResponse is the /healthz body fixed by 《用户与登录》
//
// 200 {status:ok,...} when every dependency is healthy; 503 {status:degraded,...}
// when any of db/migration/river fails. The endpoint is local-only (Nginx does
// not expose it) and intentionally uses plain JSON, not problem+json.
type HealthResponse struct {
	Status    string          `json:"status"`
	DB        string          `json:"db"`
	Migration MigrationStatus `json:"migration"`
	River     RiverStatus     `json:"river"`
	Version   string          `json:"version"`
	// Sources 是上游数据源新鲜度（《数据从哪里来》）。只有鉴权后台接口挂 Sources 探针；
	// /healthz 不挂，所以它的 body 仍是 《用户与登录》 的五个字段（向后兼容）。
	Sources []SourceStatus `json:"sources,omitempty"`
}

// HealthDeps are the probes; each is a narrow function so cmd/server wires the
// real pool/migrator/River client without httpapi importing them.
type HealthDeps struct {
	Version   string
	DB        func(ctx context.Context) error
	Migration func(ctx context.Context) (int64, bool, error)
	River     func(ctx context.Context) (int64, error)
	// Sources reports upstream data-source freshness (《数据从哪里来》). It is optional: nil
	// omits the section entirely, which is how /healthz keeps its five-field body.
	Sources func(ctx context.Context) []SourceStatus
}

// HealthHandler builds the three-state probe (DB / migration version / River depth).
func HealthHandler(deps HealthDeps) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		response, status := Snapshot(r.Context(), deps)
		httpkit.JSON(w, status, response)
	}
}

// Snapshot probes every dependency within the fixed health timeout and reports the
// body plus the /healthz status code (200 ok / 503 degraded).
//
// It is the SINGLE implementation of the health check: the local-only /healthz
// handler writes it verbatim, and the ADMIN diagnostics endpoint
// (GET /api/admin/system/health) returns the same body so the two can never drift.
func Snapshot(ctx context.Context, deps HealthDeps) (HealthResponse, int) {
	ctx, cancel := context.WithTimeout(ctx, healthTimeout)
	defer cancel()
	response := evaluateHealth(ctx, deps)
	status := http.StatusOK
	if response.Status != "ok" {
		status = http.StatusServiceUnavailable
	}
	return response, status
}

// evaluateHealth probes each dependency and folds the results into one body.
func evaluateHealth(ctx context.Context, deps HealthDeps) HealthResponse {
	response := HealthResponse{Status: "ok", DB: "ok", Version: deps.Version}
	if errorFrom(deps.DB, ctx) != nil {
		response.Status, response.DB = "degraded", "down"
	}
	version, ok, err := migrationState(ctx, deps.Migration)
	response.Migration = MigrationStatus{Version: version, OK: ok && err == nil}
	if err != nil || !response.Migration.OK {
		response.Status = "degraded"
	}
	queued, err := riverDepth(ctx, deps.River)
	response.River = RiverStatus{Queued: queued}
	if err != nil {
		response.Status = "degraded"
	}
	sources := sourceReadings(ctx, deps.Sources)
	if len(sources) > 0 {
		response.Sources = sources
		// 源停更 = 显式降级：数据不新，系统就不该报 ok（《数据从哪里来》）。
		if anyStale(sources) {
			response.Status = "degraded"
		}
	}
	return response
}

// sourceReadings runs the optional source probe (nil = no source section at all).
func sourceReadings(ctx context.Context, probe func(context.Context) []SourceStatus) []SourceStatus {
	if probe == nil {
		return nil
	}
	return probe(ctx)
}

// anyStale reports whether any upstream source is known to be stale.
func anyStale(sources []SourceStatus) bool {
	for _, source := range sources {
		if source.Status == "stale" {
			return true
		}
	}
	return false
}

// errorFrom runs a probe, treating a nil probe as healthy.
func errorFrom(probe func(context.Context) error, ctx context.Context) error {
	if probe == nil {
		return nil
	}
	return probe(ctx)
}

// migrationState runs the migration probe, treating a nil probe as "unknown/not ok".
func migrationState(ctx context.Context, probe func(context.Context) (int64, bool, error)) (int64, bool, error) {
	if probe == nil {
		return 0, false, nil
	}
	return probe(ctx)
}

// riverDepth runs the queue probe, treating a nil probe as zero.
func riverDepth(ctx context.Context, probe func(context.Context) (int64, error)) (int64, error) {
	if probe == nil {
		return 0, nil
	}
	return probe(ctx)
}
