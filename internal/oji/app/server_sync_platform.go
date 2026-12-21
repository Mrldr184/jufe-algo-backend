package app

// 单平台抓取与提交（W3c-08 / 《数据从哪里来》）。拆出来是为了让 server_sync.go 保持
// 「作业级编排」，这里只管一个平台的抓取、校验、ingest 与状态写回。

import (
	"context"
	"errors"
	"fmt"
	"time"

	ojdataapp "jufe-algo/internal/ojdata/app"
	"jufe-algo/internal/oji/internal/domain"
	"jufe-algo/internal/oji/internal/fetch"
)

// runOne fetches and commits one platform. Business failures come back as results
// (never as errors) so one bad platform cannot hide the others in a merged job.
func (s *ServerSync) runOne(ctx context.Context, job SyncJob, platform string) (syncResult, error) {
	account, err := s.d.States.GetAccount(ctx, job.UserID, platform)
	if errors.Is(err, ErrAccountNotFound) {
		return s.recordFailure(ctx, job, platform, nil, CodeAccountUnbound, "绑定已不存在，已保留旧数据。")
	}
	if err != nil {
		return syncResult{}, err
	}
	state, err := s.d.States.GetState(ctx, job.UserID, platform)
	if errors.Is(err, ErrAccountNotFound) {
		return s.recordFailure(ctx, job, platform, nil, CodeAccountUnbound, "同步状态已不存在，已保留旧数据。")
	}
	if err != nil {
		return syncResult{}, err
	}
	if state.Mode != domain.SyncModeServer {
		// 洛谷/QOJ 只有插件同步（《用户与登录》）：服务端作业对该平台永远不成立。
		return s.recordFailure(ctx, job, platform, &state, CodeSyncModePlugin, "该平台只支持插件同步，服务端不抓取。")
	}
	fetcher, ok := s.d.Fetchers.Lookup(platform)
	if !ok {
		// NowCoder/LeetCode 的 fetcher 还在途：留注册点，不复制实现（W3c-06/07）。
		return s.recordFailure(ctx, job, platform, &state, CodeFetcherUnavailable, "该平台的服务端抓取器尚未接入。")
	}
	// 上游停更时本轮直接记失败：抓 0 条再写 last_success_at 就是这次事故的根因。
	blockedResult, blocked, err := s.sourceStale(ctx, job, platform, &state)
	if err != nil {
		return syncResult{}, err
	}
	if blocked {
		return blockedResult, nil
	}
	if err := s.d.States.MarkRunning(ctx, job.UserID, platform, s.d.Clock.Now()); err != nil {
		return syncResult{}, err
	}
	batch, err := fetcher.Fetch(ctx, fetch.Request{
		Username:      account.Username,
		NeedAll:       domain.NeedsFullFetch(job.Kind, state.PendingFullSync),
		SinceSubmitID: state.Checkpoint,
	})
	if err != nil {
		code, message := classifyFetchError(err)
		return s.recordFailure(ctx, job, platform, &state, code, message)
	}
	// 单平台作业在提交事务里直接推进 job（《数据从哪里来》）；platform=NULL 的合并作业
	// 要等所有平台都跑完才能定终态，由 finish 统一 CAS（见 finish 的注释）。
	return s.commit(ctx, job, account, state, batch, job.Platform != nil)
}

// sourceStale checks upstream freshness before fetching one platform.
//
// 返回 (结果, 是否短路, 基础设施错误)：短路时结果已经是本平台的失败结果，调用方直接
// 用它当本轮结论；探测失败只记 WARN 并继续抓取（unknown 不等于 stale，不能因为探不懂
// 就把同步停掉）。状态落库失败属于基础设施故障，交给上层/River 重试。
func (s *ServerSync) sourceStale(ctx context.Context, job SyncJob, platform string, state *SyncState) (syncResult, bool, error) {
	if s.d.Sources == nil {
		return syncResult{}, false, nil
	}
	reading, err := s.d.Sources.Check(ctx, platform)
	if err != nil {
		s.d.Logger.WarnContext(ctx, "oji: source health check failed; continuing", "job_id", job.ID,
			"platform", platform, "user_id", job.UserID, "kind", job.Kind, "error", err)
		return syncResult{}, false, nil
	}
	if !reading.Stale() {
		return syncResult{}, false, nil
	}
	result, recordErr := s.recordFailure(ctx, job, platform, state, CodeSourceStale, sourceStaleMessage)
	if recordErr != nil {
		return syncResult{}, false, recordErr
	}
	return result, true, nil
}

