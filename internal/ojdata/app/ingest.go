package app

// Ingest use case: the only write path into ojdata (08 §2.5, 07 §3.6).
//
// Idempotency contract: the same batch applied twice produces exactly the same
// rows and aggregates as applying it once. It is achieved structurally, not by
// "not returning an error": submissions/solved use ON CONFLICT DO NOTHING, and
// platform_stats is recomputed from the stored rows (absolute values), while
// aggregate-only platforms use GREATEST so a replay can never shrink totals.
//
// Zero-fake-row contract: LeetCode has no submission history; its batch never
// writes submissions or solved rows, only the aggregate/daily tables.

import (
	"context"
	"fmt"
	"strings"

	"jufe-algo/internal/ojdata/internal/domain"
	"jufe-algo/internal/ojkit"
)

// IngestService writes one fetched batch per user/platform.
type IngestService struct {
	repo  IngestRepo
	tx    TxRunner
	clock Clock
	ids   IDGenerator
}

// NewIngestService builds the ingest use case.
func NewIngestService(repo IngestRepo, tx TxRunner, clock Clock, ids IDGenerator) *IngestService {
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
	for _, daily := range input.Daily {
		out.Daily = append(out.Daily, DailyStat{Platform: code, Date: daily.Date, Submits: daily.Submits})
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

// write performs the transactional writes (submissions/solved/stats/daily).
func (s *IngestService) write(ctx context.Context, input IngestInput, result *IngestResult) error {
	if input.FullHistory {
		if err := s.writeHistory(ctx, input, result); err != nil {
			return err
		}
	}
	if input.Aggregate != nil {
		if err := s.repo.UpsertAggregateStats(ctx, input.UserID, *input.Aggregate); err != nil {
			return err
		}
	}
	for _, daily := range input.Daily {
		if err := s.repo.UpsertDailyStat(ctx, input.UserID, daily); err != nil {
			return err
		}
	}
	return nil
}

// writeHistory upserts submissions/solved and recomputes absolute stats.
func (s *IngestService) writeHistory(ctx context.Context, input IngestInput, result *IngestResult) error {
	for _, sub := range input.Submissions {
		if err := s.repo.InsertSubmission(ctx, input.UserID, sub); err != nil {
			return err
		}
		result.Submissions++
		if domain.IsAC(sub.Verdict) {
			if err := s.repo.InsertSolvedProblem(ctx, input.UserID, SolvedProblem{
				Platform: input.Platform, ProblemKey: sub.ProblemKey,
				ProblemName: sub.ProblemName, FirstACAt: sub.SubmittedAt,
			}); err != nil {
				return err
			}
			result.Solved++
		}
	}
	return s.repo.RecomputeHistoryStats(ctx, input.UserID, input.Platform)
}
