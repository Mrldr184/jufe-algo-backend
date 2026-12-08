package repo

// 插件分页写入适配（08 §2.9-5）。与 ingest 的 :exec 写入不同，这里的查询用
// ON CONFLICT DO NOTHING + RETURNING 报告本次是否真正新增，供页回执统计
// accepted；只写 submissions / solved_problems 两张事实表，不触碰汇总表。
//
// 单独成文件是复杂度预算要求（附录 I §1：单文件 ≤400 行；repo.go 已接近上限）。

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"jufe-algo/internal/ojdata/app"
	"jufe-algo/internal/ojdata/internal/domain"
	ojdatarepo "jufe-algo/internal/ojdata/internal/repo/db"
)

// InsertSubmissionReturning inserts one real submission and reports whether this call
// created the row (a replayed page hits ON CONFLICT and reports false).
func (r *Repo) InsertSubmissionReturning(ctx context.Context, userID string, sub app.NewSubmission) (bool, error) {
	uid, err := uuid.Parse(userID)
	if err != nil {
		return false, domain.ErrSubmissionNotFound
	}
	id, err := uuid.NewV7()
	if err != nil {
		return false, fmt.Errorf("ojdata: generate submission id: %w", err)
	}
	_, err = r.queriesFor(ctx).InsertSubmissionReturning(ctx, ojdatarepo.InsertSubmissionReturningParams{
		ID: id, UserID: uid, Platform: sub.Platform,
		ExternalSubmitID: sub.ExternalSubmitID, ProblemKey: sub.ProblemKey,
		ProblemName: sub.ProblemName, Verdict: sub.Verdict,
		Language: sub.Language, SubmittedAt: sub.SubmittedAt.UTC(),
		ContestID: sub.ContestID,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("ojdata: insert submission: %w", err)
	}
	return true, nil
}

// InsertSolvedProblemReturning inserts one deduplicated AC and reports whether this
// call created the row (a replay reports false).
func (r *Repo) InsertSolvedProblemReturning(ctx context.Context, userID string, solved app.SolvedProblem) (bool, error) {
	uid, err := uuid.Parse(userID)
	if err != nil {
		return false, domain.ErrSubmissionNotFound
	}
	_, err = r.queriesFor(ctx).InsertSolvedProblemReturning(ctx, ojdatarepo.InsertSolvedProblemReturningParams{
		UserID: uid, Platform: solved.Platform, ProblemKey: solved.ProblemKey,
		ProblemName: solved.ProblemName, FirstAcAt: solved.FirstACAt.UTC(),
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("ojdata: insert solved problem: %w", err)
	}
	return true, nil
}
