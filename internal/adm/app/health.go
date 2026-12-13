package app

// System health port (ADM diagnostics).
//
// The shape mirrors the /healthz body fixed by 08 §2.3, but it is declared here as
// the domain's own DTO: the composition root adapts platform/httpapi.HealthResponse
// onto it, so ADM never imports the HTTP layer and the probe logic keeps exactly one
// implementation (httpapi.Snapshot).

import "context"

// HealthSnapshot is one system health reading.
type HealthSnapshot struct {
	Status           string
	DB               string
	MigrationVersion int64
	MigrationOK      bool
	RiverQueued      int64
	Version          string
}

// HealthProvider collects the current snapshot (implemented in cmd/server on top of
// httpapi.Snapshot). A nil provider degrades to 503, never to a fabricated "ok".
type HealthProvider func(ctx context.Context) HealthSnapshot
