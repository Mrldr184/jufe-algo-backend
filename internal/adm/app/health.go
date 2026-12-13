package app

// System health port (ADM diagnostics).
//
// The shape mirrors the /healthz body fixed by 08 §2.3, but it is declared here as
// the domain's own DTO: the composition root adapts platform/httpapi.HealthResponse
// onto it, so ADM never imports the HTTP layer and the probe logic keeps exactly one
// implementation (httpapi.Snapshot).

import (
	"context"
	"time"
)

// HealthSnapshot is one system health reading.
type HealthSnapshot struct {
	Status           string
	DB               string
	MigrationVersion int64
	MigrationOK      bool
	RiverQueued      int64
	Version          string
	// Sources is the per-platform upstream freshness (08 §2.7-8). The ADMIN endpoint
	// carries it; /healthz does not (see httpapi.HealthDeps.Sources).
	Sources []SourceHealth
}

// SourceHealth is one upstream data-source reading (oj.source_health).
type SourceHealth struct {
	Platform         string
	Status           string
	LastUpstreamAt   *time.Time
	CheckedAt        *time.Time
	ConsecutiveEmpty int
	LastError        *string
}

// HealthProvider collects the current snapshot (implemented in cmd/server on top of
// httpapi.Snapshot). A nil provider degrades to 503, never to a fabricated "ok".
type HealthProvider func(ctx context.Context) HealthSnapshot
