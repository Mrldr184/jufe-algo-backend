package adm

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	admrepo "jufe-algo/internal/adm/internal/repo/db"
	"jufe-algo/internal/platform/configreader"
)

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
