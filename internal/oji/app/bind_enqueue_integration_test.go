//go:build integration

package app_test

// 真库验收：绑定服务端抓取平台时，Create 在同一事务里落 oj.sync_jobs(kind=BIND)
// 并写回 River 作业号，同时 pending_full_sync=true。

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

type w3bRiverStub struct {
	envelopes []app.SyncJobEnvelope
}

func (s *w3bRiverStub) InsertTx(_ context.Context, envelope app.SyncJobEnvelope) (int64, error) {
	s.envelopes = append(s.envelopes, envelope)
	return int64(len(s.envelopes)), nil
}

func TestCreateEnqueuesRealBindJobRow(t *testing.T) {
	env := w3bOpen(t)
	actor := w3bStudent(w3bUserA)
	river, logger := &w3bRiverStub{}, slog.New(slog.NewTextHandler(io.Discard, nil))
	pipeline := app.NewServerSync(app.ServerSyncDeps{
		Jobs: repo.NewSyncJobRepo(env.pool), Enqueuer: river, Tx: env.database,
		Clock: env.clock, IDs: &w3bIDs{}, Logger: logger,
	})
	accounts := repo.NewAccountRepo(func(ctx context.Context) ojirepodb.DBTX {
		return env.database.Querier(ctx)
	})
	service := app.NewService(accounts, env.database, env.clock, &w3bIDs{}, env.purger, pipeline, nil, logger)
	view, err := service.Create(env.ctx, actor, "CODEFORCES", "b6_bind_sync")
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if !view.State.PendingFullSync || len(river.envelopes) != 1 {
		t.Fatalf("pending=%v envelopes=%d, want true/1", view.State.PendingFullSync, len(river.envelopes))
	}
	if envelope := river.envelopes[0]; envelope.Kind != domain.KindBind ||
		envelope.Platform == nil || *envelope.Platform != "CODEFORCES" {
		t.Fatalf("River 信封 = %+v, want BIND/CODEFORCES", envelope)
	}
	var kind, status, platform string
	var riverJobID int64
	if err := env.pool.QueryRow(env.ctx, `SELECT kind, status, platform, river_job_id
		FROM oj.sync_jobs WHERE user_id = $1`, uuid.MustParse(w3bUserA)).
		Scan(&kind, &status, &platform, &riverJobID); err != nil {
		t.Fatalf("读取 oj.sync_jobs: %v", err)
	}
	if kind != domain.KindBind || status != domain.JobQueued || platform != "CODEFORCES" || riverJobID != 1 {
		t.Fatalf("oj.sync_jobs = %s/%s/%s/%d, want BIND/QUEUED/CODEFORCES/1", kind, status, platform, riverJobID)
	}
}
