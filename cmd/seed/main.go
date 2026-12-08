// Command seed creates the initial ADMIN account (06 W1-B19, 08 §2.3-2).
//
// It is the ONLY production entry point that creates an ADMIN. The password is
// read from BOOTSTRAP_ADMIN_PASSWORD, hashed with Argon2id (ADR-017) and never
// logged or stored in plaintext. Repeated runs are a no-op.
//
// Usage:
//
//	DATABASE_URL=... BOOTSTRAP_ADMIN_PASSWORD=... jufe-algo-seed
package main

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"syscall"
	"time"

	"jufe-algo/internal/adm/seed"
	"jufe-algo/internal/platform/config"
	"jufe-algo/internal/platform/db"
)

const seedTimeout = 30 * time.Second

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "fatal: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: cfg.LogLevel}))

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(ctx, seedTimeout)
	defer cancel()

	pool, err := db.Open(ctx, cfg.DatabaseURL)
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
	if result.Created {
		logger.Info("seed: admin created", "username", result.Username, "user_id", result.UserID)
		fmt.Printf("seed: admin %q created (id=%s)\n", result.Username, result.UserID)
	} else {
		logger.Info("seed: admin already present; nothing to do", "username", result.Username, "user_id", result.UserID)
		fmt.Printf("seed: admin %q already present; nothing to do\n", result.Username)
	}
	return nil
}
