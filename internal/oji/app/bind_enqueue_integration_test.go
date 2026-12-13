//go:build integration

package app_test

// W7-R59 真库验收：绑定服务端抓取平台时，Create 必须在**同一事务**里落一条
// oj.sync_jobs(kind=BIND) 并写回 River 作业号，同时把 sync_states.pending_full_sync
// 置为 true（首次全量）。这里用真 repo + 真事务，只把 River 客户端替换成一个记录
// 信封的桩：这样验证的是「业务行 + 入队同事务」的真实 SQL 与回滚边界，而不是 fake。

import (
	"context"
	"io"
	"log/slog"
	"testing"

	"github.com/google/uuid"

	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/oji/internal/domain"
	"jufe-algo/internal/oji/internal/repo"
	ojirepodb "jufe-algo/internal/oji/internal/repo/db"
)

// w3bRiverStub stands in for the River client: it records the envelope (so the test can
// assert kind=BIND) and returns a job id without touching the queue.
type w3bRiverStub struct {
	envelopes []app.SyncJobEnvelope
}

func (s *w3bRiverStub) InsertTx(_ context.Context, envelope app.SyncJobEnvelope) (int64, error) {
	s.envelopes = append(s.envelopes, envelope)
	return int64(len(s.envelopes)), nil
}

// TestCreateEnqueuesRealBindJobRow（W7-R59）钉住生产路径：
// Create(CODEFORCES) → oj.platform_accounts + oj.sync_states(pending=true) +
// oj.sync_jobs(kind=BIND, status=QUEUED, river_job_id 已写回)。
func TestCreateEnqueuesRealBindJobRow(t *testing.T) {
	env := w3bOpen(t)
	actor := w3bStudent(w3bUserA)
	jobs := repo.NewSyncJobRepo(env.pool)
	river := &w3bRiverStub{}
	pipeline := app.NewServerSync(app.ServerSyncDeps{
		Jobs: jobs, Enqueuer: river, Tx: env.database, Clock: env.clock, IDs: &w3bIDs{},
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	accounts := repo.NewAccountRepo(func(ctx context.Context) ojirepodb.DBTX {
		return env.database.Querier(ctx)
	})
	service := app.NewService(accounts, env.database, env.clock, &w3bIDs{}, env.purger, pipeline,
		nil, slog.New(slog.NewTextHandler(io.Discard, nil)))

	view, err := service.Create(env.ctx, actor, "CODEFORCES", "b6_bind_sync")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if !view.State.PendingFullSync {
		t.Fatal("首次绑定后 pending_full_sync = false，want true（首次全量）")
	}
	if len(river.envelopes) != 1 {
		t.Fatalf("River 入队信封 = %d 个，want 1", len(river.envelopes))
	}
	if envelope := river.envelopes[0]; envelope.Kind != domain.KindBind ||
		envelope.Platform == nil || *envelope.Platform != "CODEFORCES" {
		t.Fatalf("River 信封 = %+v，want kind=BIND platform=CODEFORCES", envelope)
	}

	var (
		kind, status, platform string
		riverJobID             int64
	)
	err = env.pool.QueryRow(env.ctx, `
		SELECT kind, status, platform, river_job_id
		FROM oj.sync_jobs WHERE user_id = $1`,
		uuid.MustParse(w3bUserA)).Scan(&kind, &status, &platform, &riverJobID)
	if err != nil {
		t.Fatalf("读取 oj.sync_jobs: %v", err)
	}
	if kind != domain.KindBind || status != domain.JobQueued || platform != "CODEFORCES" || riverJobID != 1 {
		t.Fatalf("oj.sync_jobs = kind:%s status:%s platform:%s river_job_id:%d, "+
			"want BIND/QUEUED/CODEFORCES/1", kind, status, platform, riverJobID)
	}
}