// recordFailure writes the sanitized platform failure and keeps every existing row.
//
// state is the sync summary read before this platform ran (nil = the row was already
// gone). It drives the two scheduling side effects (《数据从哪里来》):
//
//	· next_retry_at = now + domain.RetryDelay(consecutive_failure+1): the hourly scan
//	  must not rebuild a CRON job every hour for a binding that keeps failing;
//	· needs_rebind: a permanent failure (the bound handle does not exist or is invalid
//	  on that platform) stops the scheduled scan until the user rebinds, because
//	  retrying the same handle can never succeed.
func (s *ServerSync) recordFailure(ctx context.Context, job SyncJob, platform string,
	state *SyncState, code, message string) (syncResult, error) {
	now := s.d.Clock.Now()
	permanent := permanentFetchCode(code)
	retryAt := nextRetry(now, state, permanent)
	err := s.d.Tx.WithTx(ctx, func(txCtx context.Context) error {
		return s.d.States.MarkFailed(txCtx, job.UserID, platform, message,
			retryAt, permanent, now)
	})
	if err != nil && !errors.Is(err, ErrSyncStateMissing) {
		return syncResult{}, err
	}
	attrs := []any{"job_id", job.ID, "platform", platform, "error_code", code, "permanent", permanent,
		"user_id", job.UserID, "kind", job.Kind, "fetched", 0}
	if retryAt != nil {
		attrs = append(attrs, "next_retry_at", logInstant(retryAt))
	}
	s.d.Logger.WarnContext(ctx, "oji: platform sync failed", attrs...)
	return syncResult{code: code, message: message, permanent: permanent, nextRetryAt: retryAt}, nil
}

// nextRetry computes the next scheduled retry instant for one failed binding. A
// permanent failure arms none; a binding whose counters were not read (state nil, e.g.
// the row already disappeared) keeps no backoff either so the scan still sees it.
func nextRetry(now time.Time, state *SyncState, permanent bool) *time.Time {
	if state == nil || permanent {
		return nil
	}
	next := now.Add(domain.RetryDelay(state.ConsecutiveFail + 1))
	return &next
}

// commit persists one successful fetch. The checkpoint is computed before the
// transaction from the checkpoint base read before the fetch: a rebind during the
// fetch bumps binding_version and aborts, so the base is still the right one.
//
// Every fetched row is persisted so judging submissions appear immediately. The
// checkpoint still only covers rows with a final verdict (《数据从哪里来》): a row the
// platform is still judging caps the advance, so the next incremental round returns
// it again and ingest corrects its UNKNOWN verdict once the platform decides.
// fetched counts every row this round persisted.
func (s *ServerSync) commit(ctx context.Context, job SyncJob, account Account,
	state SyncState, batch fetch.Batch, advanceJob bool) (syncResult, error) {
	settled, pending := splitPending(batch.Submissions)
	checkpoint := domain.CheckpointAfter(account.Platform, state.Checkpoint,
		checkpointInputs(settled), checkpointInputs(pending))
	fetched := len(batch.Submissions)
	now := s.d.Clock.Now()
	err := s.d.Tx.WithTx(ctx, func(txCtx context.Context) error {
		return s.commitInTx(txCtx, job, account, batch, checkpoint, fetched, now, advanceJob)
	})
	switch {
	case errors.Is(err, ErrBindingChangedDuringFetch):
		return s.recordFailure(ctx, job, account.Platform, &state, CodeBindingChanged, "抓取期间绑定已变更，已中止并保留断点。")
	case errors.Is(err, ErrSyncStateMissing):
		return s.recordFailure(ctx, job, account.Platform, &state, CodeAccountUnbound, "抓取期间绑定已解绑，已丢弃本轮数据。")
	case errors.Is(err, ErrSyncJobStateConflict):
		return s.recordFailure(ctx, job, account.Platform, &state, CodeJobStateChanged, "作业状态已变化，本轮结果作废。")
	case err != nil:
		return syncResult{}, err
	}
	s.d.Logger.InfoContext(ctx, "oji: platform synced", "job_id", job.ID,
		"platform", account.Platform, "user_id", job.UserID, "kind", job.Kind,
		"fetched", fetched, "pending", len(pending),
		"checkpoint", checkpoint)
	return syncResult{ok: true, fetched: fetched, checkpoint: checkpoint}, nil
}

