//go:build integration

package perfseed_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"jufe-algo/test/perfseed"
)

// TestPerfBaseline seeds the 500-user / 200k-submission fixture and writes the
// EXPLAIN + latency evidence into .tmp/w4/perf. It is idempotent: every run
// removes only the perf_ / perf- rows first.
func TestPerfBaseline(t *testing.T) {
	dsn := os.Getenv("JUFE_TEST_POSTGRES_DSN")
	if dsn == "" {
		t.Skip("JUFE_TEST_POSTGRES_DSN not set: the perf baseline needs the 127.0.0.1:15433/algo rehearsal database")
	}
	if err := perfseed.ValidateDSN(dsn); err != nil {
		// 性能基线种子器不是 PR 门禁：CI 的集成 DSN（127.0.0.1:5432/postgres）会落到这里。
		// 显式 skip 而不是 Fatal —— 跳过必须带原因出现在 -v / CI 日志里，不能静默通过。
		t.Skipf("perfseed 需要演练库 127.0.0.1:15433/algo；当前 DSN 不匹配：%v", err)
	}
	root, err := moduleRoot()
	if err != nil {
		t.Fatalf("module root: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	report, err := perfseed.Execute(ctx, dsn, perfseed.DefaultConfig(), filepath.Join(root, ".tmp", "w4", "perf"))
	if err != nil {
		t.Fatalf("perfseed: %v", err)
	}
	t.Logf("seeded %d users / %d submissions in %s (total %s)",
		report.Config.Users, report.Config.Submissions, report.SeedDuration, report.TotalDuration)
	t.Logf("reports: .tmp/w4/perf/explain.md and .tmp/w4/perf/PERF-BASELINE.md")
	for _, l := range report.Latencies {
		t.Logf("%-46s p50=%7.3fms p95=%7.3fms rows=%d", l.Name, toMS(l.P50), toMS(l.P95), l.Rows)
	}
}

func toMS(d time.Duration) float64 { return float64(d) / float64(time.Millisecond) }

func moduleRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, statErr := os.Stat(filepath.Join(dir, "go.mod")); statErr == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", os.ErrNotExist
		}
		dir = parent
	}
}
