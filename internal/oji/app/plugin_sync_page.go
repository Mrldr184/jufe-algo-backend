package app

// 插件同步分页用例（W3d 切片 B；08 §2.9）。
//
// 顺序：鉴权 -> digest 复核 -> 事务内（校验/分类 -> ingest -> 回执 -> session 进度 -> run 进度）。
// 跨域写入只走 PageIngest 端口；重复页不 ingest、不计数。

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"jufe-algo/internal/oji/internal/domain"
)

// SubmitPage handles one page. Duplicate pages return accepted=0 and do not advance.
func (s *PluginSyncService) SubmitPage(ctx context.Context, in SubmitPluginSyncPageInput) (PluginSyncPageResult, error) {
	if _, err := s.authorizeSession(ctx, in.Token, in.SessionID, true); err != nil {
		return PluginSyncPageResult{}, err
	}
	if err := validateSubmitPluginSyncPage(in); err != nil {
		return PluginSyncPageResult{}, err
	}
	digest := pluginSyncPageDigest(in.Records)
	if !strings.EqualFold(strings.TrimSpace(in.Digest), digest) {
		return PluginSyncPageResult{}, ErrPluginSyncDigestMismatch
	}
	var result PluginSyncPageResult
	err := s.tx.WithTx(ctx, func(txCtx context.Context) error {
		return s.submitPageInTx(txCtx, in, digest, &result)
	})
	if err != nil {
		return PluginSyncPageResult{}, err
	}
	return result, nil
}

func (s *PluginSyncService) submitPageInTx(ctx context.Context, in SubmitPluginSyncPageInput,
	digest string, out *PluginSyncPageResult) error {
	session, err := s.reloadActiveSession(ctx, in.SessionID)
	if err != nil {
		return err
	}
	state, hasReceipt, receiptDigest, err := s.pageState(ctx, session, in.Page)
	if err != nil {
		return err
	}
	decision, err := domain.CheckPluginSyncPage(state, domain.PluginSyncPageInput{
		Page: in.Page, RecordsCount: len(in.Records), Digest: digest, HasNext: in.HasNext,
		HasReceipt: hasReceipt, ReceiptDigest: receiptDigest,
	})
	if err != nil {
		return mapPluginSyncPageError(err)
	}
	switch {
	case decision.Terminated:
		return s.terminateSyncPage(ctx, session, decision)
	case decision.Duplicate:
		*out = duplicatedPluginSyncPage(session, in.Page)
		return nil
	default:
		return s.ingestSyncPage(ctx, session, in, digest, decision, out)
	}
}

func (s *PluginSyncService) reloadActiveSession(ctx context.Context, id string) (PluginSyncSession, error) {
	session, err := s.store.GetSessionByID(ctx, id)
	if err != nil {
		return PluginSyncSession{}, err
	}
	if session.Status != domain.PluginSyncSessionActive || !session.ExpiresAt.After(s.clock.Now()) {
		return PluginSyncSession{}, ErrPluginSyncSessionInvalid
	}
	return session, nil
}

func (s *PluginSyncService) pageState(ctx context.Context, session PluginSyncSession, page int) (domain.PluginSyncPageState, bool, string, error) {
	restart, err := s.store.MaxPageRestart(ctx, session.ID)
	if err != nil {
		return domain.PluginSyncPageState{}, false, "", err
	}
	counts, err := s.store.CountPagesAndRecords(ctx, session.ID)
	if err != nil {
		return domain.PluginSyncPageState{}, false, "", err
	}
	limits := domain.LimitsFor(session.Platform)
	if session.PerPage > 0 && session.PerPage < limits.PerPage {
		limits.PerPage = session.PerPage
	}
	state := domain.PluginSyncPageState{
		ExpectedPage: session.ExpectedPage, MaxRestart: restart,
		PagesReceived: counts.Pages, RecordsReceived: counts.Records,
		RemoteCount: session.RemoteCount, Limits: limits,
	}
	receipt, err := s.store.GetPageReceipt(ctx, session.ID, restart, page)
	if errors.Is(err, ErrPluginSyncPageReceiptNotFound) {
		return state, false, "", nil
	}
	if err != nil {
		return domain.PluginSyncPageState{}, false, "", err
	}
	return state, true, receipt.Digest, nil
}

