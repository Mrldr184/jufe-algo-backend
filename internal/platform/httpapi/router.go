package httpapi

import (
	"log/slog"
	"net/http"

	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/session"
)

// Router is the single top-level handler: one ServeMux with the public/private
// split from 00 §3.3, the documented middleware order, and the problem+json
// guarantee for every error response (ProblemFallback).
//
// Composition root (cmd/server) constructs it explicitly; there is no init() and
// no package-level mutable state (00 §3.2 #7, 附录 I §1).
type Router struct {
	handler http.Handler
}

// RouterDeps are the generated strict-server handlers plus the platform pieces.
type RouterDeps struct {
	// Public serves /api/auth/* and /api/plugin/* (browser session or plugin token).
	Public http.Handler
	// Private serves the rest of /api/* behind Session -> version -> CSRF -> auth.
	Private http.Handler
	// Health serves /healthz (outside /api, local-only).
	Health http.HandlerFunc
	// Sessions loads/saves the cookie session. Nil disables all session stages.
	Sessions *session.Manager
	// Versions enforces session_version on every request carrying a session.
	Versions session.VersionReader
	Logger   *slog.Logger
	Metrics  MetricsRecorder
	// Clock is the injectable time source (nil means clock.System).
	Clock clock.Clock
}

// NewRouterPlatform assembles the middleware chain and mounts the route groups.
func NewRouterPlatform(deps RouterDeps) *Router {
	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}
	mux := buildMux(deps)
	root := withSession(deps, logger, ProblemFallback(logger)(mux))
	return &Router{handler: Chain(root, logger, deps.Metrics, deps.Clock)}
}

// ServeHTTP runs the documented middleware order then dispatches.
func (rt *Router) ServeHTTP(w http.ResponseWriter, r *http.Request) { rt.handler.ServeHTTP(w, r) }

// buildMux mounts route groups; Go 1.22 patterns give exact method matching.
func buildMux(deps RouterDeps) *http.ServeMux {
	mux := http.NewServeMux()
	if deps.Public != nil {
		mux.Handle("/api/auth/", deps.Public)
		mux.Handle("/api/plugin/", deps.Public)
	}
	if deps.Private != nil {
		mux.Handle("/api/", deps.Private)
	}
	if deps.Health != nil {
		mux.HandleFunc("GET /healthz", deps.Health)
	}
	return mux
}

// withSession adds Session -> session_version -> CSRF (order per 00 §3.3).
func withSession(deps RouterDeps, logger *slog.Logger, next http.Handler) http.Handler {
	if deps.Sessions == nil {
		return next
	}
	chain := next
	if deps.Versions != nil {
		chain = session.RequireCurrentVersion(deps.Sessions, deps.Versions, logger)(chain)
	}
	browserCSRF := CSRF(CSRFConfig{
		Sessions: deps.Sessions,
		Origin:   NewOriginProtection(),
		Exempt:   PluginExempt,
		Logger:   logger,
	})
	return deps.Sessions.LoadAndSave(browserCSRF(chain))
}

// topLevelMux builds the mux shared by both constructors. There is exactly ONE
// 404/405/500 rewriting implementation in this package (ProblemFallback); the mux
// is allowed to produce its native text/plain responses and they get rewritten.
func topLevelMux(mux *http.ServeMux, logger *slog.Logger, metrics MetricsRecorder, clk clock.Clock) http.Handler {
	return Chain(ProblemFallback(logger)(mux), logger, metrics, clk)
}
