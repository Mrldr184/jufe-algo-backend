package testutil

// Test-database lifecycle helpers shared by the W1 independent tests
// (test/server, test/seed). Every database is named algo_test_* and is dropped by
// the test that created it; shared evidence databases are protected by name.

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
)

var testDBSeq struct {
	sync.Mutex
	n int
}

// NewTestDatabase creates an empty database and registers its drop.
// It returns the connection URL for the new database.
func NewTestDatabase(t *testing.T) string {
	t.Helper()
	// Opt-in gate: without an explicit DSN the whole L3 test is skipped, never failed
	// (《测试怎么做》: the PR tier runs without PostgreSQL).
	_ = RequirePostgres(t, "temporary database provisioning")
	testDBSeq.Lock()
	testDBSeq.n++
	seq := testDBSeq.n
	testDBSeq.Unlock()

	name := fmt.Sprintf("%s%d_%d", TestDBPrefix, os.Getpid(), seq)
	if err := SafeTestDBName(name); err != nil {
		t.Fatalf("%v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	admin, err := pgx.Connect(ctx, PostgresDSN())
	if err != nil {
		t.Fatalf("connect maintenance database (%s): %v", PostgresDSN(), err)
	}
	defer admin.Close(ctx)
	quoted := pgx.Identifier{name}.Sanitize()
	_, _ = admin.Exec(ctx, "DROP DATABASE IF EXISTS "+quoted)
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+quoted); err != nil {
		t.Fatalf("create test database %q: %v", name, err)
	}

	t.Cleanup(func() {
		DropTestDatabase(t, name)
	})
	return DSNForDatabase(MaintenanceDSN(), name)
}

// DropTestDatabase terminates leftover sessions and drops the database.
func DropTestDatabase(t *testing.T, name string) {
	t.Helper()
	if err := SafeTestDBName(name); err != nil {
		t.Fatalf("%v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	admin, err := pgx.Connect(ctx, MaintenanceDSN())
	if err != nil {
		t.Logf("cleanup: connect maintenance: %v", err)
		return
	}
	defer admin.Close(ctx)
	_, _ = admin.Exec(ctx, "SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = $1 AND pid <> pg_backend_pid()", name)
	if _, err := admin.Exec(ctx, "DROP DATABASE IF EXISTS "+pgx.Identifier{name}.Sanitize()); err != nil {
		t.Logf("cleanup: drop %q: %v", name, err)
	}
}

// MigrateDatabase runs the built server binary's migrate subcommand against dsn.
func MigrateDatabase(t *testing.T, bin, moduleRoot, dsn string) {
	t.Helper()
	result := Run(t, bin, moduleRoot, EnvWith("DATABASE_URL="+dsn), "migrate")
	if result.ExitCode != 0 {
		t.Fatalf("migrate %s: exit=%d\nstdout=%s\nstderr=%s", dsn, result.ExitCode, result.Stdout, result.Stderr)
	}
}

// Connect opens a pgx connection to dsn and closes it at test end.
func Connect(t *testing.T, dsn string) *pgx.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatalf("connect %s: %v", dsn, err)
	}
	t.Cleanup(func() {
		closeCtx, closeCancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer closeCancel()
		_ = conn.Close(closeCtx)
	})
	return conn
}

// WaitForHTTP polls url until it answers with wantStatus or the deadline passes.
// It never sleeps blindly: each attempt is bounded by the deadline.
func WaitForHTTP(url string, wantStatus int, within time.Duration) error {
	deadline := time.Now().Add(within)
	timeout := time.After(within)
	backoff := time.Millisecond
	var lastErr error
	for {
		resp, err := httpGet(url)
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == wantStatus {
				return nil
			}
			lastErr = fmt.Errorf("status %d, want %d", resp.StatusCode, wantStatus)
		} else {
			lastErr = err
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("waited %s for %s: %w", within, url, lastErr)
		}
		// Bounded backoff: 1ms → 2ms → 4ms … capped at 50ms. This is a polling
		// deadline, not a fixed sleep used to paper over ordering (《测试怎么做》:94).
		backoff *= 2
		if backoff > 50*time.Millisecond {
			backoff = 50 * time.Millisecond
		}
		select {
		case <-time.After(backoff):
		case <-timeout:
		}
	}
}

// httpGet performs a short GET for readiness probing.
func httpGet(url string) (*http.Response, error) {
	client := &http.Client{Timeout: 2 * time.Second}
	return client.Get(url)
}
