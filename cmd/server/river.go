package main

// River migrations + post-migration schema assertions (W1-B18, I-34).
//
// Two independent schema settings exist and BOTH must be "river":
//   1. rivermigrate.Config{Schema: "river"}  (this file)
//   2. river.Config{Schema: "river"}         (W1-B21 client wiring)
// If either is omitted River silently falls back to the connection search_path
// (public) and still reports success — that is I-34. rivermigrate does NOT
// create the schema, so 00001_init.sql pre-creates it; the assertion below
// proves nothing leaked into public.

import (
	"context"
	"fmt"
	"log/slog"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river/riverdriver/riverpgxv5"
	"github.com/riverqueue/river/rivermigrate"
)

const (
	// riverSchema is the only schema River objects may live in (《数据长什么样》, I-34).
	riverSchema = "river"

	// gooseMigrationsTable is created by goose itself in the default schema.
	gooseMigrationsTable = "goose_db_version"
)

// businessSchemas is the 12-schema contract from 《数据长什么样》 (river included).
var businessSchemas = []string{
	"platform", "iam", "org", "team", "oj", "ojdata",
	"task", "culture", "content", "export", "ops", riverSchema,
}

// applyRiverMigrations runs rivermigrate up against the river schema and
// returns how many River migrations were newly applied.
func applyRiverMigrations(ctx context.Context, pool *pgxpool.Pool, logger *slog.Logger) (int, error) {
	migrator, err := rivermigrate.New(
		riverpgxv5.New(pool),
		&rivermigrate.Config{Schema: riverSchema, Logger: logger}, // I-34 setting #1
	)
	if err != nil {
		return 0, fmt.Errorf("create river migrator: %w", err)
	}
	result, err := migrator.Migrate(ctx, rivermigrate.DirectionUp, &rivermigrate.MigrateOpts{})
	if err != nil {
		return 0, fmt.Errorf("apply river migrations (schema %q): %w", riverSchema, err)
	}
	version := 0
	if n := len(result.Versions); n > 0 {
		version = result.Versions[n-1].Version
	}
	logger.Info("migrate: river done", "schema", riverSchema,
		"applied", len(result.Versions), "version", version)
	return len(result.Versions), nil
}

// verifyMigrationState asserts the post-migrate invariants that make a silent
// schema drift impossible to miss:
//
//  1. no river% table may exist in public (I-34; this is the assertion that
//     catches a missing rivermigrate.Config{Schema} setting),
//  2. river.river_job must exist (the river schema really was migrated),
//  3. all 12 schemas from 《数据长什么样》 must exist (goose baseline ran),
//  4. goose reports at least one applied migration.
func verifyMigrationState(ctx context.Context, pool *pgxpool.Pool, logger *slog.Logger) error {
	publicRiverTables, err := countPublicRiverTables(ctx, pool)
	if err != nil {
		return err
	}
	if err := assertRiverJobExists(ctx, pool); err != nil {
		return err
	}
	if err := assertBusinessSchemasExist(ctx, pool); err != nil {
		return err
	}
	gooseVersion, err := readGooseVersion(ctx, pool)
	if err != nil {
		return err
	}
	logger.Info("migrate: verified", "schemas", len(businessSchemas),
		"public_river_tables", publicRiverTables, "goose_version", gooseVersion)
	return nil
}

// countPublicRiverTables returns how many river% tables leaked into public.
// A non-zero value proves a missing river schema setting (I-34).
func countPublicRiverTables(ctx context.Context, pool *pgxpool.Pool) (int, error) {
	var count int
	if err := pool.QueryRow(ctx,
		`SELECT count(*) FROM pg_tables WHERE schemaname = 'public' AND tablename LIKE 'river%'`).
		Scan(&count); err != nil {
		return 0, fmt.Errorf("verify: count public river tables: %w", err)
	}
	if count != 0 {
		return 0, fmt.Errorf(
			"verify: found %d river%% table(s) in schema public: the river schema setting is missing "+
				"(I-34: set BOTH rivermigrate.Config{Schema:%q} and river.Config{Schema:%q})",
			count, riverSchema, riverSchema)
	}
	return count, nil
}

// assertRiverJobExists proves rivermigrate actually ran in the river schema.
func assertRiverJobExists(ctx context.Context, pool *pgxpool.Pool) error {
	var exists bool
	if err := pool.QueryRow(ctx, `SELECT to_regclass($1) IS NOT NULL`, riverSchema+".river_job").
		Scan(&exists); err != nil {
		return fmt.Errorf("verify: check %s.river_job: %w", riverSchema, err)
	}
	if !exists {
		return fmt.Errorf("verify: %s.river_job does not exist after River migrations", riverSchema)
	}
	return nil
}

// assertBusinessSchemasExist proves the goose baseline created all 12 schemas.
func assertBusinessSchemasExist(ctx context.Context, pool *pgxpool.Pool) error {
	rows, err := pool.Query(ctx,
		`SELECT s.name FROM unnest($1::text[]) AS s(name)
		 WHERE NOT EXISTS (SELECT 1 FROM pg_namespace n WHERE n.nspname = s.name)`,
		businessSchemas)
	if err != nil {
		return fmt.Errorf("verify: list missing schemas: %w", err)
	}
	defer rows.Close()

	var missing []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return fmt.Errorf("verify: scan missing schema: %w", err)
		}
		missing = append(missing, name)
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("verify: iterate missing schemas: %w", err)
	}
	if len(missing) > 0 {
		return fmt.Errorf("verify: missing schema(s) after goose: %v (does migrations/ contain every migration?)", missing)
	}
	return nil
}

// readGooseVersion returns the highest applied goose version (must be >0).
func readGooseVersion(ctx context.Context, pool *pgxpool.Pool) (int64, error) {
	var version int64
	if err := pool.QueryRow(ctx,
		`SELECT coalesce(max(version_id), 0) FROM `+gooseMigrationsTable+` WHERE is_applied`).
		Scan(&version); err != nil {
		return 0, fmt.Errorf("verify: read goose version: %w", err)
	}
	if version == 0 {
		return 0, fmt.Errorf("verify: goose reports no applied migration (%s is empty)", gooseMigrationsTable)
	}
	return version, nil
}
