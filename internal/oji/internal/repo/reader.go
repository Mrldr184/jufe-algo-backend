package repo

// SyncStateReader implements OJI's global sync-watermark read port (08 §2.11-8).
//
// It is a site-wide read-only aggregate over the two places OJI records a
// successful sync: oj.sync_states (server scrapes) and oj.plugin_sync_runs
// (browser-plugin pushes). It never touches OJD's fact tables or any other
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

// GlobalLastSuccessAt returns the site-wide last successful sync instant: the
// later of the server watermark (MAX(oj.sync_states.last_success_at)) and the
// plugin watermark (MAX(oj.plugin_sync_runs.finished_at) of SUCCEEDED runs).
// Plugin platforms (LUOGU / QOJ) never update sync_states, so reading the server
// table alone would leave「数据同步至」stale for plugin-only users. nil means no
// source has recorded a successful sync yet.
func (r *SyncStateReader) GlobalLastSuccessAt(ctx context.Context) (*time.Time, error) {
	queries := r.queriesFor(ctx)
	server, err := queries.GlobalLastSuccessAt(ctx)
	if err != nil {
		return nil, fmt.Errorf("oji: global sync watermark: %w", err)
	}
	plugin, err := queries.GlobalPluginLastSuccessAt(ctx)
	if err != nil {
		return nil, fmt.Errorf("oji: global plugin watermark: %w", err)
	}
	return latestInstant(sqlMaxInstant(server), sqlMaxInstant(plugin)), nil
}
