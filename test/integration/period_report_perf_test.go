//go:build integration

package integration_test

import (
	"os"
	"testing"
	"time"
)

// TestPeriodReportL3PerformanceSeed is the opt-in 500-user / 200k-submission
// benchmark. Run with JUFE_TEST_POSTGRES_DSN and JUFE_REPORT_PERF=1 so routine CI
// suites stay bounded; the elapsed value is the evidence for design 10.1.
func TestPeriodReportL3PerformanceSeed(t *testing.T) {
	if os.Getenv("JUFE_REPORT_PERF") != "1" {
		t.Skip("set JUFE_REPORT_PERF=1 to run the 500-user / 200k-submission benchmark")
	}
	f := newPRFixture(t)
	if _, err := f.pool.Exec(f.ctx, `
		INSERT INTO iam.users (id,username,name,role,status,password_hash,created_at)
		SELECT gen_random_uuid(), 'perf_' || g, '性能用户', 'STUDENT', 'ACTIVE', 'x', $1
		FROM generate_series(1,500) g`, f.window.Start.Add(time.Hour)); err != nil {
		t.Fatalf("seed 500 users: %v", err)
	}
	if _, err := f.pool.Exec(f.ctx, `
		WITH u AS (
			SELECT id, row_number() OVER (ORDER BY username) AS rn
			FROM iam.users WHERE username LIKE 'perf_%'
		), gs AS (
			SELECT g, ((g - 1) % 500) + 1 AS rn FROM generate_series(1,200000) g
		)
		INSERT INTO ojdata.submissions
			(id,user_id,platform,external_submit_id,problem_key,problem_name,verdict,language,submitted_at)
		SELECT gen_random_uuid(), u.id,
			CASE WHEN g % 3 = 0 THEN 'ATCODER' ELSE 'CODEFORCES' END,
			'perf-' || g, 'perf-key-' || (g % 5000), '性能题',
			CASE WHEN g % 5 = 0 THEN 'WRONG_ANSWER' ELSE 'AC' END, 'C++',
			$1::timestamptz + ((g % 230000) * interval '1 second')
		FROM gs JOIN u USING (rn)`, f.window.Start); err != nil {
		t.Fatalf("seed 200k submissions: %v", err)
	}
	var n int64
	if err := f.pool.QueryRow(f.ctx, "SELECT count(*) FROM ojdata.submissions").Scan(&n); err != nil || n < 200000 {
		t.Fatalf("submission count=%d err=%v", n, err)
	}
	// Warm one run, then measure the same fixed-clock report end-to-end.
	_ = prGenerate(t, f, "WEEK")
	const runs = 3
	var worst time.Duration
	for i := 0; i < runs; i++ {
		start := time.Now()
		rep := prGenerate(t, f, "WEEK")
		elapsed := time.Since(start)
		if len(rep.Sections) != 30 {
			t.Fatalf("sections=%d", len(rep.Sections))
		}
		if elapsed > worst {
			worst = elapsed
		}
	}
	t.Logf("period report performance: 500 users, %d submissions, %d runs, worst=%s", n, runs, worst)
	if worst > 1500*time.Millisecond {
		t.Fatalf("worst run=%s exceeds 1.5s budget", worst)
	}
}
