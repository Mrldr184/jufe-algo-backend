package httpapi

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	"net/http"
	"runtime/debug"
	"strings"
	"time"

	"jufe-algo/internal/platform/authz"
	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/problem"
	"jufe-algo/internal/platform/session"
)

// traceIDHeader is the documented request id header (《接口怎么走》); casing is fixed
// on purpose because it is part of the contract (problem.trace_id must match).
const traceIDHeader = "X-Request-ID"

// maxRequestIDLen bounds an inbound request id before we echo it back.
const maxRequestIDLen = 128

// MetricsRecorder is the metrics seam; cmd/server injects the real implementation.
// A nil recorder is valid and disables recording.
type MetricsRecorder interface {
	ObserveHTTP(method, route string, status int, elapsed time.Duration)
}

// RequestID adopts a safe inbound X-Request-ID or mints a new one, then stores it
// in the context so problem.trace_id and logs agree.
func RequestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		traceID := inboundRequestID(r)
		// Set (not map indexing) so the canonical key is used and Header.Get finds it;
		// HTTP header names are case-insensitive so the wire name is unchanged.
		w.Header().Set(traceIDHeader, traceID)
		next.ServeHTTP(w, r.WithContext(problem.WithTraceID(r.Context(), traceID)))
	})
}

// Recovery converts a handler panic into a problem+json 500 without leaking the stack.
func Recovery(logger *slog.Logger) func(http.Handler) http.Handler {
	if logger == nil {
		logger = slog.Default()
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer func() {
				if recovered := recover(); recovered != nil {
					if recovered == http.ErrAbortHandler {
						panic(recovered)
					}
					logger.ErrorContext(r.Context(), "panic recovered",
						"trace_id", problem.TraceID(r.Context()),
						"panic", recovered,
						"stack", string(debug.Stack()))
					problem.Write(w, r, problem.FromError(problem.ErrInternal("服务内部错误，请稍后重试。")))
				}
			}()
			next.ServeHTTP(w, r)
		})
	}
}

// AccessLog emits one structured line per request (《接口怎么走》 tracing fields).
//
// Elapsed time comes from the injected clock so log fields are deterministic in
// tests and no business code calls time.Now() (《代码怎么组织》 #9, 《测试怎么做》).
func AccessLog(logger *slog.Logger, clk clock.Clock) func(http.Handler) http.Handler {
	if logger == nil {
		logger = slog.Default()
	}
	if clk == nil {
		clk = clock.System{}
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			started := clk.Now()
			recorder := &statusWriter{ResponseWriter: w, status: http.StatusOK}
			next.ServeHTTP(recorder, r)
			logger.InfoContext(r.Context(), "http request",
				"trace_id", problem.TraceID(r.Context()),
				"method", r.Method,
				"path", r.URL.Path,
				"status", recorder.status,
				"latency_ms", clk.Since(started).Milliseconds())
		})
	}
}

// Metrics records request metrics when a recorder is configured.
func Metrics(recorder MetricsRecorder, clk clock.Clock) func(http.Handler) http.Handler {
	if clk == nil {
		clk = clock.System{}
	}
	return func(next http.Handler) http.Handler {
		if recorder == nil {
			return next
		}
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			started := clk.Now()
			recorderWrapper := &statusWriter{ResponseWriter: w, status: http.StatusOK}
			next.ServeHTTP(recorderWrapper, r)
			recorder.ObserveHTTP(r.Method, routeLabel(r), recorderWrapper.status, clk.Since(started))
		})
	}
}

// Chain applies middleware in the documented order (《代码怎么组织》):
// RequestID -> Recovery -> AccessLog -> Metrics -> Session -> CSRF -> handler.
// The session/CSRF stages are composed by the router, not by this function.
func Chain(handler http.Handler, logger *slog.Logger, metrics MetricsRecorder, clk clock.Clock) http.Handler {
	return RequestID(Recovery(logger)(AccessLog(logger, clk)(Metrics(metrics, clk)(handler))))
}

// statusWriter records the response status for logging/metrics.
type statusWriter struct {
	http.ResponseWriter
	status  int
	written bool
}

func (w *statusWriter) WriteHeader(status int) {
	if !w.written {
		w.status = status
		w.written = true
	}
	w.ResponseWriter.WriteHeader(status)
}

func (w *statusWriter) Write(p []byte) (int, error) {
	w.written = true
	return w.ResponseWriter.Write(p)
}

// Unwrap lets http.ResponseController reach the underlying writer.
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// inboundRequestID trusts a bounded, safe-character id; anything else is replaced.
func inboundRequestID(r *http.Request) string {
	id := strings.TrimSpace(r.Header.Get(traceIDHeader))
	if isSafeRequestID(id) {
		return id
	}
	return mintRequestID()
}

// isSafeRequestID accepts short ids built from letters, digits and -_.:.
func isSafeRequestID(id string) bool {
	if id == "" || len(id) > maxRequestIDLen {
		return false
	}
	for _, r := range id {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '-', r == '_', r == '.', r == ':':
		default:
			return false
		}
	}
	return true
}

// mintRequestID returns a random 16-byte hex id (no UUID dependency on purpose:
// trace ids are opaque and this keeps the hot path allocation-light).
func mintRequestID() string {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "unknown"
	}
	return hex.EncodeToString(raw[:])
}

// routeLabel prefers the ServeMux pattern (low cardinality) over the raw path.
func routeLabel(r *http.Request) string {
	if pattern := r.Pattern; pattern != "" {
		return pattern
	}
	return "unmatched"
}

// PrincipalSource loads the caller behind a session user id (implemented by IAM's
// reader). Role and display name come from the account row, never from the client.
type PrincipalSource interface {
	Principal(ctx context.Context, userID string) (authz.Principal, error)
}

// ResolvePrincipal loads the authenticated caller once per private request and
// stores it in the context, so domain handlers learn who is calling through
// authz.FromContext instead of each holding their own session + IAM plumbing.
//
// Anonymous requests pass through untouched: RequireUser, mounted inside this
// stage, owns the login gate. A problem error from the source is rendered as is (a
// session whose user row is gone is simply unauthenticated); anything else means
// the account lookup itself failed and answers 503, like the session_version stage
// does for its own lookup.
func ResolvePrincipal(sessions *session.Manager, source PrincipalSource, logger *slog.Logger) func(http.Handler) http.Handler {
	if logger == nil {
		logger = slog.Default()
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ctx := r.Context()
			userID := sessions.UserID(ctx)
			if userID == "" {
				next.ServeHTTP(w, r)
				return
			}
			principal, err := source.Principal(ctx, userID)
			if err != nil {
				if boundary := problem.AsError(err); boundary != nil {
					problem.Write(w, r, problem.FromError(err))
					return
				}
				logger.ErrorContext(ctx, "principal lookup failed",
					"trace_id", problem.TraceID(ctx), "user_id", userID, "error", err)
				problem.Write(w, r, problem.FromError(problem.ErrUnavailable("会话校验服务暂不可用，请稍后重试。")))
				return
			}
			next.ServeHTTP(w, r.WithContext(authz.WithPrincipal(ctx, principal)))
		})
	}
}
