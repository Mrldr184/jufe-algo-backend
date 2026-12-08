package main

// serve subcommand: composition root, router wiring and graceful shutdown.
//
// Construction order (03 §1.7 / H §5): config -> slog -> pgxpool -> ADM
// (audit/config) -> River -> sessions/metrics -> router -> HTTP server.
// Shutdown order: HTTP Shutdown(<=10s) -> River.Stop(<=15s, hard stop on timeout)
// -> deferred pgxpool.Close.

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"jufe-algo/internal/adm/seed"
	"jufe-algo/internal/iam"
	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/config"
	"jufe-algo/internal/platform/httpapi"
	"jufe-algo/internal/platform/metrics"
	"jufe-algo/internal/platform/session"
)

// runServe assembles the composition root and blocks until SIGTERM/SIGINT.
func runServe() error {
	cfg, logger, err := load()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pool, err := openDB(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()

	if err := requireAdmin(ctx, pool); err != nil {
		return err
	}

	metricsRegistry := metrics.New()
	metricsServer, err := metrics.NewServer(cfg.MetricsAddr, metricsRegistry, logger)
	if err != nil {
		return err
	}
	go runMetrics(ctx, metricsServer, logger)

	sessions := session.NewManager(session.NewStore(pool), session.Options{
		CookieName: cfg.SessionCookieName,
		Secure:     cfg.AppEnv == "prod",
		Logger:     logger,
	})

	riverClient, err := newRiverClient(pool, logger)
	if err != nil {
		return err
	}
	if err := startRiver(ctx, riverClient, logger); err != nil {
		return err
	}

	router := newRouter(cfg, pool, logger, metricsRegistry, sessions)
	server := newHTTPServer(cfg, router)
	logger.Info("serve: listening", "addr", cfg.HTTPAddr, "app_env", cfg.AppEnv, "version", version)

	httpErr := serveUntilSignal(ctx, server, logger)
	riverErr := stopRiver(riverClient, logger)
	if httpErr != nil {
		return httpErr
	}
	return riverErr
}

// newRouter wires the router: IAM public handler + /healthz + middleware.
// Private endpoints are W2+ (generated private StrictServerInterface is empty).
func newRouter(cfg config.Config, pool *pgxpool.Pool, logger *slog.Logger,
	registry *metrics.Metrics, sessions *session.Manager) http.Handler {
	// IAM module owns /api/auth/* (W2-03: real Argon2id login; no placeholder path).
	iamModule := iam.New(iam.Deps{
		Pool:                pool,
		Sessions:            sessions,
		ErrorHandler:        httpapi.ErrorEncoder(logger),
		RequestErrorHandler: httpapi.RequestErrorEncoder(),
	})
	public := iamModule.PublicHandler()
	health := httpapi.HealthHandler(httpapi.HealthDeps{
		Version:   version,
		DB:        dbHealthProbe(pool),
		Migration: migrationHealthProbe(pool),
		River:     riverHealthProbe(pool),
	})
	return httpapi.NewRouterPlatform(httpapi.RouterDeps{
		Public:   public,
		Health:   health,
		Sessions: sessions,
		Logger:   logger,
		Metrics:  registry,
		Clock:    clock.System{},
	})
}

// runMetrics runs the loopback-only metrics listener until shutdown.
func runMetrics(ctx context.Context, server *metrics.Server, logger *slog.Logger) {
	if err := server.Run(ctx); err != nil {
		logger.Error("metrics: server stopped", "error", err)
	}
}

// requireAdmin enforces "serve never creates accounts": startup fails fast with
// a seed hint when no ADMIN row exists (08 §2.3-2 / W2-08).
func requireAdmin(ctx context.Context, pool *pgxpool.Pool) error {
	hasAdmin, err := seed.HasAdmin(ctx, pool)
	if err != nil {
		return err
	}
	if !hasAdmin {
		return errors.New("no ADMIN account found: run `jufe-algo seed` (or the seed binary) " +
			"with BOOTSTRAP_ADMIN_PASSWORD before starting serve; serve never creates accounts")
	}
	return nil
}

// newHTTPServer builds the HTTP server around the assembled router.
func newHTTPServer(cfg config.Config, handler http.Handler) *http.Server {
	return &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           handler,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
}

// serveUntilSignal runs the server and performs the bounded HTTP shutdown on
// SIGTERM/SIGINT. River.Stop runs after this returns (see runServe).
func serveUntilSignal(ctx context.Context, server *http.Server, logger *slog.Logger) error {
	serveErr := make(chan error, 1)
	go func() { serveErr <- server.ListenAndServe() }()

	select {
	case err := <-serveErr:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return fmt.Errorf("http server: %w", err)
	case <-ctx.Done():
	}

	logger.Info("serve: shutdown signal received", "timeout", shutdownTimeout.String())
	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	if err := server.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("http shutdown: %w", err)
	}
	logger.Info("serve: http stopped")
	return nil
}
