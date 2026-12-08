package main

// migrate subcommand: goose baseline + River migrations + schema assertions.
//
// A missing or empty migration directory is a hard error (non-zero exit): the
// deploy script must not "succeed" against an unmigrated database. A no-op run
// where every migration is already applied still succeeds with applied=0.

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
)

// runMigrate applies goose migrations; serve never migrates.
func runMigrate(args []string) error {
	// Validate the directory before touching config or the database: a wrong cwd
	// is a local, cheap-to-detect fault and must never be masked by (or masked as)
	// a connection error.
	dir, err := resolveMigrationsDir(args)
	if err != nil {
		return err
	}
	empty, count, err := isEmptyMigrationsDir(dir)
	if err != nil {
		return err
	}
	if empty {
		return fmt.Errorf("migrations: no *.sql files in %q (cwd %q): "+
			"refusing to report success without applying anything; "+
			"run from the repository root or pass -%s <dir> / %s=<dir>",
			dir, cwdOrEmpty(), migrationsDirFlag, migrationsDirEnv)
	}

	cfg, logger, err := load()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	logger.Info("migrate: resolved migrations directory",
		"dir", dir, "cwd", cwdOrEmpty(), "available", count)

	pool, err := openDB(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()

	gooseApplied, err := applyGooseMigrations(ctx, pool, dir, logger)
	if err != nil {
		return err
	}
	// River tables live in the "river" schema and are managed by rivermigrate,
	// not by goose (07 §3.13). goose runs first because 00001_init.sql creates
	// the (empty) river schema.
	riverApplied, err := applyRiverMigrations(ctx, pool, logger)
	if err != nil {
		return err
	}
	if err := verifyMigrationState(ctx, pool, logger); err != nil {
		return err
	}
	logger.Info("migrate: done", "dir", dir, "goose_applied", gooseApplied, "river_applied", riverApplied)
	return nil
}

// applyGooseMigrations runs the goose single-directory baseline and returns how
// many migrations were newly applied (0 on a no-op re-run, which is success).
func applyGooseMigrations(ctx context.Context, pool *pgxpool.Pool, dir string, logger *slog.Logger) (int, error) {
	sqlDB := stdlib.OpenDBFromPool(pool)
	defer sqlDB.Close()

	provider, err := goose.NewProvider(goose.DialectPostgres, sqlDB, os.DirFS(dir), goose.WithSlog(logger))
	if err != nil {
		return 0, fmt.Errorf("create goose provider: %w", err)
	}
	results, err := provider.Up(ctx)
	if err != nil {
		return 0, fmt.Errorf("apply migrations: %w", err)
	}
	logger.Info("migrate: goose done", "dir", dir, "applied", len(results))
	return len(results), nil
}

// resolveMigrationsDir picks the migration directory and returns its absolute path.
//
// Precedence (highest first): flag -migrations <dir> > env MIGRATIONS_DIR > "migrations".
// The flag is only honoured by the migrate subcommand; unknown flags are an error
// so a typo can never silently fall back to the default directory.
func resolveMigrationsDir(args []string) (string, error) {
	dir := ""
	if env := strings.TrimSpace(os.Getenv(migrationsDirEnv)); env != "" {
		dir = env
	}

	fs := flag.NewFlagSet("migrate", flag.ContinueOnError)
	fs.SetOutput(io.Discard) // errors are returned, not printed twice
	flagDir := fs.String(migrationsDirFlag, dir, "directory containing goose *.sql migrations")
	if err := fs.Parse(args); err != nil {
		return "", fmt.Errorf("parse migrate flags: %w", err)
	}
	if rest := fs.Args(); len(rest) > 0 {
		return "", fmt.Errorf("migrate: unexpected arguments %q", rest)
	}
	if value := strings.TrimSpace(*flagDir); value != "" {
		dir = value
	}
	if dir == "" {
		dir = defaultMigrationsDir
	}

	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", fmt.Errorf("resolve migrations directory %q: %w", dir, err)
	}
	return abs, nil
}

// isEmptyMigrationsDir reports whether dir holds no *.sql file, plus that count.
func isEmptyMigrationsDir(dir string) (bool, int, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return true, 0, nil
	}
	if err != nil {
		return false, 0, fmt.Errorf("read migrations directory %q: %w", dir, err)
	}
	count := 0
	for _, entry := range entries {
		if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".sql") {
			count++
		}
	}
	return count == 0, count, nil
}

// cwdOrEmpty returns the working directory, or "" when it cannot be determined.
func cwdOrEmpty() string {
	dir, err := os.Getwd()
	if err != nil {
		return ""
	}
	return dir
}
