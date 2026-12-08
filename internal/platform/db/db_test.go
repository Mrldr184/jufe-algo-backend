package db

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

func TestParseConfigDefaults(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		cfg      Config
		wantErr  bool
		wantMax  int32
		wantMin  int32
		wantLock string
	}{
		{
			name:     "explicit values",
			cfg:      Config{URL: "postgres://u:p@127.0.0.1:5432/db", MaxConns: 7, MinConns: 2, LockTimeout: 3 * time.Second},
			wantMax:  7,
			wantMin:  2,
			wantLock: "3000ms",
		},
		{
			name:     "defaults applied",
			cfg:      Config{URL: "postgres://u:p@127.0.0.1:5432/db"},
			wantMax:  DefaultMaxConns,
			wantMin:  DefaultMinConns,
			wantLock: "4000ms",
		},
		{
			name:     "invalid min greater than max falls back",
			cfg:      Config{URL: "postgres://u:p@127.0.0.1:5432/db", MaxConns: 4, MinConns: 9},
			wantMax:  4,
			wantMin:  DefaultMinConns,
			wantLock: "4000ms",
		},
		{name: "missing url", cfg: Config{}, wantErr: true},
		{name: "malformed url", cfg: Config{URL: "://bad"}, wantErr: true},
	}
	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got, err := parseConfig(tc.cfg)
			if tc.wantErr {
				if err == nil {
					t.Fatal("expected error, got nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("parseConfig: %v", err)
			}
			if got.MaxConns != tc.wantMax || got.MinConns != tc.wantMin {
				t.Fatalf("conns = %d/%d, want %d/%d", got.MaxConns, got.MinConns, tc.wantMax, tc.wantMin)
			}
			if lock := got.ConnConfig.RuntimeParams["lock_timeout"]; lock != tc.wantLock {
				t.Fatalf("lock_timeout = %q, want %q", lock, tc.wantLock)
			}
		})
	}
}

func TestNilPoolPing(t *testing.T) {
	t.Parallel()
	if err := Ping(context.Background(), nil); err == nil {
		t.Fatal("Ping(nil) = nil error, want error")
	}
	var d *DB
	if err := d.Ping(context.Background()); err == nil {
		t.Fatal("(*DB)(nil).Ping() = nil error, want error")
	}
	if d.Stats() != nil {
		t.Fatal("(*DB)(nil).Stats() != nil")
	}
	d.Close() // must not panic
}

// TestIntegrationDB is the W1-B04 integration smoke: it only runs when
// JUFE_TEST_POSTGRES_DSN is set (nightly / W0-04 smoke), so PR CI stays DB-free.
func TestIntegrationDB(t *testing.T) {
	dsn := os.Getenv("JUFE_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("JUFE_TEST_POSTGRES_DSN not set; skipping DB integration smoke")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	d, err := New(ctx, Config{URL: dsn, MaxConns: 4, MinConns: 0, LockTimeout: 3 * time.Second}, nil)
	if err != nil {
		t.Fatalf("New(): %v", err)
	}
	defer d.Close()
	if err := d.Ping(ctx); err != nil {
		t.Fatalf("Ping(): %v", err)
	}
	if stats := d.Stats(); stats == nil || stats.MaxConns() != 4 {
		t.Fatalf("Stats() max = %v", stats)
	}
	// lock_timeout must be applied on every pooled connection.
	var lockTimeout string
	if err := d.Querier(ctx).QueryRow(ctx, "SHOW lock_timeout").Scan(&lockTimeout); err != nil {
		t.Fatalf("SHOW lock_timeout: %v", err)
	}
	if lockTimeout != "3s" {
		t.Fatalf("lock_timeout = %q, want 3s", lockTimeout)
	}
	// Commit path.
	if err := d.WithTx(ctx, func(txCtx context.Context) error {
		var one int
		return d.Querier(txCtx).QueryRow(txCtx, "SELECT 1").Scan(&one)
	}); err != nil {
		t.Fatalf("WithTx commit: %v", err)
	}
	// Rollback path restores the transaction-visible state.
	if err := d.WithTx(ctx, func(txCtx context.Context) error {
		return errRollbackProbe
	}); err == nil {
		t.Fatal("WithTx with error returned nil")
	}
	var pool *pgxpool.Pool = d.Pool()
	if pool == nil {
		t.Fatal("Pool() = nil")
	}
}

var errRollbackProbe = errTest("forced rollback")

type errTest string

func (e errTest) Error() string { return string(e) }
