package w7perf_test

// Measurement primitives for the W7-03 baseline: nearest-rank percentiles, one
// sequential sampler for the read/export paths, and the summary struct the report
// renders. Thresholds are declared by the caller before any sample is taken.

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"sort"
	"time"
)

type scenarioResult struct {
	Group    string            `json:"group"`
	Name     string            `json:"name"`
	N        int               `json:"n"`
	MinMS    float64           `json:"min_ms"`
	P50MS    float64           `json:"p50_ms"`
	P95MS    float64           `json:"p95_ms"`
	P99MS    float64           `json:"p99_ms"`
	MaxMS    float64           `json:"max_ms"`
	AvgMS    float64           `json:"avg_ms"`
	BudgetMS float64           `json:"budget_ms"`
	Pass     bool              `json:"pass"`
	Extra    map[string]string `json:"extra,omitempty"`
	Failure  string            `json:"failure,omitempty"`
}

// percentile uses the nearest-rank method, the same definition as W3b-09 so the
// P50/P95 columns are directly comparable. When N<100 the P99 rank is N (the
// maximum); the report says so explicitly instead of pretending otherwise.
func percentile(sorted []time.Duration, p float64) time.Duration {
	if len(sorted) == 0 {
		return 0
	}
	rank := int(math.Ceil(p / 100 * float64(len(sorted))))
	if rank < 1 {
		rank = 1
	}
	if rank > len(sorted) {
		rank = len(sorted)
	}
	return sorted[rank-1]
}

func milliseconds(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }

func summarize(group, name string, budget time.Duration, durations []time.Duration, extra map[string]string) scenarioResult {
	sorted := append([]time.Duration(nil), durations...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
	var total time.Duration
	for _, d := range sorted {
		total += d
	}
	result := scenarioResult{
		Group: group, Name: name, N: len(sorted), BudgetMS: milliseconds(budget),
		MinMS: milliseconds(sorted[0]), MaxMS: milliseconds(sorted[len(sorted)-1]),
		P50MS: milliseconds(percentile(sorted, 50)), P95MS: milliseconds(percentile(sorted, 95)),
		P99MS: milliseconds(percentile(sorted, 99)), AvgMS: milliseconds(total / time.Duration(len(sorted))),
		Pass: percentile(sorted, 95) <= budget, Extra: extra,
	}
	return result
}

// measureSequential warms up then times every drained operation. Any error marks the
// scenario FAIL; it never silently drops a sample.
func (s *perfStack) measureSequential(ctx context.Context, group, name, path, cookie string,
	budget time.Duration, iterations, warmups int) scenarioResult {
	client := s.newClient()
	op := func() error { return s.expectStatusOK(ctx, client, path, cookie) }
	return s.measureOp(ctx, group, name, budget, iterations, warmups, nil, op)
}

// measureOp is the generic sampler (also used for direct service calls).
func (s *perfStack) measureOp(ctx context.Context, group, name string, budget time.Duration,
	iterations, warmups int, extra map[string]string, op func() error) scenarioResult {
	for i := 0; i < warmups; i++ {
		if err := op(); err != nil {
			result := scenarioResult{Group: group, Name: name, BudgetMS: milliseconds(budget),
				Extra: extra, Failure: fmt.Sprintf("warmup %d: %v", i, err)}
			return result
		}
	}
	durations := make([]time.Duration, 0, iterations)
	for i := 0; i < iterations; i++ {
		start := time.Now()
		if err := op(); err != nil {
			result := scenarioResult{Group: group, Name: name, BudgetMS: milliseconds(budget),
				Extra: extra, Failure: fmt.Sprintf("iteration %d: %v", i, err)}
			return result
		}
		durations = append(durations, time.Since(start))
	}
	return summarize(group, name, budget, durations, extra)
}

func (s *perfStack) newClient() *http.Client {
	return &http.Client{Timeout: 180 * time.Second, Transport: &http.Transport{
		Proxy:               nil,
		MaxIdleConns:        256,
		MaxIdleConnsPerHost: 256,
		IdleConnTimeout:     90 * time.Second,
		DisableCompression:  true,
	}}
}

func (s *perfStack) expectStatusOK(ctx context.Context, client *http.Client, path, cookie string) error {
	status, body, _, err := s.do(ctx, client, http.MethodGet, path, cookie, "", nil)
	if err != nil {
		return err
	}
	if status != http.StatusOK {
		return fmt.Errorf("GET %s: status %d body %s", path, status, truncate(body, 300))
	}
	return nil
}

func (s *perfStack) expectStatus(ctx context.Context, client *http.Client, method, path, cookie, csrf string,
	body []byte, want int) ([]byte, http.Header, error) {
	status, raw, header, err := s.do(ctx, client, method, path, cookie, csrf, body)
	if err != nil {
		return nil, nil, err
	}
	if status != want {
		return nil, nil, fmt.Errorf("%s %s: status %d, want %d, body %s", method, path, status, want, truncate(raw, 400))
	}
	return raw, header, nil
}
