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

// HealthResponse is the /healthz body fixed by 08 §2.3.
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
}

// HealthDeps are the probes; each is a narrow function so cmd/server wires the
// real pool/migrator/River client without httpapi importing them.
type HealthDeps struct {
	Version   string
	DB        func(ctx context.Context) error
	Migration func(ctx context.Context) (int64, bool, error)
	River     func(ctx context.Context) (int64, error)
}

// HealthHandler builds the three-state probe (B17 / W0-06 audit gap G-1).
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
	return response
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
