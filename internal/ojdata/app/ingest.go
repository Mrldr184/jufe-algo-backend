package app

import (
	"context"
	"fmt"
	"strings"

	"jufe-algo/internal/ojdata/internal/domain"
	"jufe-algo/internal/ojkit"
	"jufe-algo/internal/platform/clock"
	"jufe-algo/internal/platform/ids"
	"jufe-algo/internal/platform/tx"
)

// Ingest use case: the only write path into ojdata (《班级与名单》, 《数据长什么样》).
//
// Facts only: a full-history platform writes ojdata.submissions; an aggregate-only
// platform (LeetCode, no submission history) writes ojdata.platform_snapshots.
// Nothing derived is stored here — 已解决题数 / AC 次数 / 提交次数 are computed by
// the views v_platform_totals / v_solved_problems (《统计怎么算》).
//
// Idempotency contract: the same batch applied twice produces exactly the same
// facts. A submission row is first-write-wins once judged; the one exception is a
// row stored as UNKNOWN while the platform was still judging — the next fetch of the
// same (user, platform, external_submit_id) corrects its verdict to the final result
// (《数据从哪里来》). A final verdict is never overwritten. A snapshot is keyed by
// (user, platform, observed_at), so a replay inside the same instant merges per
// column with GREATEST (a larger same-instant observation is never swallowed),
// and a later replay appends a row while the view takes max — totals never
// shrink or double.
//
// Zero-fake-row contract: LeetCode has no submission history; its batch never
// writes submissions rows.

// IngestService writes one fetched batch per user/platform.
type IngestService struct {
	repo  IngestRepo
	tx    tx.Runner
	clock clock.Clock
	ids   ids.Source
}

// NewIngestService builds the ingest use case.
func NewIngestService(repo IngestRepo, tx tx.Runner, clock clock.Clock, ids ids.Source) *IngestService {
	return &IngestService{repo: repo, tx: tx, clock: clock, ids: ids}
}

// Ingest applies one batch inside a single transaction.
func (s *IngestService) Ingest(ctx context.Context, input IngestInput) (IngestResult, error) {
	normalized, err := s.normalize(input)
	if err != nil {
		return IngestResult{}, err
	}
	result := IngestResult{Aggregate: !normalized.FullHistory}
	err = s.tx.WithTx(ctx, func(txCtx context.Context) error {
		return s.write(txCtx, normalized, &result)
	})
	if err != nil {
		return IngestResult{}, err
	}
	return result, nil
}

// normalize validates and canonicalizes the batch before any DB write.
func (s *IngestService) normalize(input IngestInput) (IngestInput, error) {
	if strings.TrimSpace(input.UserID) == "" {
		return IngestInput{}, fmt.Errorf("ingest: user id is empty")
	}
	platform, ok := ojkit.PlatformOf(input.Platform)
	if !ok {
		return IngestInput{}, fmt.Errorf("ingest: unknown platform %q", input.Platform)
	}
	code := domain.DBPlatform(platform)
	out := IngestInput{UserID: input.UserID, Platform: code,
		FullHistory: input.FullHistory && !domain.IsAggregateOnly(platform)}
	if input.Aggregate != nil {
		aggregate := *input.Aggregate
		aggregate.Platform = code
		aggregate.ObservedAt = s.clock.Now().UTC()
		out.Aggregate = &aggregate
	}
	if out.FullHistory {
		for _, sub := range input.Submissions {
			normalized, err := normalizeSubmission(platform, sub)
			if err != nil {
				return IngestInput{}, err
			}
			out.Submissions = append(out.Submissions, normalized)
		}
	}
	return out, nil
}

// normalizeSubmission canonicalizes the platform key and verdict.
func normalizeSubmission(platform ojkit.Platform, sub NewSubmission) (NewSubmission, error) {
	key, ok := ojkit.CanonicalKey(platform, sub.ProblemKey)
	if !ok {
		return NewSubmission{}, fmt.Errorf("ingest: invalid problem key %q for %s", sub.ProblemKey, platform)
	}
	sub.ProblemKey = key
	sub.Platform = domain.DBPlatform(platform)
	sub.Verdict = domain.NormalizeVerdict(sub.Verdict)
	if strings.TrimSpace(sub.ExternalSubmitID) == "" {
		return NewSubmission{}, fmt.Errorf("ingest: external submit id is empty")
	}
	return sub, nil
}

// write performs the transactional fact writes (submissions / snapshot).
func (s *IngestService) write(ctx context.Context, input IngestInput, result *IngestResult) error {
	for _, sub := range input.Submissions {
		if err := s.repo.InsertSubmission(ctx, input.UserID, sub); err != nil {
			return err
		}
		result.Submissions++
	}
	if input.Aggregate != nil {
		if err := s.repo.InsertPlatformSnapshot(ctx, input.UserID, *input.Aggregate); err != nil {
			return err
		}
	}
	return nil
}

// 判题状态口径的对外出口（《数据从哪里来》）。
//
// verdict 归一化归 OJD，抓取管线（OJI）只能通过 app 层问：它要判断「这一行能不能
// 让增量 checkpoint 越过」，而 ojdata 的 internal 不可 import。

// PendingVerdict reports a raw judge status the platform has not finished judging yet.
//
// 这类行照常入库（用户立刻能看到），但 checkpoint 不许越过它：下一轮增量抓取要再拿到
// 这一行，等平台给出终态后由 ingest 的条件 upsert 把 UNKNOWN 改正成真实 verdict。
func PendingVerdict(raw string) bool { return domain.PendingStatus(raw) }
