package app

// Cross-domain read port: TASK renders the task page's「数据同步至」watermark from
// OJI's sync state (08 §2.11-8). OJI owns oj.sync_states; no other domain reads the
// oj schema directly (ADR-007/ADR-019), so this one-method Reader is the only seam.

import (
	"context"
	"time"
)

// SyncWatermarkReader is the repo-side aggregate port (one bounded SQL query).
type SyncWatermarkReader interface {
	// GlobalLastSuccessAt returns MAX(oj.sync_states.last_success_at).
	GlobalLastSuccessAt(ctx context.Context) (*time.Time, error)
}

// Reader is OJI's cross-domain read surface. It is a real named type (not an alias)
// so the composition root can hand it to another domain's port explicitly.
type Reader struct {
	states SyncWatermarkReader
}

// NewReader builds the cross-domain reader around the oj.sync_states repository.
func NewReader(states SyncWatermarkReader) *Reader { return &Reader{states: states} }

// GlobalLastSuccessAt returns the site-wide last successful sync instant, or nil
// when no sync has ever succeeded (the task page then omits data_synced_at rather
// than showing a null). A nil reader (tests) also reports nil.
func (r *Reader) GlobalLastSuccessAt(ctx context.Context) (*time.Time, error) {
	if r == nil || r.states == nil {
		return nil, nil
	}
	return r.states.GlobalLastSuccessAt(ctx)
}
