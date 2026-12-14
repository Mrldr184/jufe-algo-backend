// Package metrics owns the Prometheus metric set promised by 06 W1-B03.
//
// Design sources: 《接口怎么走》 (no cross-request cache; rate limiting), 06 W1-B03,
// 《代码怎么组织》 (shutdown). The registry is explicit and owned by the composition
// root — nothing here registers into prometheus.DefaultRegisterer implicitly.
package metrics

import (
	"net/http"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// Namespace prefixes every metric so dashboards can filter one service.
const Namespace = "jufe"

// Metrics is the process-wide metric set. Construct with New, then wire the
// HTTP middleware and River hooks from the composition root.
type Metrics struct {
	registry *prometheus.Registry

	httpRequests *prometheus.CounterVec
	httpDuration *prometheus.HistogramVec
	riverJobs    *prometheus.CounterVec
	riverDepth   *prometheus.GaugeVec
	dbConns      *prometheus.GaugeVec
	dbAcquires   prometheus.Counter
	dbAcquireDur prometheus.Counter
}

// New builds the registry and registers the platform collectors.
func New() *Metrics {
	m := &Metrics{
		registry: prometheus.NewRegistry(),
		httpRequests: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: Namespace,
			Subsystem: "http",
			Name:      "requests_total",
			Help:      "Total HTTP requests by method, route and status class.",
		}, []string{"method", "route", "status"}),
		httpDuration: prometheus.NewHistogramVec(prometheus.HistogramOpts{
			Namespace: Namespace,
			Subsystem: "http",
			Name:      "request_duration_seconds",
			Help:      "HTTP request latency in seconds.",
			Buckets:   []float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5},
		}, []string{"method", "route"}),
		riverJobs: prometheus.NewCounterVec(prometheus.CounterOpts{
			Namespace: Namespace,
			Subsystem: "river",
			Name:      "jobs_total",
			Help:      "River jobs processed by queue, kind and terminal state.",
		}, []string{"queue", "kind", "state"}),
		riverDepth: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Namespace: Namespace,
			Subsystem: "river",
			Name:      "queue_depth",
			Help:      "Pending River jobs per queue (sampled periodically by serve).",
		}, []string{"queue"}),
		dbConns: prometheus.NewGaugeVec(prometheus.GaugeOpts{
			Namespace: Namespace,
			Subsystem: "db",
			Name:      "pool_conns",
			Help:      "pgxpool connection counts by state.",
		}, []string{"state"}),
		dbAcquires: prometheus.NewCounter(prometheus.CounterOpts{
			Namespace: Namespace,
			Subsystem: "db",
			Name:      "pool_acquires_total",
			Help:      "Cumulative connection acquisitions from the pool.",
		}),
		dbAcquireDur: prometheus.NewCounter(prometheus.CounterOpts{
			Namespace: Namespace,
			Subsystem: "db",
			Name:      "pool_acquire_duration_seconds_total",
			Help:      "Cumulative time spent acquiring pool connections, in seconds.",
		}),
	}
	m.registry.MustRegister(
		m.httpRequests, m.httpDuration, m.riverJobs, m.riverDepth,
		m.dbConns, m.dbAcquires, m.dbAcquireDur,
	)
	return m
}

// Registry exposes the registry for tests and River's own collectors (W1-B21).
func (m *Metrics) Registry() *prometheus.Registry { return m.registry }

// ObserveHTTP records one HTTP request. status is the HTTP status code; it is
// bucketed into its class ("2xx", "4xx", …) to keep cardinality bounded.
func (m *Metrics) ObserveHTTP(method, route string, status int, d time.Duration) {
	m.httpRequests.WithLabelValues(method, route, statusClass(status)).Inc()
	m.httpDuration.WithLabelValues(method, route).Observe(d.Seconds())
}

// ObserveRiverJob records one finished River job.
func (m *Metrics) ObserveRiverJob(queue, kind, state string) {
	m.riverJobs.WithLabelValues(queue, kind, state).Inc()
}

// SetRiverQueueDepth publishes the pending job count for a queue.
func (m *Metrics) SetRiverQueueDepth(queue string, depth float64) {
	m.riverDepth.WithLabelValues(queue).Set(depth)
}

// DBPoolStats is a transport-neutral snapshot of pgxpool.Stat so the metrics
// package stays unit-testable without a live Postgres.
type DBPoolStats struct {
	MaxConns             int32
	TotalConns           int32
	IdleConns            int32
	AcquiredConns        int32
	ConstructingConns    int32
	AcquireCount         int64
	CanceledAcquireCount int64
	NewConnsCount        int64
	EmptyAcquireCount    int64
	AcquireDuration      time.Duration
	EmptyAcquireWait     time.Duration
}

// ObserveDBPool publishes a pool snapshot. Accumulated counters are derived by
// the caller comparing consecutive snapshots (pgxpool exposes monotonic totals).
func (m *Metrics) ObserveDBPool(prev, cur DBPoolStats) {
	m.dbConns.WithLabelValues("max").Set(float64(cur.MaxConns))
	m.dbConns.WithLabelValues("total").Set(float64(cur.TotalConns))
	m.dbConns.WithLabelValues("idle").Set(float64(cur.IdleConns))
	m.dbConns.WithLabelValues("acquired").Set(float64(cur.AcquiredConns))
	m.dbConns.WithLabelValues("constructing").Set(float64(cur.ConstructingConns))
	if delta := cur.AcquireCount - prev.AcquireCount; delta > 0 {
		m.dbAcquires.Add(float64(delta))
	}
	if delta := cur.AcquireDuration - prev.AcquireDuration; delta > 0 {
		m.dbAcquireDur.Add(delta.Seconds())
	}
}

// Handler serves /metrics in the Prometheus text format.
func (m *Metrics) Handler() http.Handler {
	return promhttp.HandlerFor(m.registry, promhttp.HandlerOpts{})
}

func statusClass(status int) string {
	switch {
	case status >= 500:
		return "5xx"
	case status >= 400:
		return "4xx"
	case status >= 300:
		return "3xx"
	case status >= 200:
		return "2xx"
	default:
		return "1xx"
	}
}
