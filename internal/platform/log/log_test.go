package log

import (
	"bufio"
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"jufe-algo/internal/platform/clock"
)

func decodeLines(t *testing.T, buf *bytes.Buffer) []map[string]any {
	t.Helper()
	var out []map[string]any
	sc := bufio.NewScanner(strings.NewReader(buf.String()))
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatalf("invalid JSON log line %q: %v", line, err)
		}
		out = append(out, rec)
	}
	return out
}

func TestNewJSONLevel(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		level     slog.Level
		wantLines int
	}{
		{"info hides debug", slog.LevelInfo, 1},
		{"debug shows debug", slog.LevelDebug, 2},
	}
	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var buf bytes.Buffer
			logger := New(tc.level, &buf)
			logger.Debug("dbg", "k", "v")
			logger.Info("inf", "k", "v")
			lines := decodeLines(t, &buf)
			if len(lines) != tc.wantLines {
				t.Fatalf("lines = %d, want %d", len(lines), tc.wantLines)
			}
			last := lines[len(lines)-1]
			if last["msg"] != "inf" || last["level"] != "INFO" {
				t.Fatalf("unexpected record: %v", last)
			}
		})
	}
}

func TestMiddlewareEmitsEnterAndExitWithSameRequestID(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	logger := New(slog.LevelInfo, &buf)
	clk := clock.NewFixed(time.Date(2026, 12, 7, 12, 0, 0, 0, time.UTC))
	handler := Middleware(logger, clk)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		clk.Advance(7 * time.Millisecond)
		w.WriteHeader(http.StatusTeapot)
	}))
	req := httptest.NewRequest(http.MethodGet, "/api/healthz", nil)
	req.Header.Set(HeaderRequestID, "client-id-123")
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	lines := decodeLines(t, &buf)
	if len(lines) != 2 {
		t.Fatalf("log lines = %d, want 2 (enter/exit); got %v", len(lines), lines)
	}
	if lines[0]["msg"] != "request enter" || lines[1]["msg"] != "request exit" {
		t.Fatalf("messages = %v/%v", lines[0]["msg"], lines[1]["msg"])
	}
	if lines[0]["request_id"] != "client-id-123" || lines[1]["request_id"] != "client-id-123" {
		t.Fatalf("request ids = %v/%v", lines[0]["request_id"], lines[1]["request_id"])
	}
	if got := lines[1]["status"]; got != float64(http.StatusTeapot) {
		t.Fatalf("status = %v, want %d", got, http.StatusTeapot)
	}
	if got := lines[1]["latency_ms"]; got != float64(7) {
		t.Fatalf("latency_ms = %v, want 7", got)
	}
	if got := rec.Header().Get(HeaderRequestID); got != "client-id-123" {
		t.Fatalf("response header = %q", got)
	}
}

func TestMiddlewareGeneratesRequestIDWhenMissing(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	logger := New(slog.LevelInfo, &buf)
	handler := Middleware(logger, clock.System{})(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	id := rec.Header().Get(HeaderRequestID)
	if len(id) != 32 {
		t.Fatalf("generated id = %q (len %d), want 32 hex chars", id, len(id))
	}
	lines := decodeLines(t, &buf)
	if lines[1]["request_id"] != id {
		t.Fatalf("exit log id = %v, want %s", lines[1]["request_id"], id)
	}
}

func TestMiddlewareRejectsUnsafeInboundRequestID(t *testing.T) {
	t.Parallel()
	tests := []string{
		"has space",
		"bad\nline",
		strings.Repeat("a", maxRequestIDLen+1),
	}
	for _, inbound := range tests {
		inbound := inbound
		t.Run("unsafe", func(t *testing.T) {
			t.Parallel()
			var buf bytes.Buffer
			logger := New(slog.LevelError, &buf) // silence info lines
			handler := Middleware(logger, clock.System{})(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
			req := httptest.NewRequest(http.MethodGet, "/", nil)
			req.Header.Set(HeaderRequestID, inbound)
			rec := httptest.NewRecorder()
			handler.ServeHTTP(rec, req)
			if got := rec.Header().Get(HeaderRequestID); got == inbound {
				t.Fatalf("unsafe inbound id %q was echoed back", inbound)
			}
		})
	}
}

func TestMiddlewarePanicLogsErrorAndRepanics(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	logger := New(slog.LevelInfo, &buf)
	handler := Middleware(logger, clock.System{})(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic("boom")
	}))
	defer func() {
		if recover() == nil {
			t.Fatal("panic was swallowed")
		}
		lines := decodeLines(t, &buf)
		if len(lines) != 2 {
			t.Fatalf("lines = %d, want 2", len(lines))
		}
		exit := lines[1]
		if exit["level"] != "ERROR" {
			t.Fatalf("exit level = %v, want ERROR", exit["level"])
		}
		if _, ok := exit["panic"]; !ok {
			t.Fatalf("exit record missing panic field: %v", exit)
		}
	}()
	handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/", nil))
}

func TestWithDomainAndFromContext(t *testing.T) {
	t.Parallel()
	var buf bytes.Buffer
	base := New(slog.LevelInfo, &buf)
	ctx := WithRequestID(t.Context(), base, "rid-1")
	WithDomain(ctx, "iam").InfoContext(ctx, "domain call")
	lines := decodeLines(t, &buf)
	if len(lines) != 1 {
		t.Fatalf("lines = %d", len(lines))
	}
	rec := lines[0]
	if rec["domain"] != "iam" || rec["request_id"] != "rid-1" {
		t.Fatalf("fields = %v", rec)
	}
	if RequestID(ctx) != "rid-1" {
		t.Fatalf("RequestID = %q", RequestID(ctx))
	}
	if RequestID(t.Context()) != "" {
		t.Fatal("RequestID on bare ctx should be empty")
	}
	if FromContext(ctx).Handler() == nil {
		t.Fatal("FromContext returned nil logger")
	}
}
