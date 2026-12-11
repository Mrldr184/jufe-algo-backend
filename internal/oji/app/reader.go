package app

// Cross-domain read port: TASK renders the task page's「数据同步至」watermark from
// OJI's sync state (08 §2.11-8), and OJD decides PlatformRow.Bound from OJI's
// binding relation (statistics/platforms). OJI owns oj.sync_states and
// oj.platform_accounts; no other domain reads the oj schema directly
// (ADR-007/ADR-019), so this Reader is the only seam.

import (
	"context"
	"time"
)

// SyncWatermarkReader is the repo-side aggregate port (one bounded SQL query).
type SyncWatermarkReader interface {
	// GlobalLastSuccessAt returns MAX(oj.sync_states.last_success_at).
	GlobalLastSuccessAt(ctx context.Context) (*time.Time, error)
}

// BoundPlatformReader is the repo-side binding port.
type BoundPlatformReader interface {
	// ListBoundPlatforms returns the platforms where the user has a syncable
	// account — a server-side binding or a live browser-plugin authorization —
	// ordered by platform.
	ListBoundPlatforms(ctx context.Context, userID string) ([]string, error)
}

// Reader is OJI's cross-domain read surface. It is a real named type (not an alias)
// so the composition root can hand it to another domain's port explicitly.
type Reader struct {
	states SyncWatermarkReader
	bound  BoundPlatformReader
}

// NewReader builds the cross-domain reader around the oj repositories.
func NewReader(states SyncWatermarkReader, bound BoundPlatformReader) *Reader {
	return &Reader{states: states, bound: bound}
}

// GlobalLastSuccessAt returns the site-wide last successful sync instant across
// both ingestion paths (server scrapes and plugin pushes), or nil when neither has
// ever succeeded (the task page then omits data_synced_at rather than showing a
// null). A nil reader (tests) also reports nil.
func (r *Reader) GlobalLastSuccessAt(ctx context.Context) (*time.Time, error) {
	if r == nil || r.states == nil {
		return nil, nil
	}
	return r.states.GlobalLastSuccessAt(ctx)
}

// ListBoundPlatforms returns the user's bound platform codes (upper-snake, the
// same spelling OJD stores). A nil reader reports no bindings so tests without
// OJI still compile; production always wires the real reader.
func (r *Reader) ListBoundPlatforms(ctx context.Context, userID string) ([]string, error) {
	if r == nil || r.bound == nil {
		return nil, nil
	}
	return r.bound.ListBoundPlatforms(ctx, userID)
}
