package metrics

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func discardLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func TestObserveHTTPAndRiverAndGather(t *testing.T) {
	t.Parallel()
	m := New()
	m.ObserveHTTP(http.MethodGet, "/api/healthz", http.StatusOK, 3*time.Millisecond)
	m.ObserveHTTP(http.MethodPost, "/api/auth/session", http.StatusUnauthorized, 12*time.Millisecond)
	m.ObserveRiverJob("default", "noop", "completed")
	m.SetRiverQueueDepth("default", 4)
	prev := DBPoolStats{}
	cur := DBPoolStats{MaxConns: 10, TotalConns: 3, IdleConns: 2, AcquiredConns: 1,
		AcquireCount: 5, AcquireDuration: 250 * time.Millisecond}
	m.ObserveDBPool(prev, cur)

	families, err := m.Registry().Gather()
	if err != nil {
		t.Fatalf("Gather() error: %v", err)
	}
	got := map[string]bool{}
	for _, fam := range families {
		got[fam.GetName()] = true
	}
	for _, want := range []string{
		"jufe_http_requests_total",
		"jufe_http_request_duration_seconds",
		"jufe_river_jobs_total",
		"jufe_river_queue_depth",
		"jufe_db_pool_conns",
		"jufe_db_pool_acquires_total",
		"jufe_db_pool_acquire_duration_seconds_total",
	} {
		if !got[want] {
			t.Errorf("metric %q not gathered; got %v", want, got)
		}
	}
}

func TestStatusClass(t *testing.T) {
	t.Parallel()
	tests := []struct {
		status int
		want   string
	}{
		{100, "1xx"}, {200, "2xx"}, {204, "2xx"}, {301, "3xx"},
		{400, "4xx"}, {404, "4xx"}, {500, "5xx"}, {503, "5xx"},
	}
	for _, tc := range tests {
		tc := tc
		t.Run(tc.want, func(t *testing.T) {
			t.Parallel()
			if got := statusClass(tc.status); got != tc.want {
				t.Fatalf("statusClass(%d) = %q, want %q", tc.status, got, tc.want)
			}
		})
	}
}

func TestHandlerServesPrometheusText(t *testing.T) {
	t.Parallel()
	m := New()
	m.ObserveHTTP(http.MethodGet, "/api/healthz", http.StatusOK, time.Millisecond)
	rec := httptest.NewRecorder()
	m.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	body := rec.Body.String()
	if !strings.Contains(body, "jufe_http_requests_total") {
		t.Fatalf("metrics body missing metric: %s", body[:min(len(body), 300)])
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "text/plain") {
		t.Fatalf("content-type = %q", ct)
	}
}

func TestEnsureLoopbackAddr(t *testing.T) {
	t.Parallel()
	tests := []struct {
		addr    string
		wantErr bool
	}{
		{"127.0.0.1:9090", false},
		{"127.0.0.1:0", false},
		{"[::1]:9090", false},
		{"localhost:9090", false},
		{"0.0.0.0:9090", true},
		{"10.1.2.3:9090", true},
		{":9090", true},
		{"127.0.0.1", true},
		{"not-an-ip:9090", true},
	}
	for _, tc := range tests {
		tc := tc
		t.Run(tc.addr, func(t *testing.T) {
			t.Parallel()
			err := EnsureLoopbackAddr(tc.addr)
			if (err != nil) != tc.wantErr {
				t.Fatalf("EnsureLoopbackAddr(%q) err = %v, wantErr=%v", tc.addr, err, tc.wantErr)
			}
		})
	}
}

func TestServerRejectsNonLoopback(t *testing.T) {
	t.Parallel()
	if _, err := NewServer("0.0.0.0:9090", New(), discardLogger()); err == nil {
		t.Fatal("NewServer(0.0.0.0) = nil error, want rejection")
	}
}

func TestServerServesAndShutsDown(t *testing.T) {
	t.Parallel()
	m := New()
	// Reserve an ephemeral loopback port, then hand it to the server.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	srv, err := NewServer(addr, m, discardLogger())
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.Run(ctx) }()

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := http.Get("http://" + addr + "/metrics")
		if err == nil {
			body, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("status = %d", resp.StatusCode)
			}
			if !strings.Contains(string(body), "go_") && !strings.Contains(string(body), "jufe_") {
				t.Fatalf("unexpected metrics body: %s", body)
			}
			cancel()
			select {
			case err := <-done:
				if err != nil {
					t.Fatalf("Run() error: %v", err)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("server did not shut down")
			}
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	cancel()
	<-done
	t.Fatal("metrics server never became reachable")
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}
