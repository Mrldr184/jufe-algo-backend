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

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/riverqueue/river"

	"jufe-algo/internal/adm"
	"jufe-algo/internal/adm/seed"
	"jufe-algo/internal/iam"
	"jufe-algo/internal/iam/app"
	iamapp "jufe-algo/internal/iam/app"
	"jufe-algo/internal/ojdata"
	ojdataapp "jufe-algo/internal/ojdata/app"
	"jufe-algo/internal/oji"
	"jufe-algo/internal/org"
	orgapp "jufe-algo/internal/org/app"
	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/config"
	"jufe-algo/internal/platform/db"
	"jufe-algo/internal/platform/httpapi"
	"jufe-algo/internal/platform/ids"
	"jufe-algo/internal/platform/metrics"
	"jufe-algo/internal/platform/problem"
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

	// W2: the tx-aware platform/db facade (Querier(ctx)/WithTx/AfterCommit) is
	// required by cross-domain units of work such as ORG claim registration.
	database, err := db.New(ctx, db.Config{
		URL:         cfg.DatabaseURL,
		MaxConns:    cfg.DBMaxConns,
		MinConns:    cfg.DBMinConns,
		LockTimeout: cfg.DBLockTimeout,
	}, logger)
	if err != nil {
		return err
	}
	defer database.Close()
	pool := database.Pool()

	if err := requireAdmin(ctx, pool); err != nil {
		return err
	}

	metricsRegistry, sessions, err := newMetricsAndSessions(ctx, cfg, logger, pool)
	if err != nil {
		return err
	}

	// Domains are built before the River client because OJI's sync-job use case is a
	// River worker (it must exist when the worker set is assembled).
	iamModule, orgModule, ojdataModule := newDomains(database, logger, sessions)
	ojiRun := newOJIRuntime(database, logger, sessions, iamModule, ojdataModule)

	riverClient, err := startRiverWithOJI(ctx, pool, logger, ojiRun, ojdataModule)
	if err != nil {
		return err
	}

	router := newRouter(ctx, cfg, database, logger, metricsRegistry, sessions,
		iamModule, orgModule, ojdataModule, ojiRun.module)
	server := newHTTPServer(cfg, router)
	logger.Info("serve: listening", "addr", cfg.HTTPAddr, "app_env", cfg.AppEnv, "version", version)

	httpErr := serveUntilSignal(ctx, server, logger)
	riverErr := stopRiver(riverClient, logger)
	if httpErr != nil {
		return httpErr
	}
	return riverErr
}

// startRiverWithOJI assembles the River client (OJI + OJD workers and periodic jobs),
// binds the enqueuer and starts the client. Kept out of runServe to stay inside the
// 60-line function budget (附录 I).
//
// Periodic jobs wired here (2026-12 现状):
//   - OJI: 过期清理 10min、到期扫描 1h、补投 1h、赛历 CF/AT 每小时第 20 分、力扣 6h 第 25 分；
//   - OJD: 榜单快照 60s（W3b-03）、成就 Signals 每小时（W3b-06）。
func startRiverWithOJI(ctx context.Context, pool *pgxpool.Pool, logger *slog.Logger,
	ojiRun *ojiRuntime, ojdataModule *ojdata.Module) (*river.Client[pgx.Tx], error) {
	ojiPeriodic, err := ojiPeriodicJobs()
	if err != nil {
		return nil, err
	}
	periodic := append(ojiPeriodic, ojdPeriodicJobs()...)
	client, err := newRiverClient(pool, logger, func(workers *river.Workers) {
		registerOJIWorkers(workers, ojiRun, logger)
		registerOJDWorkers(workers, ojdataModule)
	}, periodic)
	if err != nil {
		return nil, err
	}
	ojiRun.enqueuer.bind(client)
	if err := startRiver(ctx, client, logger); err != nil {
		return nil, err
	}
	return client, nil
}

