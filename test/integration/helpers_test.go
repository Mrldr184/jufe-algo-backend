//go:build integration

package integration_test

// Shared helpers for the integration tier. Every database created here is named
// algo_test_* and is dropped by the same test that created it; the shared evidence
// databases (algo, algo_w0_05, algo_w0_05_goose, jufe_w0_04, jufe_w0_04_migdir)
// are explicitly protected below and can never be dropped by these tests.

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"jufe-algo/test/testutil"
)

const testDBPrefix = "algo_test_"

// protectedDatabases are other agents' evidence databases (project owner instruction).
var protectedDatabases = map[string]bool{
	"algo":              true,
	"algo_w0_05":        true,
	"algo_w0_05_goose":  true,
	"jufe_w0_04":        true,
	"jufe_w0_04_migdir": true,
	"postgres":          true,
	"template0":         true,
	"template1":         true,
}

// maintenanceDSN is the maintenance connection used to CREATE/DROP test databases.
// There is no default: without an explicit DSN the calling test is skipped, because a
// hardcoded localhost fallback would red-line the PR tier on a runner without PostgreSQL
// (《测试怎么做》 — L3 runs nightly only).
func maintenanceDSN(t *testing.T) string {
	t.Helper()
	return testutil.RequirePostgres(t, "integration database provisioning")
}

// dsnForDatabase swaps the database name in a postgres:// URL.
func dsnForDatabase(t *testing.T, base, dbName string) string {
	t.Helper()
	idx := strings.LastIndex(base, "/")
	if idx < 0 {
		t.Fatalf("malformed DSN %q", base)
	}
	tail := base[idx+1:]
	query := ""
	if q := strings.IndexByte(tail, '?'); q >= 0 {
		query = tail[q:]
	}
	return base[:idx+1] + dbName + query
}

// ensureSafeTestDBName refuses to touch anything that is not ours.
func ensureSafeTestDBName(t *testing.T, name string) {
	t.Helper()
	if protectedDatabases[name] {
		t.Fatalf("refusing to DROP protected database %q (another agent's evidence)", name)
	}
	if !strings.HasPrefix(name, testDBPrefix) {
		t.Fatalf("refusing to DROP database %q: test databases must be prefixed %q", name, testDBPrefix)
	}
}

var dbSeq int
var dbSeqMu sync.Mutex

// sharedDSN is the database used by the read-only DDL group. It is created and
// migrated once in TestMain and dropped after m.Run() so every D test sees the
// exact same baseline.
var sharedDSN string

var sharedDBName string

// TestMain prepares the shared migrated database (D group) and guarantees cleanup.
func TestMain(m *testing.M) {
	code := func() int {
		root, err := moduleRootFromWD()
		if err != nil {
			fmt.Fprintf(os.Stderr, "integration: %v\n", err)
			return 1
		}
		bin, err := testutil.BuildBinary(root)
		if err != nil {
			fmt.Fprintf(os.Stderr, "integration: build ./cmd/server: %v\n", err)
			return 1
		}
		name, dsn, err := createDatabase()
		if err != nil {
			fmt.Fprintf(os.Stderr, "integration: create shared database: %v\n", err)
			return 1
		}
		sharedDBName = name
		sharedDSN = dsn
		defer dropDatabase(sharedDBName)
		result := runBinary(bin, root, []string{"DATABASE_URL=" + dsn}, "migrate")
		if result.ExitCode != 0 {
			fmt.Fprintf(os.Stderr, "integration: baseline migrate failed exit=%d\nstdout=%s\nstderr=%s\n",
				result.ExitCode, result.Stdout, result.Stderr)
			return 1
		}
		return m.Run()
	}()
	os.Exit(code)
}

// moduleRootFromWD finds go.mod above the current directory without a *testing.T.
func moduleRootFromWD() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, statErr := os.Stat(filepath.Join(dir, "go.mod")); statErr == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("go.mod not found above %q", dir)
		}
		dir = parent
	}
}

// createDatabase creates one fresh algo_test_* database and returns its name + DSN.
func createDatabase() (string, string, error) {
	dbSeqMu.Lock()
	dbSeq++
	seq := dbSeq
	dbSeqMu.Unlock()
	name := fmt.Sprintf("%s%d_%d", testDBPrefix, os.Getpid(), seq)
	if protectedDatabases[name] || !strings.HasPrefix(name, testDBPrefix) {
		return "", "", fmt.Errorf("refusing to create %q: name must be %s* and not protected", name, testDBPrefix)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	admin, err := pgx.Connect(ctx, maintenanceDSNNoT())
	if err != nil {
		return "", "", fmt.Errorf("connect maintenance database: %w", err)
	}
	defer admin.Close(ctx)
	quoted := pgx.Identifier{name}.Sanitize()
	if _, err := admin.Exec(ctx, "DROP DATABASE IF EXISTS "+quoted); err != nil {
		return "", "", fmt.Errorf("drop stale %q: %w", name, err)
	}
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+quoted); err != nil {
		return "", "", fmt.Errorf("create %q: %w", name, err)
	}
	return name, dsnForName(maintenanceDSNNoT(), name), nil
}

