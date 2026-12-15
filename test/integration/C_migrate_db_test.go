//go:build integration

package integration_test

// Group C (integration tier) — migrate CLI against real PostgreSQL.
// Spec: task-20 acceptance c/d/e + 《数据长什么样》 (single goose directory) + 06 W0-15
// ("空库一次建齐 12 schema / 44 表 + 2 本域只读视图"；不建跨域只读视图（ADR-019），
// ojdata 读模型视图见 ADR-029) + 《本地跑起来》 (empty/duplicate runs).

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"jufe-algo/test/testutil"
)

// riverManagedTables are the tables rivermigrate owns (07:296 lists river_job,
// river_leader, river_queue, river_periodic_job "等"; the installed River version
// also creates river_migration / river_notification). They must exist only in the
// river schema and must never be hand-written in the baseline DDL.
var riverManagedTables = map[string]bool{
	"river_job":          true,
	"river_leader":       true,
	"river_queue":        true,
	"river_migration":    true,
	"river_notification": true,
	"river_periodic_job": true,
}

// runMigrateOK runs migrate with the repository migrations dir and requires exit 0.
func runMigrateOK(t *testing.T, bin, root, dsn string, extraEnv []string, extraArgs ...string) testutil.RunResult {
	t.Helper()
	env := append([]string{"DATABASE_URL=" + dsn}, extraEnv...)
	args := append([]string{"migrate"}, extraArgs...)
	result := testutil.Run(t, bin, root, testutil.EnvWith(env...), args...)
	if result.ExitCode != 0 {
		t.Fatalf("migrate exit = %d, want 0\nstdout=%s\nstderr=%s", result.ExitCode, result.Stdout, result.Stderr)
	}
	return result
}

// TestMigrateFreshDatabaseAppliesBaseline covers task-20 (c) + 06 W0-15:
// a correct dir against a fresh database exits 0 and produces 12 schemas / 44 tables
// + 2 ojdata read-model views (ADR-029), leaving only goose metadata in public.
func TestMigrateFreshDatabaseAppliesBaseline(t *testing.T) {
	bin := testutil.Binary(t)
	root := testutil.ModuleRoot(t)
	dsn := newTestDatabase(t)

	runMigrateOK(t, bin, root, dsn, nil)

	conn := connect(t, dsn)
	schemas := scalarInt(t, conn, "SELECT count(*) FROM pg_namespace WHERE nspname IN "+
		"('platform','iam','org','team','oj','ojdata','task','culture','content','export','ops','river')")
	if schemas != 12 {
		t.Fatalf("business schema count = %d, want 12 (07:13)", schemas)
	}
	tables := scalarInt(t, conn, "SELECT count(*) FROM pg_tables WHERE schemaname IN "+
		"('platform','iam','org','team','oj','ojdata','task','culture','content','export','ops')")
	if tables != 44 {
		t.Fatalf("business table count = %d, want 44 (07:14：00005 删 3 张派生表、加 1 张平台快照表；00006 加 oj.source_health)", tables)
	}
	// 《数据长什么样》: "部署 jufe-algo migrate：goose up → River migrate → 校验 schema 版本".
	// So after the migrate command the river schema MUST hold the River-managed tables
	// (they come from rivermigrate, not from the hand-written baseline DDL — 07:296).
	riverTables := stringSet(t, conn, "SELECT tablename FROM pg_tables WHERE schemaname = 'river'")
	if len(riverTables) == 0 {
		t.Fatalf("river schema is empty after migrate; 《数据长什么样》 requires goose up → River migrate")
	}
	for name := range riverTables {
		if !riverManagedTables[name] {
			t.Fatalf("unexpected table %q in the river schema; only rivermigrate-owned tables belong there (07:296)", name)
		}
	}
	if !riverTables["river_job"] {
		t.Fatalf("river_job missing from the river schema: %v", riverTables)
	}
	// "应用不手写": the baseline DDL must not create river tables itself (07:296).
	ddl, readErr := os.ReadFile(filepath.Join(testutil.ModuleRoot(t), "migrations", "00001_init.sql"))
	if readErr != nil {
		t.Fatalf("read baseline DDL: %v", readErr)
	}
	if strings.Contains(string(ddl), "CREATE TABLE river.") {
		t.Fatalf("00001_init.sql creates river tables by hand; they must come from rivermigrate (07:296)")
	}
	// River objects must not leak into public (the schema setting is the documented trap).
	publicRiver := scalarInt(t, conn, "SELECT count(*) FROM pg_tables WHERE schemaname = 'public' AND tablename LIKE 'river\\_%'")
	if publicRiver != 0 {
		t.Fatalf("river tables leaked into public: %d (both rivermigrate and river client schemas must be \"river\")", publicRiver)
	}
	// ADR-029 收窄 ADR-019：允许 ojdata 的本域读模型视图，仍然禁止跨域只读视图。
	views := stringSet(t, conn, "SELECT schemaname || '.' || viewname FROM pg_views WHERE schemaname IN "+
		"('platform','iam','org','team','oj','ojdata','task','culture','content','export','ops','river')")
	wantViews := []string{"ojdata.v_platform_totals", "ojdata.v_solved_problems"}
	for _, name := range wantViews {
		if !views[name] {
			t.Errorf("view %q missing (ADR-029)", name)
		}
	}
	if len(views) != len(wantViews) {
		t.Fatalf("view set = %v, want exactly %v (ADR-029: 只允许 ojdata 本域读模型视图)", views, wantViews)
	}

	publicTables := stringSet(t, conn, "SELECT tablename FROM pg_tables WHERE schemaname = 'public'")
	for name := range publicTables {
		if name != "goose_db_version" {
			t.Fatalf("unexpected table %q in public; only goose metadata is allowed there", name)
		}
	}
	if !publicTables["goose_db_version"] {
		t.Fatalf("goose_db_version missing from public; the goose provider did not run")
	}
}

