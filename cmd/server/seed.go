package main

// seed subcommand: idempotent initial ADMIN creation (W1-B19).
//
// Both `jufe-algo seed` and the standalone cmd/seed binary call the same
// implementation (internal/adm/seed); deployment may use either.

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"jufe-algo/internal/adm/seed"
)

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