// dropDatabase terminates leftover sessions and drops the database (guard-checked).
func dropDatabase(name string) {
	if name == "" || protectedDatabases[name] || !strings.HasPrefix(name, testDBPrefix) {
		fmt.Fprintf(os.Stderr, "integration: REFUSING to drop %q\n", name)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	conn, err := pgx.Connect(ctx, maintenanceDSNNoT())
	if err != nil {
		fmt.Fprintf(os.Stderr, "integration: cleanup connect: %v\n", err)
		return
	}
	defer conn.Close(ctx)
	_, _ = conn.Exec(ctx, "SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = $1 AND pid <> pg_backend_pid()", name)
	if _, err := conn.Exec(ctx, "DROP DATABASE IF EXISTS "+pgx.Identifier{name}.Sanitize()); err != nil {
		fmt.Fprintf(os.Stderr, "integration: cleanup drop %q: %v\n", name, err)
	}
}

// maintenanceDSNNoT is maintenanceDSN without a *testing.T.
func maintenanceDSNNoT() string { return testutil.PostgresDSN() }

// dsnForName swaps the database name in the maintenance URL.
func dsnForName(base, name string) string {
	idx := strings.LastIndex(base, "/")
	if idx < 0 {
		return base
	}
	tail := base[idx+1:]
	query := ""
	if q := strings.IndexByte(tail, '?'); q >= 0 {
		query = tail[q:]
	}
	return base[:idx+1] + name + query
}

// runBinary executes the built binary with an explicit env, without a *testing.T.
func runBinary(bin, dir string, env []string, args ...string) testutil.RunResult {
	cmd := exec.Command(bin, args...)
	cmd.Dir = dir
	cmd.Env = append(testutil.CleanEnv(), env...)
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	result := testutil.RunResult{Stdout: stdout.String(), Stderr: stderr.String()}
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			result.ExitCode = exitErr.ExitCode()
		} else {
			result.ExitCode = -1
		}
	}
	return result
}

// newTestDatabase creates a fresh empty database and registers its cleanup.
func newTestDatabase(t *testing.T) string {
	t.Helper()
	dbSeqMu.Lock()
	dbSeq++
	seq := dbSeq
	dbSeqMu.Unlock()
	name := fmt.Sprintf("%s%d_%d", testDBPrefix, os.Getpid(), seq)
	ensureSafeTestDBName(t, name)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	admin, err := pgx.Connect(ctx, maintenanceDSN(t))
	if err != nil {
		t.Fatalf("connect maintenance database: %v", err)
	}
	defer admin.Close(ctx)

	if _, err := admin.Exec(ctx, "DROP DATABASE IF EXISTS "+pgx.Identifier{name}.Sanitize()); err != nil {
		t.Fatalf("drop stale test database %q: %v", name, err)
	}
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+pgx.Identifier{name}.Sanitize()); err != nil {
		t.Fatalf("create test database %q: %v", name, err)
	}

	dsn := dsnForDatabase(t, maintenanceDSN(t), name)
	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cleanupCancel()
		conn, connErr := pgx.Connect(cleanupCtx, maintenanceDSN(t))
		if connErr != nil {
			t.Logf("cleanup: connect maintenance: %v", connErr)
			return
		}
		defer conn.Close(cleanupCtx)
		ensureSafeTestDBName(t, name)
		// Terminate leftover sessions before dropping.
		_, _ = conn.Exec(cleanupCtx,
			"SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = $1 AND pid <> pg_backend_pid()", name)
		if _, dropErr := conn.Exec(cleanupCtx, "DROP DATABASE IF EXISTS "+pgx.Identifier{name}.Sanitize()); dropErr != nil {
			t.Logf("cleanup: drop %q: %v", name, dropErr)
		}
	})
	return dsn
}

// connect opens a pool-less single connection to dsn and closes it at test end.
func connect(t *testing.T, dsn string) *pgx.Conn {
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

// scalarInt runs a single-value count query.
func scalarInt(t *testing.T, conn *pgx.Conn, query string, args ...any) int {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	var value int
	if err := conn.QueryRow(ctx, query, args...).Scan(&value); err != nil {
		t.Fatalf("query %q: %v", query, err)
	}
	return value
}

// stringSet returns the first column of all rows as a set.
func stringSet(t *testing.T, conn *pgx.Conn, query string, args ...any) map[string]bool {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	rows, err := conn.Query(ctx, query, args...)
	if err != nil {
		t.Fatalf("query %q: %v", query, err)
	}
	defer rows.Close()
	out := map[string]bool{}
	for rows.Next() {
		var value string
		if scanErr := rows.Scan(&value); scanErr != nil {
			t.Fatalf("scan: %v", scanErr)
		}
		out[value] = true
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows: %v", err)
	}
	return out
}