func (s *PluginSyncService) ingestSyncPage(ctx context.Context, session PluginSyncSession,
	in SubmitPluginSyncPageInput, digest string, decision domain.PluginSyncPageOutcome, out *PluginSyncPageResult) error {
	ingested, err := s.ingest.IngestPluginPage(ctx, PluginSyncPageIngestInput{
		UserID: session.UserID, Platform: session.Platform, Records: in.Records,
	})
	if err != nil {
		return fmt.Errorf("oji: ingest plugin sync page: %w", err)
	}
	inserted, err := s.store.InsertPageReceipt(ctx, PluginSyncPageReceipt{
		RunID: session.ID, Restart: decision.RestartIndex, Page: in.Page,
		Digest: digest, RecordsCount: len(in.Records),
	})
	if err != nil {
		return err
	}
	if !inserted {
		latest, err := s.store.GetSessionByID(ctx, session.ID)
		if err != nil {
			return err
		}
		*out = duplicatedPluginSyncPage(latest, in.Page)
		return nil
	}
	checkpoint := session.Checkpoint
	if in.Checkpoint != nil {
		checkpoint = *in.Checkpoint
	}
	status := domain.PluginSyncSessionActive
	if decision.Completed {
		status = domain.PluginSyncSessionDone
	}
	if _, ok, err := s.store.UpdateSessionProgress(ctx, PluginSyncSessionProgress{
		ID: session.ID, ExpectedPage: decision.NextExpectedPage, Checkpoint: checkpoint, Status: status,
	}); err != nil {
		return err
	} else if !ok {
		return ErrPluginSyncStateConflict
	}
	counts, err := s.store.CountPagesAndRecords(ctx, session.ID)
	if err != nil {
		return err
	}
	if err := s.updateRunAfterPage(ctx, session, counts, decision); err != nil {
		return err
	}
	*out = PluginSyncPageResult{
		Page: in.Page, Accepted: ingested.Accepted, Completed: decision.Completed,
		NextExpectedPage: decision.NextExpectedPage, Checkpoint: optionalString(checkpoint),
	}
	return nil
}

func (s *PluginSyncService) updateRunAfterPage(ctx context.Context, session PluginSyncSession,
	counts PluginSyncCounts, decision domain.PluginSyncPageOutcome) error {
	if decision.Completed {
		reason := decision.CompletionReason
		_, ok, err := s.store.FinishRun(ctx, PluginSyncRunFinish{
			ID: session.ID, Status: domain.PluginSyncRunSucceeded,
			RemoteCount: session.RemoteCount, FetchedCount: counts.Records, CompletionReason: &reason,
		})
		if err != nil {
			return err
		}
		if !ok {
			return ErrPluginSyncStateConflict
		}
		return nil
	}
	_, ok, err := s.store.UpdateRunProgress(ctx, PluginSyncRunProgress{
		ID: session.ID, FetchedCount: counts.Records, RemoteCount: session.RemoteCount,
	})
	if err != nil {
		return err
	}
	if !ok {
		return ErrPluginSyncStateConflict
	}
	return nil
}

func (s *PluginSyncService) terminateSyncPage(ctx context.Context, session PluginSyncSession,
	decision domain.PluginSyncPageOutcome) error {
	if _, _, err := s.store.FinishSession(ctx, session.ID, domain.PluginSyncSessionTerminated); err != nil {
		return err
	}
	counts, err := s.store.CountPagesAndRecords(ctx, session.ID)
	if err != nil {
		return err
	}
	reason := decision.TerminationReason
	if _, _, err := s.store.FinishRun(ctx, PluginSyncRunFinish{
		ID: session.ID, Status: domain.PluginSyncRunTerminated,
		RemoteCount: session.RemoteCount, FetchedCount: counts.Records, CompletionReason: &reason,
	}); err != nil {
		return err
	}
	if decision.TerminationReason == domain.PluginSyncTerminationRestartExceeded {
		return ErrPluginSyncRestartExceeded
	}
	return ErrPluginSyncLimitExceeded
}

func duplicatedPluginSyncPage(session PluginSyncSession, page int) PluginSyncPageResult {
	return PluginSyncPageResult{
		Page: page, Duplicated: true, Completed: session.Status == domain.PluginSyncSessionDone,
		NextExpectedPage: session.ExpectedPage, Checkpoint: optionalString(session.Checkpoint),
	}
}

func validateSubmitPluginSyncPage(in SubmitPluginSyncPageInput) error {
	if strings.TrimSpace(in.Digest) == "" {
		return ErrPluginSyncPageInvalid
	}
	for _, record := range in.Records {
		if err := domain.ValidatePluginSyncRecord(domain.PluginSyncRecordDigest{
			ExternalSubmitID: record.ExternalSubmitID, ProblemKey: record.ProblemKey,
			Verdict: record.Verdict, SubmittedAt: record.SubmittedAt,
		}); err != nil {
			return ErrPluginSyncPageInvalid
		}
	}
	return nil
}

func pluginSyncPageDigest(records []PluginSyncRecord) string {
	digests := make([]domain.PluginSyncRecordDigest, 0, len(records))
	for _, record := range records {
		digests = append(digests, domain.PluginSyncRecordDigest{
			ExternalSubmitID: record.ExternalSubmitID, ProblemKey: record.ProblemKey,
			Verdict: record.Verdict, SubmittedAt: record.SubmittedAt,
		})
	}
	return domain.PluginSyncPageDigest(digests)
}

func mapPluginSyncPageError(err error) error {
	switch {
	case errors.Is(err, domain.ErrPluginSyncPageInvalid):
		return ErrPluginSyncPageInvalid
	case errors.Is(err, domain.ErrPluginSyncPageOrder):
		return ErrPluginSyncPageOrder
	default:
		return err
	}
}
