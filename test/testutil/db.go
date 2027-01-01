package testutil

// Throwaway PostgreSQL bootstrap shared by tests outside internal/*_test packages
// (Go's import-cycle and internal-package rules keep those tests on their own
// helpers, but external test packages can share these).

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"jufe-algo/internal/platform/db"
)

// NewTestDB creates and migrates a throwaway database and returns the shared
// db facade plus its DSN. Cleanup closes the facade (and drops the database).
func NewTestDB(t *testing.T) (*db.DB, string) {
	t.Helper()
	dsn := NewTestDatabase(t)
	ApplyMigrations(t, dsn)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	database, err := db.New(ctx, db.Config{URL: dsn}, logger)
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	t.Cleanup(database.Close)
	return database, dsn
}

// NewTestPool creates and migrates a throwaway database and returns a raw pool.
func NewTestPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := NewTestDatabase(t)
	ApplyMigrations(t, dsn)
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	pool, err := db.Open(ctx, dsn)
	if err != nil {
		t.Fatalf("open pool: %v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}
