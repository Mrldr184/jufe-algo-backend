package httpapi

import (
	"log/slog"
	"net/http"

	"jufe-algo/internal/platform/problem"
	"jufe-algo/internal/platform/session"
)

// ErrorEncoder is the single HTTP error boundary (00 §5.1 #2, 03 §httpkit).
//
// It is wired as oapi-codegen's strict-server ErrorHandler and as the handler for
// middleware-level failures, so every 401/403/409/422/429/500 leaves as
// application/problem+json with the documented code vocabulary.
func ErrorEncoder(logger *slog.Logger) func(http.ResponseWriter, *http.Request, error) {
	if logger == nil {
		logger = slog.Default()
	}
	return func(w http.ResponseWriter, r *http.Request, err error) {
		if err == nil {
			return
		}
		payload := problem.FromError(err)
		if payload.Status >= http.StatusInternalServerError {
			logger.ErrorContext(r.Context(), "request failed",
				"trace_id", problem.TraceID(r.Context()),
				"code", payload.Code,
				"status", payload.Status,
				"error", err)
		}
		problem.Write(w, r, payload)
	}
}

// RequestErrorEncoder maps oapi-codegen request-decoding failures (bad JSON body,
// wrong types, missing media type) to the contract's 400 problem instead of the
// generated default, which writes `can't decode JSON body: EOF` as text/plain.
func RequestErrorEncoder() func(http.ResponseWriter, *http.Request, error) {
	return func(w http.ResponseWriter, r *http.Request, err error) {
		problem.Write(w, r, problem.FromError(problem.ErrInvalid("请求体不是合法的 JSON 或字段类型不正确。")))
	}
}

// RequireUser rejects anonymous requests on private routes with 401 problem+json.
//
// NewRouterPlatform mounts it around the whole private tree when Sessions is set,
// so every private route (including ones added later) gets a default login gate.
// It runs after the session middleware, so the session is already loaded.
func RequireUser(sessions *session.Manager) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if sessions == nil || sessions.UserID(r.Context()) == "" {
				problem.Write(w, r, problem.FromError(problem.ErrUnauthenticated("请先登录。")))
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// WriteProblemStatus is the middleware-level convenience for status+code failures
// (rate limiting, payload limits, upgrade gates) that have no *problem.Error.
func WriteProblemStatus(w http.ResponseWriter, r *http.Request, status int, code problem.Code, detail string) {
	problem.Write(w, r, problem.Problem{Status: status, Code: code, Detail: detail})
}