// newRouter wires the composed router: IAM public + merged IAM/ORG private + /healthz.
//
// Construction is split into three helpers so each function stays inside the
// complexity budget (附录 I §1: 单函数 ≤60 行).
func newRouter(ctx context.Context, cfg config.Config, database *db.DB, logger *slog.Logger,
	registry *metrics.Metrics, sessions *session.Manager,
	iamModule *iam.Module, orgModule *org.Module, ojdataModule *ojdata.Module,
	ojiModule *oji.Module) http.Handler {
	pool := database.Pool()
	limits := newRateLimits(trustForwardedFor(), logger)
	go limits.sweepLoop(ctx)
	health := httpapi.HealthHandler(httpapi.HealthDeps{
		Version:   version,
		DB:        dbHealthProbe(pool),
		Migration: migrationHealthProbe(pool),
		River:     riverHealthProbe(pool),
	})
	deps := newRouterDeps(
		// The protocol gate wraps the public handler (path-scoped to /api/plugin/), so a
		// stale userscript is rejected before auth/business and without touching the DB.
		limits.auth(pluginProtocolGate(newPublicHandler(publicHandlers{
			PublicHandler:             iamModule.Public,
			PublicOJIEventHandler:     ojiModule.PublicOJIEventHandler,
			unimplementedPublicPlugin: newUnimplementedPublicPlugin(),
		}, logger))),
		limits.private(newPrivateTree(iamModule, orgModule, ojdataModule, ojiModule, logger)),
		health, sessions, iamModule.Reader, logger, registry)
	return httpapi.NewRouterPlatform(deps)
}

// newRouterDeps assembles the router dependencies.
//
// Kept as its own function so a cmd/server test can exercise the REAL composition.
// The earlier session_version gap survived because the regression test rebuilt a
// middleware chain by hand: that copy had the check, the binary did not.
func newRouterDeps(public, private http.Handler, health http.HandlerFunc,
	sessions *session.Manager, versions session.VersionReader,
	logger *slog.Logger, registry *metrics.Metrics) httpapi.RouterDeps {
	return httpapi.RouterDeps{
		Public:   public,
		Private:  private,
		Health:   health,
		Sessions: sessions,
		// Required: every private request compares the session copy with the database
		// (08 §2.1-4). NewRouterPlatform refuses to build without it.
		Versions: versions,
		Logger:   logger,
		Metrics:  registry,
		Clock:    clock.System{},
	}
}

// newDomains builds the IAM and ORG modules and returns both.
//
// IAM and ORG depend on each other: IAM claims a student through ORG's roster match,
// while ORG resolves student numbers and member summaries through IAM's reader. The
// closure below defers the ORG reference until after both constructors ran; it is
// assigned before the HTTP server starts, so no request observes the nil window.
// A package-level variable would be mutable global state (arch gate forbids it).
func newDomains(database *db.DB, logger *slog.Logger, sessions *session.Manager) (*iam.Module, *org.Module, *ojdata.Module) {
	pool := database.Pool()
	var orgModule *org.Module
	claim := claimRegistrarFunc(func(ctx context.Context, input app.StudentRegistration) (app.User, error) {
		if orgModule == nil {
			return app.User{}, problem.ErrUnavailable("学生认领注册尚未接线。")
		}
		return orgModule.Claim.RegisterClaim(ctx, input)
	})
	iamModule := iam.New(iam.Deps{
		DB:                  database,
		Sessions:            sessions,
		ErrorHandler:        httpapi.ErrorEncoder(logger),
		RequestErrorHandler: httpapi.RequestErrorEncoder(),
		IDs:                 ids.New(clock.System{}),
		Clock:               clock.System{},
		Audit:               adm.NewAuditWriter(pool, logger),
		Config:              adm.NewConfigReader(pool),
		// Per-domain DB-only deleters: W3/W4/W5 inject real implementations;
		// nil is documented as TODO in app.Purgers (no package-level registry).
		Purgers: app.Purgers{},
		// TODO(W3): export archive file cleanup after commit (EXP domain).
		ExportFiles:    nil,
		ClaimRegistrar: claim,
		Logger:         logger,
	})
	orgModule = org.New(org.Deps{
		Database:   database,
		Clock:      clock.System{},
		Audit:      adm.NewAuditWriter(pool, logger),
		Logger:     logger,
		IAMReader:  iamModule.Reader,
		UserReader: iamModule.Reader,
		Registrar:  iamModule.Registration,
	})
	ojdataModule := ojdata.New(ojdata.Deps{
		Pool:      pool,
		Clock:     clock.System{},
		IDs:       ids.New(clock.System{}),
		TxRunner:  database,
		Principal: ojdataPrincipalResolver(sessions, iamModule.Reader),
		Logger:    logger,
		// Class statistics resolve members through ORG's reader (OJD never reads
		// org.memberships, ADR-019). Missing this port used to nil-panic on
		// GET /api/classes/{id}/statistics.
		ClassMembers: orgClassMembers{reader: orgModule.Reader},
	})
	return iamModule, orgModule, ojdataModule
}

