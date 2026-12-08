// Package log provides the JSON slog logger and the request-scoped logging
// middleware promised by 06 W1-B02:
//
//   - JSON output (slog JSONHandler) with a configurable level;
//   - request_id echoed in the X-Request-ID response header and carried in ctx;
//   - one "request enter" + one "request exit" line per request, greppable by
//     the same request_id;
//   - a "domain" field so cross-domain calls remain attributable.
//
// The middleware is transport-only; business code should take the logger (or
// the request-scoped logger via FromContext) as an explicit dependency.
package log

import (
	"context"
	"encoding/hex"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strings"

	"jufe-algo/internal/platform/clock"
	idgen "jufe-algo/internal/platform/ids"
)

// HeaderRequestID is the inbound/outbound correlation header (00 §5.4).
const HeaderRequestID = "X-Request-ID"

// maxRequestIDLen bounds untrusted inbound ids.
const maxRequestIDLen = 128

// New builds the process-wide JSON logger.
func New(level slog.Level, out io.Writer) *slog.Logger {
	if out == nil {
		out = os.Stdout
	}
	handler := slog.NewJSONHandler(out, &slog.HandlerOptions{Level: level})
	return slog.New(handler)
}

type ctxKey struct{}

// requestScope is the per-request logging state stored in ctx.
type requestScope struct {
	logger    *slog.Logger
	requestID string
}

// WithRequestID stores the request id in ctx and returns the derived logger.
func WithRequestID(ctx context.Context, logger *slog.Logger, requestID string) context.Context {
	scope := &requestScope{
		logger:    logger.With("request_id", requestID),
		requestID: requestID,
	}
	return context.WithValue(ctx, ctxKey{}, scope)
}

// WithDomain returns a logger derived from ctx with an extra domain field.
func WithDomain(ctx context.Context, domain string) *slog.Logger {
	return FromContext(ctx).With("domain", domain)
}

// FromContext returns the request-scoped logger, or slog.Default() outside a request.
func FromContext(ctx context.Context) *slog.Logger {
	if scope, ok := ctx.Value(ctxKey{}).(*requestScope); ok && scope != nil {
		return scope.logger
	}
	return slog.Default()
}

// RequestID returns the id stored by Middleware, or "".
func RequestID(ctx context.Context) string {
	if scope, ok := ctx.Value(ctxKey{}).(*requestScope); ok && scope != nil {
		return scope.requestID
	}
	return ""
}

// Middleware emits exactly two log lines per request (enter/exit). The exit line
// carries status, latency and an error field when the handler panicked.
//
// Wire it in the W1-B20 middleware chain (RequestID → Recovery → AccessLog …);
// platform/log owns the access-logging semantics, httpapi owns the ordering.
func Middleware(logger *slog.Logger, clk clock.Clock) func(http.Handler) http.Handler {
	if logger == nil {
		logger = slog.Default()
	}
	if clk == nil {
		clk = clock.System{}
	}
	ids := idgen.New(clk)
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			requestID := inboundRequestID(r, ids)
			// Set() canonicalizes to X-Request-Id; HTTP header names are
			// case-insensitive, so clients comparing X-Request-ID still match.
			w.Header().Set(HeaderRequestID, requestID)
			ctx := WithRequestID(r.Context(), logger, requestID)
			r = r.WithContext(ctx)

			start := clk.Now()
			logger.InfoContext(ctx, "request enter",
				"request_id", requestID,
				"method", r.Method,
				"path", r.URL.Path,
				"remote_addr", r.RemoteAddr,
			)
			rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
			defer func() {
				if p := recover(); p != nil {
					rec.status = http.StatusInternalServerError
					logger.ErrorContext(ctx, "request exit",
						"request_id", requestID,
						"method", r.Method,
						"path", r.URL.Path,
						"status", rec.status,
						"latency_ms", clk.Since(start).Milliseconds(),
						"panic", p,
					)
					panic(p)
				}
				logger.InfoContext(ctx, "request exit",
					"request_id", requestID,
					"method", r.Method,
					"path", r.URL.Path,
					"status", rec.status,
					"latency_ms", clk.Since(start).Milliseconds(),
				)
			}()
			next.ServeHTTP(rec, r)
		})
	}
}

// statusRecorder captures the written status for the exit log.
type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(status int) {
	r.status = status
	r.ResponseWriter.WriteHeader(status)
}

// inboundRequestID trusts a bounded, safe-character inbound id, else mints one.
func inboundRequestID(r *http.Request, ids *idgen.Generator) string {
	if id := strings.TrimSpace(r.Header.Get(HeaderRequestID)); isSafeRequestID(id) {
		return id
	}
	return newRequestID(ids)
}

// newRequestID mints a UUIDv7-derived 32-hex id. It never calls time.Now: the
// generator takes the injected clock (00 §3.2 #9 / 附录 I "生产代码禁 time.Now").
func newRequestID(ids *idgen.Generator) string {
	id, err := ids.New()
	if err != nil {
		// Entropy failure only degrades log correlation, never correctness.
		return "unknown-request-id"
	}
	return hex.EncodeToString(id[:])
}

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
