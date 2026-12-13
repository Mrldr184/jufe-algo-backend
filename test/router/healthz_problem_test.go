package router_test

// A3(b) — healthz degraded branch and problem-fallback coverage ported from the retired
// W0 contract suite (task-29 A3 + A5).
//
// Why this file exists: the W0 fake /api/auth/session handler (httpapi.NewRouter) was
// removed when the W1 platform router landed, so the W0-only contract tests could not
// compile any more. The parts that still describe the current contract are kept here;
// the session/CSRF contract is covered independently by test/security against the real
// session manager.

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"jufe-algo/internal/platform/httpapi"
)

// TestHealthzDegradedWhenDBDown covers 08:225: a failing DB probe must produce 503 with
// status=degraded and db=down, still as plain JSON (never problem+json).
func TestHealthzDegradedWhenDBDown(t *testing.T) {
	handler := httpapi.HealthHandler(httpapi.HealthDeps{
		Version: "test",
		DB:      func(ctx context.Context) error { return errors.New("connection refused") },
		Migration: func(ctx context.Context) (int64, bool, error) {
			return 1, true, nil
		},
		River: func(ctx context.Context) (int64, error) { return 0, nil },
	})

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503 when the DB probe fails (08:225)", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Fatalf("Content-Type = %q, want application/json (healthz 用普通 JSON)", ct)
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode healthz body: %v", err)
	}
	if body["status"] != "degraded" || body["db"] != "down" {
		t.Fatalf("healthz body = %v, want status=degraded db=down", body)
	}
	// The degraded body must not leak the driver error text.
	if strings.Contains(rec.Body.String(), "connection refused") {
		t.Fatalf("healthz leaks the probe error: %s", rec.Body.String())
	}
}

// TestHealthzDegradedWhenMigrationMismatch covers the migration probe branch (00:260).
func TestHealthzDegradedWhenMigrationMismatch(t *testing.T) {
	handler := httpapi.HealthHandler(httpapi.HealthDeps{
		Version:   "test",
		DB:        func(ctx context.Context) error { return nil },
		Migration: func(ctx context.Context) (int64, bool, error) { return 0, false, nil },
		River:     func(ctx context.Context) (int64, error) { return 0, nil },
	})
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503 when the migration probe reports not-ok", rec.Code)
	}
}

// TestHealthzOKIncludesMigrationAndRiver covers the W0-06 gap G-1 closure: the body now
// carries migration and river in addition to status/db/version.
func TestHealthzOKIncludesMigrationAndRiver(t *testing.T) {
	handler := httpapi.HealthHandler(httpapi.HealthDeps{
		Version:   "test-version",
		DB:        func(ctx context.Context) error { return nil },
		Migration: func(ctx context.Context) (int64, bool, error) { return 1, true, nil },
		River:     func(ctx context.Context) (int64, error) { return 7, nil },
	})
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	for _, member := range []string{"status", "db", "migration", "river", "version"} {
		if _, ok := body[member]; !ok {
			t.Fatalf("healthz body missing %q: %v (G-1: 08:225 lists migration + river.queued)", member, body)
		}
	}
	// 08 §2.3 的 body 是五个字段：数据源新鲜度只进鉴权后台接口，探针 body 不长大。
	if _, ok := body["sources"]; ok {
		t.Fatalf("healthz body gained a %q key: %v (the probe body must stay the five fields)", "sources", body)
	}
}

// TestProblemFallbackRewritesTextPlain covers the central ProblemFallback guarantee:
// a downstream handler that writes a plain-text error is rewritten to problem+json.
func TestProblemFallbackRewritesTextPlain(t *testing.T) {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	inner := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, "boom: internal detail")
	})
	handler := httpapi.ProblemFallback(logger)(inner)

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/x", nil))

	if ct := rec.Header().Get("Content-Type"); ct != "application/problem+json" {
		t.Fatalf("Content-Type = %q, want application/problem+json (00 §5.1 #2 三层统一)", ct)
	}
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "internal detail") {
		t.Fatalf("fallback leaked the original body: %s", rec.Body.String())
	}
}
