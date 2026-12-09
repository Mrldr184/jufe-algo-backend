//go:build integration

package repo_test

// G-29（P2，矩阵 E48）：sync_job「2h 未推进 → EXPIRED」的 SQL/状态机断言（repo 层直调）。
//
// 规范来源：08 §2.7-3 / §3 状态机（QUEUED|RUNNING → EXPIRED，CAS + River，2h 过期）、
// 07 §3.4 过期清理列口径。断言：阈值边界（>2h 才过期）、终态字段（finished_at/error_code）、
// SUCCEEDED 不受影响、重复清理幂等、过期释放活跃唯一键、service 默认阈值就是 2h。

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"

	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/oji/internal/repo"
	"jufe-algo/test/testutil"
)

func TestIntegrationSyncJobExpireThresholdG29(t *testing.T) {
	_ = testutil.RequirePostgres(t, "OJI sync job expiry threshold")
	pool, _ := integrationPool(t)
	defer pool.Close()
	ctx := context.Background()

	if app.DefaultExpireThreshold != 2*time.Hour {
		t.Fatalf("DefaultExpireThreshold = %s, want 2h (08 §2.7-3)", app.DefaultExpireThreshold)
	}

	jobs := repo.NewSyncJobRepo(pool)
	userID := uuid.NewString()

	insert := func(platform, kind string) app.SyncJob {
		job, ok, err := jobs.Insert(ctx, app.SyncJob{ID: uuid.NewString(), UserID: userID,
			Platform: &platform, Kind: kind})
		if err != nil || !ok {
			t.Fatalf("insert %s/%s = (%+v, %v, %v)", platform, kind, job, ok, err)
		}
		return job
	}
	backdate := func(job app.SyncJob, age time.Duration) {
		if _, err := pool.Exec(ctx,
			"UPDATE oj.sync_jobs SET created_at = now() - make_interval(secs => $2) WHERE id = $1",
			uuid.MustParse(job.ID), age.Seconds()); err != nil {
			t.Fatalf("backdate %s: %v", job.ID, err)
		}
	}

	staleQueued := insert("CODEFORCES", "MANUAL")
	backdate(staleQueued, 2*time.Hour+30*time.Second)
	staleRunning := insert("ATCODER", "CRON")
	if advanced, err := jobs.MarkRunning(ctx, staleRunning.ID); err != nil || !advanced {
		t.Fatalf("MarkRunning = (%v, %v)", advanced, err)
	}
	backdate(staleRunning, 3*time.Hour)
	recentQueued := insert("NOWCODER", "MANUAL")
	backdate(recentQueued, 90*time.Minute)
	finished := insert("LUOGU", "MANUAL")
	if advanced, err := jobs.MarkRunning(ctx, finished.ID); err != nil || !advanced {
		t.Fatalf("MarkRunning finished = (%v, %v)", advanced, err)
	}
	if advanced, err := jobs.MarkSucceeded(ctx, finished.ID); err != nil || !advanced {
		t.Fatalf("MarkSucceeded = (%v, %v)", advanced, err)
	}
	backdate(finished, 3*time.Hour)

	expired, err := jobs.ExpireStale(ctx, 2*time.Hour)
	if err != nil {
		t.Fatalf("ExpireStale: %v", err)
	}
	if len(expired) != 2 {
		t.Fatalf("first sweep = %d jobs, want exactly 2 (QUEUED+RUNNING older than 2h)", len(expired))
	}
	byID := map[string]app.SyncJob{}
	for _, job := range expired {
		byID[job.ID] = job
	}
	if _, ok := byID[staleQueued.ID]; !ok {
		t.Fatalf("stale QUEUED job not expired")
	}
	if _, ok := byID[staleRunning.ID]; !ok {
		t.Fatalf("stale RUNNING job not expired")
	}

	// 终态字段：EXPIRED + finished_at + error_code；RUNNING 的 started_at 保留。
	for _, id := range []string{staleQueued.ID, staleRunning.ID} {
		var status string
		var errorCode *string
		var startedAt, finishedAt *time.Time
		if err := pool.QueryRow(ctx, `SELECT status, error_code, started_at, finished_at
			FROM oj.sync_jobs WHERE id = $1`, uuid.MustParse(id)).
			Scan(&status, &errorCode, &startedAt, &finishedAt); err != nil {
			t.Fatalf("read expired job %s: %v", id, err)
		}
		if status != "EXPIRED" {
			t.Fatalf("job %s status = %q, want EXPIRED", id, status)
		}
		if errorCode == nil || *errorCode != "SYNC_JOB_EXPIRED" {
			t.Fatalf("job %s error_code = %v, want SYNC_JOB_EXPIRED", id, errorCode)
		}
		if finishedAt == nil {
			t.Fatalf("job %s finished_at = nil, want the sweep timestamp", id)
		}
		if id == staleRunning.ID && startedAt == nil {
			t.Fatalf("RUNNING job started_at was cleared by the sweep")
		}
		if id == staleQueued.ID && startedAt != nil {
			t.Fatalf("QUEUED job started_at = %v, want nil", *startedAt)
		}
	}

	// 阈值边界：1.5h 的 QUEUED 与 SUCCEEDED 都不允许被改成 EXPIRED。
	for id, want := range map[string]string{recentQueued.ID: "QUEUED", finished.ID: "SUCCEEDED"} {
		var status string
		if err := pool.QueryRow(ctx, "SELECT status FROM oj.sync_jobs WHERE id = $1",
			uuid.MustParse(id)).Scan(&status); err != nil {
			t.Fatalf("read job %s: %v", id, err)
		}
		if status != want {
			t.Fatalf("job %s status = %q, want %q (2h threshold boundary)", id, status, want)
		}
	}

	// 幂等：第二次清理 0 行。
	if second, err := jobs.ExpireStale(ctx, 2*time.Hour); err != nil || len(second) != 0 {
		t.Fatalf("second sweep = (%d, %v), want (0, nil)", len(second), err)
	}

	// 活跃唯一键：过期后可以再建同 (user, platform, kind)，未过期的仍占用。
	if _, ok, err := jobs.Insert(ctx, app.SyncJob{ID: uuid.NewString(), UserID: userID,
		Platform: strPtr("CODEFORCES"), Kind: "MANUAL"}); err != nil || !ok {
		t.Fatalf("insert after expiry = (%v, %v), want created (active key released)", ok, err)
	}
	if _, ok, err := jobs.Insert(ctx, app.SyncJob{ID: uuid.NewString(), UserID: userID,
		Platform: strPtr("NOWCODER"), Kind: "MANUAL"}); err != nil || ok {
		t.Fatalf("insert while active = (%v, %v), want conflict (key still held)", ok, err)
	}

	// service 的默认阈值必须也是 2h：传 0 走 DefaultExpireThreshold。
	defaultSvc := app.NewSyncJobService(jobs, nil, nil, fixedClock{now: time.Now().UTC()}, &seqIDs{}, testLogger())
	overdue := insert("QOJ", "REBUILD")
	backdate(overdue, 2*time.Hour+5*time.Second)
	count, err := defaultSvc.ExpireStale(ctx, 0)
	if err != nil || count != 1 {
		t.Fatalf("default-threshold sweep = (%d, %v), want (1, nil)", count, err)
	}
	var overdueStatus string
	if err := pool.QueryRow(ctx, "SELECT status FROM oj.sync_jobs WHERE id = $1",
		uuid.MustParse(overdue.ID)).Scan(&overdueStatus); err != nil {
		t.Fatalf("read overdue job: %v", err)
	}
	if overdueStatus != "EXPIRED" {
		t.Fatalf("service default sweep left status %q, want EXPIRED", overdueStatus)
	}
}

func strPtr(value string) *string { return &value }
