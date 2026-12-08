package repo

// SyncStateReader implements OJI's global sync-watermark read port (08 §2.11-8).
//
// The query is a site-wide read-only aggregate over oj.sync_states (bounded by the
// number of bound accounts), so it never touches OJD's fact tables or any other
// domain's schema. sqlc cannot infer the type of a max() aggregate and emits
// interface{}, so the repo asserts time.Time and maps SQL NULL to nil — the same
// treatment OJD's timeOrNil applies to max(submitted_at).

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"jufe-algo/internal/oji/app"
	ojirepo "jufe-algo/internal/oji/internal/repo/db"
	"jufe-algo/internal/platform/tx"
)

var _ app.SyncWatermarkReader = (*SyncStateReader)(nil)

// SyncStateReader reads oj.sync_states.
type SyncStateReader struct {
	queries *ojirepo.Queries
}

// NewSyncStateReader builds the reader around a pgx pool.
func NewSyncStateReader(pool *pgxpool.Pool) *SyncStateReader {
	return &SyncStateReader{queries: ojirepo.New(pool)}
}

// queriesFor returns the sqlc handle bound to the ambient tx, or the pool.
func (r *SyncStateReader) queriesFor(ctx context.Context) *ojirepo.Queries {
	if ambient, ok := tx.FromContext(ctx); ok {
		return ojirepo.New(ambient)
	}
	return r.queries
}

// GlobalLastSuccessAt returns MAX(oj.sync_states.last_success_at); nil means no
// successful sync has been recorded yet.
func (r *SyncStateReader) GlobalLastSuccessAt(ctx context.Context) (*time.Time, error) {
	value, err := r.queriesFor(ctx).GlobalLastSuccessAt(ctx)
	if err != nil {
		return nil, fmt.Errorf("oji: global sync watermark: %w", err)
	}
	at, ok := value.(time.Time)
	if !ok {
		return nil, nil // SQL NULL: the site has no successful sync yet
	}
	utc := at.UTC()
	return &utc, nil
}