// TestMigrateIsIdempotent covers task-20 (d): a second run exits 0 and applies nothing.
func TestMigrateIsIdempotent(t *testing.T) {
	bin := testutil.Binary(t)
	root := testutil.ModuleRoot(t)
	dsn := newTestDatabase(t)

	runMigrateOK(t, bin, root, dsn, nil)
	conn := connect(t, dsn)
	tablesAfterFirst := scalarInt(t, conn, "SELECT count(*) FROM pg_tables WHERE schemaname IN "+
		"('platform','iam','org','team','oj','ojdata','task','culture','content','export','ops')")
	versionsAfterFirst := scalarInt(t, conn, "SELECT count(*) FROM public.goose_db_version")

	for attempt := 2; attempt <= 3; attempt++ {
		result := runMigrateOK(t, bin, root, dsn, nil)
		// The no-op run must report zero applied migrations (task-20 d). The log is
		// structured JSON today ("applied":0) but the acceptance text says "applied=0",
		// so both spellings are accepted.
		combined := result.Combined()
		if !strings.Contains(combined, "\"applied\":0") && !strings.Contains(combined, "applied=0") {
			t.Fatalf("attempt %d: expected applied=0 on a no-op run (task-20 d); got:\n%s", attempt, combined)
		}
		tablesNow := scalarInt(t, conn, "SELECT count(*) FROM pg_tables WHERE schemaname IN "+
			"('platform','iam','org','team','oj','ojdata','task','culture','content','export','ops')")
		if tablesNow != tablesAfterFirst {
			t.Fatalf("attempt %d: table count changed %d -> %d; migrate is not idempotent", attempt, tablesAfterFirst, tablesNow)
		}
		versionsNow := scalarInt(t, conn, "SELECT count(*) FROM public.goose_db_version")
		if versionsNow != versionsAfterFirst {
			t.Fatalf("attempt %d: goose_db_version rows changed %d -> %d; duplicate version rows were inserted",
				attempt, versionsAfterFirst, versionsNow)
		}
	}
}

// TestMigrateFlagOverridesEnv covers task-20 "flag > env > default": a broken env
// value is overridden by a correct -migrations flag.
func TestMigrateFlagOverridesEnv(t *testing.T) {
	bin := testutil.Binary(t)
	root := testutil.ModuleRoot(t)
	dsn := newTestDatabase(t)
	broken := filepath.Join(t.TempDir(), "no-such-migrations")

	env := []string{"DATABASE_URL=" + dsn, "MIGRATIONS_DIR=" + broken}
	result := testutil.Run(t, bin, root, testutil.EnvWith(env...), "migrate", "-migrations", "migrations")
	if result.ExitCode != 0 {
		t.Fatalf("migrate with a valid -migrations flag and a broken MIGRATIONS_DIR exit = %d, want 0 (flag must win)\nstdout=%s\nstderr=%s",
			result.ExitCode, result.Stdout, result.Stderr)
	}
	if strings.Contains(result.Combined(), broken) {
		t.Fatalf("the broken env directory %q must not be used when the flag is present; got:\n%s", broken, result.Combined())
	}

	conn := connect(t, dsn)
	tables := scalarInt(t, conn, "SELECT count(*) FROM pg_tables WHERE schemaname IN "+
		"('platform','iam','org','team','oj','ojdata','task','culture','content','export','ops')")
	if tables != 44 {
		t.Fatalf("table count = %d, want 44 after a flag-driven migrate", tables)
	}
}

// TestMigrateFlagLosesToBrokenFlag covers the mirror case: a broken flag must not
// silently fall back to the valid env value.
func TestMigrateFlagLosesToBrokenEnvironment(t *testing.T) {
	bin := testutil.Binary(t)
	root := testutil.ModuleRoot(t)
	dsn := newTestDatabase(t)
	broken := filepath.Join(t.TempDir(), "no-such-migrations")

	env := []string{"DATABASE_URL=" + dsn, "MIGRATIONS_DIR=" + filepath.Join(root, "migrations")}
	result := testutil.Run(t, bin, root, testutil.EnvWith(env...), "migrate", "-migrations", broken)
	if result.ExitCode == 0 {
		t.Fatalf("migrate with a broken -migrations flag exit = 0, want non-zero (must not fall back to env)\nstdout=%s\nstderr=%s",
			result.Stdout, result.Stderr)
	}
	conn := connect(t, dsn)
	tables := scalarInt(t, conn, "SELECT count(*) FROM pg_tables WHERE schemaname IN "+
		"('platform','iam','org','team','oj','ojdata','task','culture','content','export','ops')")
	if tables != 0 {
		t.Fatalf("table count = %d, want 0 — nothing should have been migrated", tables)
	}
}

// TestMigrateUnreachableDatabaseFails covers the boundary: a valid migrations dir
// plus an unreachable DSN must fail instead of reporting success.
func TestMigrateUnreachableDatabaseFails(t *testing.T) {
	bin := testutil.Binary(t)
	root := testutil.ModuleRoot(t)
	// Port 1 is never a PostgreSQL server.
	dsn := "postgres://postgres:dev@127.0.0.1:1/algo_test_unreachable?sslmode=disable&connect_timeout=2"

	result := testutil.Run(t, bin, root, testutil.EnvWith("DATABASE_URL="+dsn), "migrate")
	if result.ExitCode == 0 {
		t.Fatalf("migrate exit = 0 against an unreachable database: must fail\nstdout=%s\nstderr=%s", result.Stdout, result.Stderr)
	}
}
