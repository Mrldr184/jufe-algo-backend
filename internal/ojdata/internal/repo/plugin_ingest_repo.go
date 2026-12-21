package repo

// 插件分页写入适配（《数据从哪里来》）。与 ingest 的 :exec 写入不同，这里的查询用
// ON CONFLICT DO NOTHING + RETURNING 报告本次是否真正新增，供页回执统计
// accepted；只写 submissions 一张事实表，不触碰任何汇总。
//
// 单独成文件是复杂度预算要求（《测试怎么做》：单文件 ≤400 行；repo.go 已接近上限）。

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

// CorrectPluginSubmission fixes an existing UNKNOWN submission to a terminal verdict
// and fills blank problem_name/language. The SQL guards verdict = 'UNKNOWN' and the
// incoming terminal value, so terminal rows are never overwritten and replays no-op.
func (r *Repo) CorrectPluginSubmission(ctx context.Context, userID string, sub app.NewSubmission) error {
	uid, err := uuid.Parse(userID)
	if err != nil {
		return domain.ErrSubmissionNotFound
	}
	err = r.queriesFor(ctx).CorrectPluginSubmission(ctx, ojdatarepo.CorrectPluginSubmissionParams{
		Verdict: sub.Verdict, ProblemName: sub.ProblemName, Language: sub.Language,
		UserID: uid, Platform: sub.Platform, ExternalSubmitID: sub.ExternalSubmitID,
	})
	if err != nil {
		return fmt.Errorf("ojdata: correct plugin submission: %w", err)
	}
	return nil
}

// UpdatePluginSubmissionLanguage corrects only the language of an existing submission
// (plugin page resync inside the bounded backfill window). The SQL skips rows whose
// language already matches, so repeated syncs are no-ops.
func (r *Repo) UpdatePluginSubmissionLanguage(ctx context.Context, userID, platform, externalSubmitID, language string) error {
	uid, err := uuid.Parse(userID)
	if err != nil {
		return domain.ErrSubmissionNotFound
	}
	err = r.queriesFor(ctx).UpdatePluginSubmissionLanguage(ctx, ojdatarepo.UpdatePluginSubmissionLanguageParams{
		Language: language, UserID: uid, Platform: platform, ExternalSubmitID: externalSubmitID,
	})
	if err != nil {
		return fmt.Errorf("ojdata: update plugin submission language: %w", err)
	}
	return nil
}
