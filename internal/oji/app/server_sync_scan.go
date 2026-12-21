package app

// 周期扫描与补投（W3c-08）。
//
//   · ScanDue：按到期窗口找账号 → 幂等建 CRON 作业（活跃唯一键）→ 同事务 InsertTx 入队；
//   · RescanQueued：真补投「QUEUED 且 river_job_id 缺失」的行（FOR UPDATE SKIP LOCKED，
//     并发补投也不会重复入队）。
//
// 两条路径都走「业务行 + River 同事务」（《数据从哪里来》）：入队失败则整笔回滚，业务表不留痕。

import (
	"context"
	"fmt"

	"jufe-algo/internal/oji/internal/domain"
)

// ScanDue enqueues one CRON job per account whose last success is older than
// SyncDueWindow. Concurrent scans are safe: the active partial unique index
// (user_id, COALESCE(platform,”), kind) lets only one insert win.
//
// 扫描来源只有 oj.platform_accounts（《用户与登录》: 教师不绑定 OJ，所以天然不会有教师
// 作业；OJI 也不做任何跨域读，ADR-019）。插件平台由 mode='PLUGIN' 过滤掉。
func (s *ServerSync) ScanDue(ctx context.Context) (int, error) {
	now := s.d.Clock.Now()
	dueBefore := now.Add(-SyncDueWindow)
	// The retry watermark is "now": ListDue only returns rows whose backoff already
	// elapsed, so a failing binding is not re-enqueued every hour.
	due, err := s.d.States.ListDue(ctx, dueBefore, now, SyncScanBatch)
	if err != nil {
		return 0, err
	}
	created := 0
	for _, account := range due {
		isNew, enqueueErr := s.enqueueJob(ctx, account.UserID, account.Platform, domain.KindCron)
		if enqueueErr != nil {
			return created, enqueueErr
		}
		if isNew {
			created++
		}
	}
	if created > 0 || len(due) > 0 {
		s.d.Logger.InfoContext(ctx, "oji: scheduled sync scan",
			"due", len(due), "created", created, "window", SyncDueWindow.String())
	}
	return created, nil
}

// RefreshSources probes every wired upstream source once per scan round (《数据从哪里来》).
//
// 与「有没有到期账号」无关：闸门失效的原因正是只有作业触发才探——一次成功但 0 条
// 的抓取会把账号从到期集合里挪走 6h，探测跟着退化成每 6h 一次，连续空计数到不了
// 阈值。周期扫描（每小时）固定推一轮，checked_at 才真的会刷新。
func (s *ServerSync) RefreshSources(ctx context.Context) error {
	if s.d.Sources == nil {
		return nil
	}
	report, err := s.d.Sources.Refresh(ctx)
	// 每轮都记：缺这一行 = 探测没跑，与「跑了但空/失败」区分开。
	s.d.Logger.InfoContext(ctx, "oji: upstream freshness round",
		"platforms", report.Platforms, "probed", report.Probed, "observed", report.Observed,
		"empty", report.Empty, "failed", report.Failed, "stale", report.Stale)
	if report.Platforms == 0 {
		// 注册表为空 = 闸门静默失效（接线漏了 / 探测全被跳过），不能只记一行 platforms=0。
		s.d.Logger.WarnContext(ctx, "oji: no upstream source is wired for probing")
	}
	// Refresh 已经带上平台级上下文（读/写哪一行失败）；这里不再包一层同义前缀。
	return err
}

// RescanQueued re-enqueues QUEUED jobs that lost their River job (compensation).
func (s *ServerSync) RescanQueued(ctx context.Context) (int, error) {
	if s.d.Enqueuer == nil {
		return 0, fmt.Errorf("oji: sync enqueuer is not configured")
	}
	requeued := 0
	requeuedJobs := make([]SyncJob, 0, SyncRescanBatch)
	err := s.d.Tx.WithTx(ctx, func(txCtx context.Context) error {
		jobs, claimErr := s.d.Queue.ClaimQueuedWithoutRiver(txCtx, SyncRescanBatch)
		if claimErr != nil {
			return claimErr
		}
		for _, job := range jobs {
			riverJobID, enqueueErr := s.d.Enqueuer.InsertTx(txCtx, SyncJobEnvelope{
				JobID: job.ID, UserID: job.UserID, Platform: job.Platform, Kind: job.Kind,
			})
			if enqueueErr != nil {
				return fmt.Errorf("oji: re-enqueue sync job %s: %w", job.ID, enqueueErr)
			}
			if setErr := s.d.Jobs.SetRiverJobID(txCtx, job.ID, riverJobID); setErr != nil {
				return setErr
			}
			requeued++
			requeuedJobs = append(requeuedJobs, job)
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	for _, job := range requeuedJobs {
		s.d.Logger.InfoContext(ctx, "oji: sync job re-enqueued", jobLogAttrs(job)...)
	}
	if requeued > 0 {
		s.d.Logger.InfoContext(ctx, "oji: re-enqueued queued sync jobs", "count", requeued)
	}
	return requeued, nil
}

// EnqueueBind enqueues the first full sync of a freshly bound server-scraped platform
// (W7-R59, 《用户与登录》). It deliberately reuses enqueueJob so the oj.sync_jobs row and the
// River job land in the caller's transaction (a bind must never leave a half-enrolled
// binding behind). (false, nil) means an active job already exists — the idempotent
// no-op path, not a failure.
func (s *ServerSync) EnqueueBind(ctx context.Context, userID, platform string) (bool, error) {
	return s.enqueueJob(ctx, userID, platform, domain.KindBind)
}

// enqueueJob inserts one job row and its River job in the same transaction.
// (false, nil) means an active job already exists — the idempotent no-op path.
func (s *ServerSync) enqueueJob(ctx context.Context, userID, platform, kind string) (bool, error) {
	if s.d.Enqueuer == nil {
		return false, fmt.Errorf("oji: sync enqueuer is not configured")
	}
	id, err := s.d.IDs.New()
	if err != nil {
		return false, fmt.Errorf("oji: mint sync job id: %w", err)
	}
	platformCode := platform
	created := false
	enqueuedID := ""
	err = s.d.Tx.WithTx(ctx, func(txCtx context.Context) error {
		job, inserted, insertErr := s.d.Jobs.Insert(txCtx, SyncJob{
			ID: id.String(), UserID: userID, Platform: &platformCode, Kind: kind,
		})
		if insertErr != nil {
			return insertErr
		}
		if !inserted {
			return nil
		}
		enqueuedID = job.ID
		riverJobID, enqueueErr := s.d.Enqueuer.InsertTx(txCtx, SyncJobEnvelope{
			JobID: job.ID, UserID: job.UserID, Platform: job.Platform, Kind: job.Kind,
		})
		if enqueueErr != nil {
			// Returning the error rolls the business row back (入队失败则业务表不留痕).
			return fmt.Errorf("oji: enqueue sync job: %w", enqueueErr)
		}
		created = true
		return s.d.Jobs.SetRiverJobID(txCtx, job.ID, riverJobID)
	})
	if err != nil {
		return false, err
	}
	if created {
		s.d.Logger.InfoContext(ctx, "oji: sync job enqueued", "job_id", enqueuedID,
			"user_id", userID, "platform", platformCode, "kind", kind)
	}
	return created, nil
}
