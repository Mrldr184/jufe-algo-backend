package httpapi

import (
	"bytes"
	"log/slog"
	"net/http"
	"strings"

	"jufe-algo/internal/platform/problem"
)

// maxFallbackBuffer bounds how much body we hold back while deciding whether a
// framework-generated error response must be rewritten. Streaming responses larger
// than this are passed through untouched (we must never buffer a file download).
const maxFallbackBuffer = 8 << 10 // 8 KiB

// rewriteableStatuses are the statuses whose plain-text bodies violate 00 §5.1 #2.
// 500 is included because oapi-codegen/serveMux internals may emit text; any body
// without a problem+json content type must not reach clients.
var rewriteableStatuses = map[int]struct{}{
	http.StatusNotFound:            {},
	http.StatusMethodNotAllowed:    {},
	http.StatusInternalServerError: {},
}

// ProblemFallback guarantees the problem+json contract for responses produced by
// **nested** handlers (generated strict-server, W0 shim, any http.Handler we mount).
//
// Why this exists (00 §5.1 #2 + H §10 pit #4/#17): our top-level mux only sees the
// routes it registers. Once a request matches a mounted subtree (e.g. /api/auth/),
// the *inner* ServeMux produces its own 404/405 in text/plain and that response
// never passes through the outer fallback. Tested 2026-12-08: PUT /api/auth/session
// returned `405 text/plain` on the production constructor.
//
// Rules:
//   - only 404/405/500, and only when the content type is NOT already problem+json;
//   - bodies are buffered up to maxFallbackBuffer bytes; larger ones pass through;
//   - 204/304 and other no-body statuses are never rewritten;
//   - an existing Allow header is preserved on the 405 replacement.
func ProblemFallback(logger *slog.Logger) func(http.Handler) http.Handler {
	if logger == nil {
		logger = slog.Default()
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			writer := &fallbackWriter{ResponseWriter: w}
			next.ServeHTTP(writer, r)
			writer.finish(w, r, logger)
		})
	}
}

// fallbackWriter buffers a candidate error response and decides at the end.
type fallbackWriter struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
	body        bytes.Buffer
	overflow    bool
}

// WriteHeader records the status; headers are committed lazily in finish.
func (w *fallbackWriter) WriteHeader(status int) {
	if w.wroteHeader {
		return
	}
	w.wroteHeader = true
	w.status = status
}

// Write buffers the body until finish decides, or streams once the cap is hit.
func (w *fallbackWriter) Write(p []byte) (int, error) {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	if w.overflow {
		return w.ResponseWriter.Write(p)
	}
	if w.body.Len()+len(p) > maxFallbackBuffer {
		w.startOverflow()
		return w.ResponseWriter.Write(p)
	}
	return w.body.Write(p)
}

// startOverflow flushes what we held so far and switches to pass-through mode.
func (w *fallbackWriter) startOverflow() {
	w.overflow = true
	w.commitHeaders()
	if w.body.Len() > 0 {
		_, _ = w.ResponseWriter.Write(w.body.Bytes())
		w.body.Reset()
	}
}

// commitHeaders writes the recorded status exactly once.
func (w *fallbackWriter) commitHeaders() {
	if w.wroteHeader {
		w.ResponseWriter.WriteHeader(w.status)
		return
	}
	w.ResponseWriter.WriteHeader(http.StatusOK)
}

// finish either rewrites the response as problem+json or flushes it unchanged.
func (w *fallbackWriter) finish(base http.ResponseWriter, r *http.Request, logger *slog.Logger) {
	if w.overflow {
		return // already streaming to the client, cannot rewrite
	}
	if w.shouldRewrite() {
		w.writeProblem(base, r, logger)
		return
	}
	w.commitHeaders()
	if w.body.Len() > 0 {
		_, _ = base.Write(w.body.Bytes())
	}
}

// shouldRewrite is the single decision point for the rewrite.
func (w *fallbackWriter) shouldRewrite() bool {
	if _, ok := rewriteableStatuses[w.status]; !ok {
		return false
	}
	if isProblemContentType(w.Header().Get("Content-Type")) {
		return false
	}
	return true
}

// writeProblem replaces the buffered body with the contract error payload.
func (w *fallbackWriter) writeProblem(base http.ResponseWriter, r *http.Request, logger *slog.Logger) {
	if allow := w.Header().Get("Allow"); allow != "" {
		base.Header().Set("Allow", allow)
	}
	payload := problemPayload(w.status)
	logger.WarnContext(r.Context(), "rewrote framework error response to problem+json",
		"trace_id", problem.TraceID(r.Context()),
		"status", w.status,
		"original_content_type", w.Header().Get("Content-Type"),
		"original_body_bytes", w.body.Len())
	problem.Write(base, r, payload)
}

// problemPayload maps the leaked status to the documented code/detail pair.
func problemPayload(status int) problem.Problem {
	switch status {
	case http.StatusNotFound:
		return problem.FromError(problem.ErrNotFound("请求的资源不存在。"))
	case http.StatusMethodNotAllowed:
		return problem.Problem{Status: http.StatusMethodNotAllowed,
			Code: problem.MethodNotAllowed, Detail: "该资源不支持当前请求方法。"}
	default:
		return problem.FromError(problem.ErrInternal("服务内部错误，请稍后重试。"))
	}
}

// isProblemContentType reports whether the handler already produced problem+json.
func isProblemContentType(contentType string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(contentType)), "application/problem+json")
}

// Flush lets streaming handlers drain what we buffered, then stream normally.
func (w *fallbackWriter) Flush() {
	if !w.overflow {
		w.startOverflow()
	}
	if flusher, ok := w.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

// Unwrap exposes the underlying writer to http.ResponseController.
func (w *fallbackWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
