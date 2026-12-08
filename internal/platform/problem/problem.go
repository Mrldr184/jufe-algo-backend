// Package problem writes RFC 9457 problem+json responses.
//
// Design source: 00 §5.1 #2 / §5.3, 08 §2, api/openapi/components/problem.yaml.
// Fixed members: type/title/status/detail/instance/code/trace_id/metadata.
// Full error mapping (middleware, Nginx, OpenAPI error encoder) is W1-B11; this
// file only provides the minimal writer + trace-id plumbing needed by W0-14.
package problem

import (
	"context"
	"encoding/json"
	"net/http"
)

const mediaType = "application/problem+json"

// Problem is the RFC 9457 body shared by handlers, middleware and Nginx.
type Problem struct {
	Type     string         `json:"type"`
	Title    string         `json:"title"`
	Status   int            `json:"status"`
	Detail   string         `json:"detail,omitempty"`
	Instance string         `json:"instance,omitempty"`
	Code     string         `json:"code"`
	TraceID  string         `json:"trace_id"`
	Metadata map[string]any `json:"metadata,omitempty"`
}

// Write emits p as application/problem+json and fills the conventional defaults:
// type=about:blank, title from the status text, instance from the request path,
// trace_id from the request context.
func Write(w http.ResponseWriter, r *http.Request, p Problem) {
	if p.Status == 0 {
		p.Status = http.StatusInternalServerError
	}
	if p.Type == "" {
		p.Type = "about:blank"
	}
	if p.Title == "" {
		p.Title = http.StatusText(p.Status)
	}
	if p.Instance == "" {
		p.Instance = r.URL.Path
	}
	if p.TraceID == "" {
		p.TraceID = TraceID(r.Context())
	}
	if p.TraceID == "" {
		p.TraceID = "unknown"
	}
	w.Header().Set("Content-Type", mediaType)
	w.WriteHeader(p.Status)
	// Headers are already committed; an encode failure cannot be reported here.
	_ = json.NewEncoder(w).Encode(p)
}

// WriteError is the minimal status+code -> problem mapping used by W0 handlers.
func WriteError(w http.ResponseWriter, r *http.Request, status int, code, detail string) {
	Write(w, r, Problem{Status: status, Code: code, Detail: detail})
}

// traceIDKey is a private context key type to avoid collisions.
type traceIDKey struct{}

// WithTraceID attaches the request id used as problem.trace_id and X-Request-ID.
func WithTraceID(ctx context.Context, traceID string) context.Context {
	return context.WithValue(ctx, traceIDKey{}, traceID)
}

// TraceID returns the request id stored in ctx, or "" when absent.
func TraceID(ctx context.Context) string {
	traceID, _ := ctx.Value(traceIDKey{}).(string)
	return traceID
}
