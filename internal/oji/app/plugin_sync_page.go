package app

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"jufe-algo/internal/oji/internal/domain"
)

// 插件同步分页用例（《数据从哪里来》）。
//
// 顺序：鉴权 -> digest 复核 -> 事务内（校验/分类 -> ingest -> 回执 -> session 进度 -> run 进度）。
// 跨域写入只走 PageIngest 端口；重复页不 ingest、不计数。
// 终止（restart/limits 超限）不写在页面事务里：先单独提交 TERMINATED + completion_reason，
// 再返回 409/422，触发页本身不 ingest、不落回执。

// SubmitPage handles one page. Duplicate pages return accepted=0 and do not advance.
func (s *PluginSyncService) SubmitPage(ctx context.Context, in SubmitPluginSyncPageInput) (PluginSyncPageResult, error) {
	preflight, err := s.authorizeSession(ctx, in.Token, in.SessionID, true)
	if err != nil {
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
	var termination *pageTermination
	err = s.tx.WithTx(ctx, func(txCtx context.Context) error {
		// Serialise against unbind/revoke on the same (user, platform) slot, then
		// re-authenticate under the lock before any page fact is written.
		if err := s.store.LockSlot(txCtx, preflight.UserID, preflight.Platform); err != nil {
			return err
		}
		if _, err := s.authorizeSession(txCtx, in.Token, in.SessionID, true); err != nil {
			return err
		}
		session, decision, inner := s.submitPageInTx(txCtx, in, digest, &result)
		if inner != nil {
			return inner
		}
		if decision.Terminated {
			termination = &pageTermination{session: session, decision: decision}
		}
		return nil
	})
	if err != nil {
		return PluginSyncPageResult{}, err
	}
	if termination != nil {
		// The page body (ingest/receipt/progress) must roll back, but the terminal
		// session/run state must survive: commit it in its own transaction first.
		if err := s.persistTermination(ctx, termination); err != nil {
			return PluginSyncPageResult{}, err
		}
		return PluginSyncPageResult{}, pluginSyncTerminationError(termination.decision)
	}
	return result, nil
}

// pageTermination is the terminal decision that must outlive the rolled-back page.
type pageTermination struct {
	session  PluginSyncSession
	decision domain.PluginSyncPageOutcome
}

// submitPageInTx classifies one page. Termination writes nothing here; SubmitPage
// commits the terminal state separately (the caller's transaction is rolled back by
// the returned 409/422).
func (s *PluginSyncService) submitPageInTx(ctx context.Context, in SubmitPluginSyncPageInput,
	digest string, out *PluginSyncPageResult) (PluginSyncSession, domain.PluginSyncPageOutcome, error) {
	session, err := s.reloadActiveSession(ctx, in.SessionID)
	if err != nil {
		return PluginSyncSession{}, domain.PluginSyncPageOutcome{}, err
	}
	state, hasReceipt, receiptDigest, err := s.pageState(ctx, session, in.Page)
	if err != nil {
		return session, domain.PluginSyncPageOutcome{}, err
	}
	decision, err := domain.CheckPluginSyncPage(state, domain.PluginSyncPageInput{
		Page: in.Page, RecordsCount: len(in.Records), Digest: digest, HasNext: in.HasNext,
		HasReceipt: hasReceipt, ReceiptDigest: receiptDigest,
	})
	if err != nil {
		return session, domain.PluginSyncPageOutcome{}, mapPluginSyncPageError(err)
	}
	switch {
	case decision.Terminated:
		return session, decision, nil
	case decision.Duplicate:
		*out = duplicatedPluginSyncPage(session, in.Page)
		return session, decision, nil
	default:
		if err := s.ingestSyncPage(ctx, session, in, digest, decision, out); err != nil {
			return session, decision, err
		}
		return session, decision, nil
	}
}

// persistTermination commits TERMINATED + completion_reason in a fresh transaction.
func (s *PluginSyncService) persistTermination(ctx context.Context, termination *pageTermination) error {
	return s.tx.WithTx(ctx, func(txCtx context.Context) error {
		return s.terminateSyncPage(txCtx, termination.session, termination.decision)
	})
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
	_, _, err = s.store.FinishRun(ctx, PluginSyncRunFinish{
		ID: session.ID, Status: domain.PluginSyncRunTerminated,
		RemoteCount: session.RemoteCount, FetchedCount: counts.Records, CompletionReason: &reason,
	})
	return err
}

// pluginSyncTerminationError maps the persisted termination reason to the public
// 409/422 response.
func pluginSyncTerminationError(decision domain.PluginSyncPageOutcome) error {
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

// 插件授权上的公开 OJ 账号标识：同步开始时首次上报时写入，之后只允许同一账号。

// recordAccount persists the OJ handle reported on a sync start exactly once: an
// empty authorization row takes the reported account, a repeated equivalent handle
// (case-insensitive for QOJ / AtCoder) is a no-op, and a different handle is
// rejected so the public profile never switches to another person's OJ page without
// the owner revoking or unbinding first. Empty input keeps old-plugin behavior.
func (s *PluginSyncService) recordAccount(ctx context.Context, auth PluginAuthorization, account string) error {
	if account == "" {
		return nil
	}
	if stored := strings.TrimSpace(auth.Account); stored != "" {
		if strings.EqualFold(stored, account) {
			return nil
		}
		return ErrPluginSyncAccountConflict
	}
	return s.auth.RecordAccount(ctx, auth.ID, account)
}
