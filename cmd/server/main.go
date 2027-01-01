// Command server is the single monolith binary for JUFE Algo (greenfield).
//
// Subcommands (《代码怎么组织》 / 《本地跑起来》): serve | migrate | seed. Dispatch, shared
// config/db helpers and the seed subcommand (idempotent initial ADMIN) live here;
// the larger subcommands live in their own files:
//
//	serve.go   composition root, router wiring, graceful shutdown
//	migrate.go goose + River migrations and schema assertions
//	river.go   River migrations + schema assertions
//	river_client.go River client, queues, workers, periodic jobs
//	health.go  /healthz probes (DB / migration / River)
//
// Session endpoints now live in internal/iam: real Argon2id login,
// current session and logout; there is no fake-login path in the binary.
//
// No init() and no package-level mutable state (《代码怎么组织》 #7, 《测试怎么做》).
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"jufe-algo/internal/adm/seed"
	"jufe-algo/internal/platform/config"
	"jufe-algo/internal/platform/db"
)

const (
	// defaultMigrationsDir is the goose single-directory source of truth (《本地跑起来》).
	// It is only a default: the effective value comes from resolveMigrationsDir
	// (flag -migrations > env MIGRATIONS_DIR > this default), always resolved to
	// an absolute path so a wrong cwd can never silently skip migrations.
	//
	// TODO: embed migrations into the binary (go:embed) to remove the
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

// seed subcommand: idempotent initial ADMIN creation.
//
// Both `jufe-algo seed` and the standalone cmd/seed binary call the same
// implementation (internal/adm/seed); deployment may use either.

// runSeed creates the initial ADMIN idempotently.
func runSeed() error {
	cfg, logger, err := load()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, seedTimeout)
	defer cancel()

	pool, err := openDB(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()

	result, err := seed.Run(ctx, pool, seed.Params{
		Username: cfg.BootstrapAdminUsername,
		Name:     cfg.BootstrapAdminName,
		Password: cfg.BootstrapAdminPassword,
	})
	if err != nil {
		return err
	}
	logSeedResult(logger, result)
	return nil
}

// logSeedResult reports the outcome without ever printing the password.
func logSeedResult(logger *slog.Logger, result seed.Result) {
	if result.Created {
		logger.Info("seed: admin created", "username", result.Username, "user_id", result.UserID)
		fmt.Printf("seed: admin %q created (id=%s)\n", result.Username, result.UserID)
		return
	}
	logger.Info("seed: admin already present; nothing to do", "username", result.Username, "user_id", result.UserID)
	fmt.Printf("seed: admin %q already present; nothing to do\n", result.Username)
}