// splitPending separates the rows with a final verdict (they may advance the
// checkpoint) from the rows the platform is still judging. Both are persisted —
// a judging submission must be visible immediately — but the pending ones cap the
// checkpoint advance and are corrected by a later fetch (《数据从哪里来》).
func splitPending(submissions []fetch.Submission) (settled, pending []fetch.Submission) {
	for _, submission := range submissions {
		if ojdataapp.PendingVerdict(submission.Verdict) {
			pending = append(pending, submission)
			continue
		}
		settled = append(settled, submission)
	}
	return settled, pending
}

// commitInTx is the single unit of work required by 《数据从哪里来》:
// binding_version guard → job CAS → OJD ingest → sync_states write.
func (s *ServerSync) commitInTx(ctx context.Context, job SyncJob, account Account,
	batch fetch.Batch, checkpoint string, fetched int, now time.Time, advanceJob bool) error {
	fresh, err := s.d.States.GetAccountForUpdate(ctx, job.UserID, account.Platform)
	if err != nil {
		return err
	}
	if fresh.BindingVersion != account.BindingVersion {
		return ErrBindingChangedDuringFetch
	}
	if advanceJob {
		advanced, err := s.d.Jobs.MarkSucceeded(ctx, job.ID)
		if err != nil {
			return fmt.Errorf("oji: advance sync job: %w", err)
		}
		if !advanced {
			return ErrSyncJobStateConflict
		}
	}
	if _, err := s.d.Ingest.Ingest(ctx, toIngestInput(job.UserID, account.Platform, batch)); err != nil {
		return fmt.Errorf("oji: ingest fetched batch: %w", err)
	}
	return s.d.States.MarkSucceeded(ctx, job.UserID, account.Platform, checkpoint, fetched, now)
}

// checkpointInputs maps a fetched batch onto the checkpoint rule's input.
func checkpointInputs(submissions []fetch.Submission) []domain.CheckpointSubmission {
	out := make([]domain.CheckpointSubmission, 0, len(submissions))
	for _, submission := range submissions {
		out = append(out, domain.CheckpointSubmission{
			ExternalSubmitID: submission.ExternalSubmitID,
			SubmittedAt:      submission.SubmittedAt,
		})
	}
	return out
}

// toIngestInput maps one fetched batch onto OJD's ingest contract (Batch → IngestInput).
// The platform code comes from the job row (the authority), never from the fetcher.
func toIngestInput(userID, platform string, batch fetch.Batch) ojdataapp.IngestInput {
	input := ojdataapp.IngestInput{UserID: userID, Platform: platform, FullHistory: batch.FullHistory}
	for _, submission := range batch.Submissions {
		input.Submissions = append(input.Submissions, ojdataapp.NewSubmission{
			Platform:         platform,
			ExternalSubmitID: submission.ExternalSubmitID,
			ProblemKey:       submission.ProblemKey,
			ProblemName:      submission.ProblemName,
			Verdict:          submission.Verdict,
			Language:         submission.Language,
			SubmittedAt:      submission.SubmittedAt,
			ContestID:        submission.ContestID,
		})
	}
	if batch.Aggregate != nil {
		input.Aggregate = &ojdataapp.AggregateStat{
			Platform:         platform,
			TotalAC:          batch.Aggregate.TotalAC,
			TotalSubmits:     batch.Aggregate.TotalSubmits,
			ACSubmits:        batch.Aggregate.ACSubmits,
			RecentLogsSource: batch.Aggregate.RecentLogsSource,
		}
	}
	return input
}
