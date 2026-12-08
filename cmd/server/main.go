// Command server is the single monolith binary for JUFE Algo (greenfield).
//
// Subcommands (03 §1.7 / H §1.1): serve | migrate | seed. Each subcommand lives
// in its own file:
//
//	serve.go   composition root, router wiring, graceful shutdown (W1-B21)
//	migrate.go goose + River migrations and schema assertions (W1-B18)
//	seed.go    idempotent initial ADMIN (W1-B19)
//	river.go   River migrations + schema assertions
//	river_client.go River client, queues, workers, periodic jobs
//	health.go  /healthz probes (DB / migration / River)
//
// Session endpoints now live in internal/iam (W2-03): real Argon2id login,
// current session and logout; there is no fake-login path in the binary.
//
// No init() and no package-level mutable state (00 §3.2 #7, 附录 I §1).
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"jufe-algo/internal/platform/config"
	"jufe-algo/internal/platform/db"
)

const (
	// defaultMigrationsDir is the goose single-directory source of truth (H §7).
	// It is only a default: the effective value comes from resolveMigrationsDir
	// (flag -migrations > env MIGRATIONS_DIR > this default), always resolved to
	// an absolute path so a wrong cwd can never silently skip migrations.
	//
	// TODO(W1-B27): embed migrations into the binary (go:embed) to remove the
	// cwd/filesystem dependency entirely.
	defaultMigrationsDir = "migrations"

	// migrationsDirFlag and migrationsDirEnv override defaultMigrationsDir.
	migrationsDirFlag = "migrations"
	migrationsDirEnv  = "MIGRATIONS_DIR"

	startupTimeout  = 10 * time.Second
	shutdownTimeout = 10 * time.Second
	seedTimeout     = 30 * time.Second
)

// version is overridden at build time: -ldflags "-X main.version=<git describe>".
var version = "dev"

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintf(os.Stderr, "fatal: %v\n", err)
		os.Exit(1)
	}
}

// run dispatches the supported subcommands.
func run(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: jufe-algo <serve|migrate|seed>")
	}
	switch args[0] {
	case "serve":
		return runServe()
	case "migrate":
		return runMigrate(args[1:])
	case "seed":
		return runSeed()
	default:
		return fmt.Errorf("unknown command %q (usage: jufe-algo <serve|migrate|seed>)", args[0])
	}
}

// load reads config + builds the JSON slog logger; every subcommand shares it.
func load() (config.Config, *slog.Logger, error) {
	cfg, err := config.Load()
	if err != nil {
		return config.Config{}, nil, fmt.Errorf("load config: %w", err)
	}
	return cfg, slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: cfg.LogLevel})), nil
}

// openDB opens the pool with the startup timeout so a dead DB fails fast.
func openDB(ctx context.Context, databaseURL string) (*pgxpool.Pool, error) {
	openCtx, cancel := context.WithTimeout(ctx, startupTimeout)
	defer cancel()
	pool, err := db.Open(openCtx, databaseURL)
	if err != nil {
		return nil, fmt.Errorf("open database: %w", err)
	}
	return pool, nil
}