// ojdataPrincipalResolver maps the session user onto an OJD principal (role from
// the IAM reader; OJD never reads iam.users directly, ADR-019).
func ojdataPrincipalResolver(sessions *session.Manager, reader *iamapp.Reader) func(context.Context) (ojdataapp.Principal, error) {
	return func(ctx context.Context) (ojdataapp.Principal, error) {
		userID := sessions.UserID(ctx)
		if userID == "" {
			return ojdataapp.Principal{}, problem.ErrUnauthenticated("请先登录。")
		}
		users, err := reader.GetUsersByIDs(ctx, []string{userID})
		if err != nil {
			return ojdataapp.Principal{}, err
		}
		role := "STUDENT"
		if len(users) > 0 {
			role = users[0].Role
		}
		return ojdataapp.Principal{UserID: userID, Role: role}, nil
	}
}

// newPrivateTree merges the two domain private handlers and wraps them with the
// forced-password-change gateway.
func newPrivateTree(iamModule *iam.Module, orgModule *org.Module, ojdataModule *ojdata.Module,
	ojiModule *oji.Module, logger *slog.Logger) http.Handler {
	merged := newPrivateHandler(privateHandlers{
		PrivateHandler:           iamModule.Private,
		PrivateOrgHandler:        orgModule.Private,
		PrivateOJDHandler:        ojdataModule.Private,
		AchievementOJDHandler:    ojdataModule.Achievements,
		PrivateOJIBindingHandler: ojiModule.PrivateOJIBindingHandler,
		PrivateOJISyncJobHandler: ojiModule.PrivateOJISyncJobHandler,
		ClassStatsOJDHandler:     ojdataModule.ClassStats,
		TeamStatsOJDHandler:      ojdataModule.TeamStats,
		PrivateOJIEventHandler:   ojiModule.PrivateOJIEventHandler,
	}, logger)
	return forcePasswordChange(merged, iamModule.Private, logger)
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

// newMetricsAndSessions starts the metrics server and builds the session manager.
// Extracted from runServe to stay inside the 60-line function budget (附录 I).
func newMetricsAndSessions(ctx context.Context, cfg config.Config, logger *slog.Logger,
	pool *pgxpool.Pool) (*metrics.Metrics, *session.Manager, error) {
	registry := metrics.New()
	server, err := metrics.NewServer(cfg.MetricsAddr, registry, logger)
	if err != nil {
		return nil, nil, err
	}
	go runMetrics(ctx, server, logger)
	sessions := session.NewManager(session.NewStore(pool), session.Options{
		CookieName: cfg.SessionCookieName,
		Secure:     cfg.AppEnv == "prod",
		Logger:     logger,
	})
	return registry, sessions, nil
}

// orgClassMembers adapts ORG's cross-domain Reader to OJD's class-statistics port
// (OJD never reads org.memberships directly, ADR-019).
//
// A missing class maps to (zero, false, nil): OJD turns that into a 404, while a raw
// ORG NotFound error would surface as a 500 at the boundary.
type orgClassMembers struct{ reader *orgapp.Reader }

// ClassBrief implements ojdata/app.ClassMemberSource.
func (a orgClassMembers) ClassBrief(ctx context.Context, classID string) (ojdataapp.ClassBrief, bool, error) {
	brief, err := a.reader.GetClassBrief(ctx, classID)
	if err != nil {
		if isProblemStatus(orgapp.AsProblem(err), http.StatusNotFound) {
			return ojdataapp.ClassBrief{}, false, nil
		}
		return ojdataapp.ClassBrief{}, false, err
	}
	return ojdataapp.ClassBrief{ID: brief.ID, Name: brief.Name, Type: brief.Type, Status: brief.Status}, true, nil
}

// ListClassMembers implements ojdata/app.ClassMemberSource.
func (a orgClassMembers) ListClassMembers(ctx context.Context, classID, classType string) ([]string, error) {
	return a.reader.ListClassMembers(ctx, classID, classType)
}

// isProblemStatus reports whether err is a boundary problem with the given status.
func isProblemStatus(err error, status int) bool {
	payload := problem.AsError(err)
	return payload != nil && payload.Status == status
}
