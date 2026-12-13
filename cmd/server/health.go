package main

// /healthz probes (W1-B17 three-state: DB / migration version / River depth).

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"

	admapp "jufe-algo/internal/adm/app"
	"jufe-algo/internal/oji"
	"jufe-algo/internal/platform/db"
	"jufe-algo/internal/platform/httpapi"
)

// expectedMigrationVersion is the goose baseline this binary ships (migrations/
// currently holds a single baseline, 00001_init.sql).
//
// TODO: derive it from embedded migrations once go:embed lands; the hard-coded
// constant is deliberate so a stale schema is visible in /healthz.
const expectedMigrationVersion int64 = 1

// healthDeps is the ONE probe wiring: /healthz serves it directly and the ADMIN
// diagnostics endpoint (GET /api/admin/system/health) returns the same snapshot, so
// both surfaces always agree (see httpapi.Snapshot).
func healthDeps(pool *pgxpool.Pool) httpapi.HealthDeps {
	return httpapi.HealthDeps{
		Version:   version,
		DB:        dbHealthProbe(pool),
		Migration: migrationHealthProbe(pool),
		River:     riverHealthProbe(pool),
	}
}

// adminHealthDeps adds the upstream freshness section the ADMIN console needs (08 §2.7-8).
//
// /healthz keeps calling healthDeps: its body must stay the five-field shape from 08 §2.3
// (探针与部署脚本按它写死），而鉴权接口可以多带字段。
func adminHealthDeps(pool *pgxpool.Pool,
	sources func(context.Context) []httpapi.SourceStatus) httpapi.HealthDeps {
	deps := healthDeps(pool)
	deps.Sources = sources
	return deps
}

// sourceStatusProbe adapts OJI's stored freshness onto the health snapshot.
//
// 读失败只让 source 段缺席，不拖垮整份快照：同一份快照里的 db 探针已经会报出根因。
func sourceStatusProbe(reader *oji.SourceHealthService) func(context.Context) []httpapi.SourceStatus {
	return func(ctx context.Context) []httpapi.SourceStatus {
		readings, err := oji.SourceHealthReadings(ctx, reader)
		if err != nil {
			return nil
		}
		out := make([]httpapi.SourceStatus, 0, len(readings))
		for _, reading := range readings {
			out = append(out, httpapi.SourceStatus{
				Platform: reading.Platform, Status: reading.Status,
				LastUpstreamAt: reading.LastUpstreamAt, CheckedAt: reading.CheckedAt,
				ConsecutiveEmpty: reading.ConsecutiveEmpty, LastError: reading.LastError,
			})
		}
		return out
	}
}

// admHealthAdapter adapts the platform snapshot onto ADM's port (the domain must not
// import internal/platform/httpapi response types).
func admHealthAdapter(deps httpapi.HealthDeps) admapp.HealthProvider {
	return func(ctx context.Context) admapp.HealthSnapshot {
		response, _ := httpapi.Snapshot(ctx, deps)
		return admapp.HealthSnapshot{
			Status: response.Status, DB: response.DB,
			MigrationVersion: response.Migration.Version, MigrationOK: response.Migration.OK,
			RiverQueued: response.River.Queued, Version: response.Version,
			Sources: admSourceHealth(response.Sources),
		}
	}
}

// admSourceHealth maps the platform readings onto ADM's own source DTO.
func admSourceHealth(sources []httpapi.SourceStatus) []admapp.SourceHealth {
	out := make([]admapp.SourceHealth, 0, len(sources))
	for _, source := range sources {
		out = append(out, admapp.SourceHealth{
			Platform: source.Platform, Status: source.Status,
			LastUpstreamAt: source.LastUpstreamAt, CheckedAt: source.CheckedAt,
			ConsecutiveEmpty: source.ConsecutiveEmpty, LastError: source.LastError,
		})
	}
	return out
}

// dbHealthProbe reports connection pool health.
func dbHealthProbe(pool *pgxpool.Pool) func(context.Context) error {
	return func(ctx context.Context) error { return db.Ping(ctx, pool) }
}

// migrationHealthProbe reports the applied goose version and whether it is current.
func migrationHealthProbe(pool *pgxpool.Pool) func(context.Context) (int64, bool, error) {
	return func(ctx context.Context) (int64, bool, error) {
		var version int64
		if err := pool.QueryRow(ctx,
			`SELECT coalesce(max(version_id), 0) FROM goose_db_version WHERE is_applied`).
			Scan(&version); err != nil {
			return 0, false, fmt.Errorf("read goose version: %w", err)
		}
		return version, version >= expectedMigrationVersion, nil
	}
}

// riverHealthProbe reports the number of queued/running River jobs.
func riverHealthProbe(pool *pgxpool.Pool) func(context.Context) (int64, error) {
	return func(ctx context.Context) (int64, error) {
		var queued int64
		if err := pool.QueryRow(ctx,
			`SELECT count(*) FROM river.river_job
			 WHERE state IN ('available', 'pending', 'retryable', 'scheduled', 'running')`).
			Scan(&queued); err != nil {
			return 0, fmt.Errorf("count river jobs: %w", err)
		}
		return queued, nil
	}
}
