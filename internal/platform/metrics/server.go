// Package metrics (continued): the loopback-only /metrics server.
//
// 《本地跑起来》 requires METRICS_ADDR (default 127.0.0.1:9090) and 06 W1-B03 requires
// "/metrics 仅本机"; this file refuses to bind a non-loopback address.
package metrics

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"time"
)

// Server is a dedicated HTTP server exposing only /metrics.
type Server struct {
	srv    *http.Server
	logger *slog.Logger
}

// NewServer builds the metrics server. It rejects non-loopback listen
// addresses so metrics can never be exposed publicly by accident.
func NewServer(addr string, m *Metrics, logger *slog.Logger) (*Server, error) {
	if err := EnsureLoopbackAddr(addr); err != nil {
		return nil, err
	}
	if logger == nil {
		logger = slog.Default()
	}
	mux := http.NewServeMux()
	mux.Handle("/metrics", m.Handler())
	return &Server{
		srv: &http.Server{
			Addr:              addr,
			Handler:           mux,
			ReadHeaderTimeout: 5 * time.Second,
		},
		logger: logger,
	}, nil
}

// Run serves until ctx is cancelled, then shuts down within 5s.
func (s *Server) Run(ctx context.Context) error {
	errCh := make(chan error, 1)
	go func() {
		s.logger.Info("metrics: listening", "addr", s.srv.Addr)
		errCh <- s.srv.ListenAndServe()
	}()
	select {
	case err := <-errCh:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return fmt.Errorf("metrics server: %w", err)
	case <-ctx.Done():
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := s.srv.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("metrics shutdown: %w", err)
	}
	return nil
}

// EnsureLoopbackAddr validates that addr binds a loopback interface only.
func EnsureLoopbackAddr(addr string) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("METRICS_ADDR %q: must be host:port: %w", addr, err)
	}
	if host == "" {
		return fmt.Errorf("METRICS_ADDR %q: empty host would bind all interfaces; use 127.0.0.1:9090", addr)
	}
	if host == "localhost" {
		return nil
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return fmt.Errorf("METRICS_ADDR %q: host must be a loopback IP or localhost", addr)
	}
	if !ip.IsLoopback() {
		return fmt.Errorf("METRICS_ADDR %q: metrics must stay on loopback (127.0.0.1:9090)", addr)
	}
	return nil
}
