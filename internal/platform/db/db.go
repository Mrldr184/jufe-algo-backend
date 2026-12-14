// Package db owns the PostgreSQL connection pool and the transaction facade.
//
// Design sources: 《代码怎么组织》 #4/#7, 《代码怎么组织》 (transaction + lock_timeout), 《本地跑起来》,
// 06 W1-B04/B05. The pool is created by the composition root; nothing here is
// package-level global state.
package db

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"jufe-algo/internal/platform/tx"
)

// Defaults mirror config defaults; New callers pass explicit values.
const (
	DefaultMaxConns    int32 = 10
	DefaultMinConns    int32 = 1
	DefaultLockTimeout       = 4 * time.Second
)

// Config is the pool configuration resolved by platform/config (W1-B04).
type Config struct {
	URL         string
	MaxConns    int32
	MinConns    int32
	LockTimeout time.Duration
}

// Querier is the sqlc-compatible slice of pgx: satisfied by both *pgxpool.Pool
// and pgx.Tx, so repositories can join the ambient transaction transparently.
type Querier interface {
	Exec(ctx context.Context, sql string, arguments ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// DB is the pool + transaction facade handed to repositories and usecases.
type DB struct {
	pool   *pgxpool.Pool
	tx     *tx.Manager
	logger *slog.Logger
}

// New opens the pool, applies pool-level settings and verifies connectivity.
func New(ctx context.Context, cfg Config, logger *slog.Logger) (*DB, error) {
	if logger == nil {
		logger = slog.Default()
	}
	pool, err := openPool(ctx, cfg)
	if err != nil {
		return nil, err
	}
	return &DB{pool: pool, tx: tx.NewManager(pool, logger), logger: logger}, nil
}

// openPool parses cfg, applies pool/lock_timeout settings, creates and pings.
func openPool(ctx context.Context, cfg Config) (*pgxpool.Pool, error) {
	poolCfg, err := parseConfig(cfg)
	if err != nil {
		return nil, err
	}
	pool, err := pgxpool.NewWithConfig(ctx, poolCfg)
	if err != nil {
		return nil, fmt.Errorf("create connection pool: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping database: %w", err)
	}
	return pool, nil
}

// parseConfig applies connection-count and lock_timeout defaults.
// lock_timeout is set per connection via RuntimeParams so every pooled
// session inherits it (《代码怎么组织》: 池级 lock_timeout 3~5s).
func parseConfig(cfg Config) (*pgxpool.Config, error) {
	if cfg.URL == "" {
		return nil, errors.New("database URL is required")
	}
	maxConns, minConns := cfg.MaxConns, cfg.MinConns
	if maxConns == 0 && minConns == 0 {
		// Zero-value Config: apply both defaults.
		maxConns, minConns = DefaultMaxConns, DefaultMinConns
	} else {
		if maxConns <= 0 {
			maxConns = DefaultMaxConns
		}
		if minConns < 0 || minConns > maxConns {
			minConns = DefaultMinConns
		}
	}
	lockTimeout := cfg.LockTimeout
	if lockTimeout <= 0 {
		lockTimeout = DefaultLockTimeout
	}
	poolCfg, err := pgxpool.ParseConfig(cfg.URL)
	if err != nil {
		return nil, fmt.Errorf("parse database URL: %w", err)
	}
	poolCfg.MaxConns = maxConns
	poolCfg.MinConns = minConns
	if poolCfg.ConnConfig.RuntimeParams == nil {
		poolCfg.ConnConfig.RuntimeParams = make(map[string]string, 1)
	}
	// Postgres accepts "4s"; keep the Go duration string form for readability.
	poolCfg.ConnConfig.RuntimeParams["lock_timeout"] = fmt.Sprintf("%dms", lockTimeout.Milliseconds())
	return poolCfg, nil
}

// Pool exposes the raw pool for River (W1-B21) and migrations.
func (d *DB) Pool() *pgxpool.Pool { return d.pool }

// Ping reports database health for /healthz (W1-B17).
func (d *DB) Ping(ctx context.Context) error {
	if d == nil || d.pool == nil {
		return errors.New("database pool is nil")
	}
	return d.pool.Ping(ctx)
}

// Close releases all pooled connections (last step of shutdown, 《代码怎么组织》).
func (d *DB) Close() {
	if d != nil && d.pool != nil {
		d.pool.Close()
	}
}

// WithTx runs fn inside a transaction; nested calls reuse the outer one.
func (d *DB) WithTx(ctx context.Context, fn func(context.Context) error) error {
	return d.tx.WithTx(ctx, fn)
}

// AfterCommit registers a post-commit hook (see platform/tx).
func (d *DB) AfterCommit(ctx context.Context, fn tx.Hook) error {
	return tx.AfterCommit(ctx, fn)
}

// WithoutTx strips the ambient transaction before spawning goroutines/workers.
func (d *DB) WithoutTx(ctx context.Context) context.Context {
	return tx.WithoutTx(ctx)
}

// Querier returns the transaction carried by ctx, or the pool when none is
// active — repositories pass it straight to sqlc's New() (《代码怎么组织》).
func (d *DB) Querier(ctx context.Context) Querier {
	if pgxTx, ok := tx.FromContext(ctx); ok {
		return pgxTx
	}
	return d.pool
}

// Stats exposes pool counters for metrics (W1-B03).
func (d *DB) Stats() *pgxpool.Stat {
	if d == nil || d.pool == nil {
		return nil
	}
	return d.pool.Stat()
}

// Open opens a pool from a bare DSN for one-shot commands (migrate/seed) and
// tests; the serve path uses New with the full Config.
func Open(ctx context.Context, databaseURL string) (*pgxpool.Pool, error) {
	cfg, err := parseConfig(Config{URL: databaseURL})
	if err != nil {
		return nil, err
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("create connection pool: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping database: %w", err)
	}
	return pool, nil
}

// Ping pings a pool for /healthz and one-shot checks without the DB facade.
func Ping(ctx context.Context, pool *pgxpool.Pool) error {
	if pool == nil {
		return errors.New("database pool is nil")
	}
	return pool.Ping(ctx)
}
