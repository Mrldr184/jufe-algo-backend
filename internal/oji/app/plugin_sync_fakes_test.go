package app_test

// In-memory fakes for the plugin-sync use-case tests (no DB, no transaction internals).

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"

	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/oji/internal/domain"
)

type fakeSyncStore struct {
	sessions map[string]app.PluginSyncSession
	runs     map[string]app.PluginSyncRun
	receipts map[string]app.PluginSyncPageReceipt

	activeID     string
	binding      int
	bindingFound bool

	finishSessionCalls []string
	finishRunCalls     []app.PluginSyncRunFinish
	progressCalls      []app.PluginSyncSessionProgress
	runProgressCalls   []app.PluginSyncRunProgress
	receiptInserts     []app.PluginSyncPageReceipt
	tokenUpdateCalls   int
}

func newFakeSyncStore() *fakeSyncStore {
	return &fakeSyncStore{
		sessions: map[string]app.PluginSyncSession{},
		runs:     map[string]app.PluginSyncRun{},
		receipts: map[string]app.PluginSyncPageReceipt{},
	}
}

func receiptKey(runID string, restart, page int) string {
	return fmt.Sprintf("%s|%d|%d", runID, restart, page)
}

func (s *fakeSyncStore) LockSlot(context.Context, string, string) error { return nil }

func (s *fakeSyncStore) InsertSession(_ context.Context, in app.PluginSyncSession) (app.PluginSyncSession, bool, error) {
	for _, existing := range s.sessions {
		if existing.AuthorizationID == in.AuthorizationID && existing.RequestIDHash == in.RequestIDHash {
			return app.PluginSyncSession{}, false, nil
		}
	}
	s.sessions[in.ID] = in
	return in, true, nil
}

func (s *fakeSyncStore) GetSessionByID(_ context.Context, id string) (app.PluginSyncSession, error) {
	session, ok := s.sessions[id]
	if !ok {
		return app.PluginSyncSession{}, app.ErrPluginSyncSessionNotFound
	}
	return session, nil
}

func (s *fakeSyncStore) GetSessionByTokenHash(_ context.Context, tokenHash string) (app.PluginSyncSession, error) {
	for _, session := range s.sessions {
		if session.TokenHash != nil && *session.TokenHash == tokenHash {
			return session, nil
		}
	}
	return app.PluginSyncSession{}, app.ErrPluginSyncSessionNotFound
}

func (s *fakeSyncStore) GetSessionByAuthorizationAndRequestIDHash(_ context.Context, authorizationID, requestIDHash string) (app.PluginSyncSession, error) {
	for _, session := range s.sessions {
		if session.AuthorizationID == authorizationID && session.RequestIDHash == requestIDHash {
			return session, nil
		}
	}
	return app.PluginSyncSession{}, app.ErrPluginSyncSessionNotFound
}

func (s *fakeSyncStore) GetActiveSession(_ context.Context, authorizationID, platform string) (app.PluginSyncSession, error) {
	if s.activeID != "" {
		if session, ok := s.sessions[s.activeID]; ok {
			return session, nil
		}
	}
	for _, session := range s.sessions {
		if session.AuthorizationID == authorizationID && session.Platform == platform &&
			session.Status == domain.PluginSyncSessionActive {
			return session, nil
		}
	}
	return app.PluginSyncSession{}, app.ErrPluginSyncSessionNotFound
}

func (s *fakeSyncStore) UpdateSessionToken(_ context.Context, id, tokenHash string, expiresAt time.Time) (app.PluginSyncSession, error) {
	s.tokenUpdateCalls++
	session, ok := s.sessions[id]
	if !ok {
		return app.PluginSyncSession{}, app.ErrPluginSyncSessionNotFound
	}
	if session.Status != domain.PluginSyncSessionActive {
		return app.PluginSyncSession{}, app.ErrPluginSyncSessionNotActive
	}
	session.TokenHash = &tokenHash
	session.ExpiresAt = expiresAt
	s.sessions[id] = session
	return session, nil
}

func (s *fakeSyncStore) UpdateSessionProgress(_ context.Context, in app.PluginSyncSessionProgress) (app.PluginSyncSession, bool, error) {
	session, ok := s.sessions[in.ID]
	if !ok {
		return app.PluginSyncSession{}, false, nil
	}
	session.ExpectedPage = in.ExpectedPage
	session.Checkpoint = in.Checkpoint
	session.Status = in.Status
	s.sessions[in.ID] = session
	s.progressCalls = append(s.progressCalls, in)
	return session, true, nil
}

func (s *fakeSyncStore) FinishSession(_ context.Context, id, status string) (app.PluginSyncSession, bool, error) {
	session, ok := s.sessions[id]
	if !ok || session.Status != domain.PluginSyncSessionActive {
		return app.PluginSyncSession{}, false, nil
	}
	session.Status = status
	s.sessions[id] = session
	s.finishSessionCalls = append(s.finishSessionCalls, id)
	return session, true, nil
}

func (s *fakeSyncStore) ExpireSessions(_ context.Context, now time.Time) ([]app.PluginSyncSession, error) {
	expired := make([]app.PluginSyncSession, 0)
	for _, id := range sortedKeys(s.sessions) {
		session := s.sessions[id]
		if session.Status != domain.PluginSyncSessionActive || session.ExpiresAt.After(now) {
			continue
		}
		session.Status = domain.PluginSyncSessionTerminated
		s.sessions[id] = session
		expired = append(expired, session)
	}
	return expired, nil
}

func (s *fakeSyncStore) ListExpiredSessionRuns(_ context.Context, now time.Time,
	limit int) ([]app.PluginSyncRun, error) {
	out := make([]app.PluginSyncRun, 0)
	for _, id := range sortedKeys(s.runs) {
		run := s.runs[id]
		if run.Status != domain.PluginSyncRunRunning {
			continue
		}
		session, ok := s.sessions[id]
		if !ok {
			continue
		}
		if session.Status != domain.PluginSyncSessionTerminated && session.ExpiresAt.After(now) {
			continue
		}
		out = append(out, run)
		if len(out) >= limit {
			break
		}
	}
	return out, nil
}

// sortedKeys keeps the fake deterministic (map iteration order is random).
func sortedKeys[T any](items map[string]T) []string {
	keys := make([]string, 0, len(items))
	for key := range items {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func (s *fakeSyncStore) InsertRun(_ context.Context, in app.PluginSyncRun) (app.PluginSyncRun, bool, error) {
	if _, ok := s.runs[in.ID]; ok {
		return app.PluginSyncRun{}, false, nil
	}
	s.runs[in.ID] = in
	return in, true, nil
}

func (s *fakeSyncStore) GetRunByID(_ context.Context, id string) (app.PluginSyncRun, error) {
	run, ok := s.runs[id]
	if !ok {
		return app.PluginSyncRun{}, app.ErrPluginSyncRunNotFound
	}
	return run, nil
}

func (s *fakeSyncStore) UpdateRunProgress(_ context.Context, in app.PluginSyncRunProgress) (app.PluginSyncRun, bool, error) {
	run, ok := s.runs[in.ID]
	if !ok || run.Status != domain.PluginSyncRunRunning {
		return app.PluginSyncRun{}, false, nil
	}
	run.FetchedCount = in.FetchedCount
	run.RemoteCount = in.RemoteCount
	if in.CompletionReason != nil {
		run.CompletionReason = in.CompletionReason
	}
	s.runs[in.ID] = run
	s.runProgressCalls = append(s.runProgressCalls, in)
	return run, true, nil
}

func (s *fakeSyncStore) FinishRun(_ context.Context, in app.PluginSyncRunFinish) (app.PluginSyncRun, bool, error) {
	run, ok := s.runs[in.ID]
	if !ok || run.Status != domain.PluginSyncRunRunning {
		return app.PluginSyncRun{}, false, nil
	}
	run.Status = in.Status
	run.RemoteCount = in.RemoteCount
	run.FetchedCount = in.FetchedCount
	run.CompletionReason = in.CompletionReason
	s.runs[in.ID] = run
	s.finishRunCalls = append(s.finishRunCalls, in)
	return run, true, nil
}

func (s *fakeSyncStore) InsertPageReceipt(_ context.Context, in app.PluginSyncPageReceipt) (bool, error) {
	key := receiptKey(in.RunID, in.Restart, in.Page)
	if _, ok := s.receipts[key]; ok {
		return false, nil
	}
	s.receipts[key] = in
	s.receiptInserts = append(s.receiptInserts, in)
	return true, nil
}

func (s *fakeSyncStore) GetPageReceipt(_ context.Context, runID string, restart, page int) (app.PluginSyncPageReceipt, error) {
	receipt, ok := s.receipts[receiptKey(runID, restart, page)]
	if !ok {
		return app.PluginSyncPageReceipt{}, app.ErrPluginSyncPageReceiptNotFound
	}
	return receipt, nil
}

func (s *fakeSyncStore) MaxPageRestart(_ context.Context, runID string) (int, error) {
	max := 0
	for _, receipt := range s.receipts {
		if receipt.RunID == runID && receipt.Restart > max {
			max = receipt.Restart
		}
	}
	return max, nil
}

func (s *fakeSyncStore) CountPagesAndRecords(_ context.Context, runID string) (app.PluginSyncCounts, error) {
	counts := app.PluginSyncCounts{}
	for _, receipt := range s.receipts {
		if receipt.RunID == runID {
			counts.Pages++
			counts.Records += int64(receipt.RecordsCount)
		}
	}
	return counts, nil
}

func (s *fakeSyncStore) BindingVersion(context.Context, string, string) (int, bool, error) {
	return s.binding, s.bindingFound, nil
}

type fakeSyncAuth struct {
	row         app.PluginAuthorization
	err         error
	touched     bool
	recordCalls []string
	recordErr   error
}

func (a *fakeSyncAuth) ByTokenHash(context.Context, string) (app.PluginAuthorization, error) {
	if a.err != nil {
		return app.PluginAuthorization{}, a.err
	}
	return a.row, nil
}

func (a *fakeSyncAuth) GetByID(context.Context, string) (app.PluginAuthorization, error) {
	if a.err != nil {
		return app.PluginAuthorization{}, a.err
	}
	return a.row, nil
}

func (a *fakeSyncAuth) Touch(context.Context, string) error {
	a.touched = true
	return nil
}

func (a *fakeSyncAuth) RecordAccount(_ context.Context, _ string, account string) error {
	if a.recordErr != nil {
		return a.recordErr
	}
	if a.row.Account != "" && !strings.EqualFold(a.row.Account, account) {
		return app.ErrPluginSyncAccountConflict
	}
	if a.row.Account == "" {
		a.row.Account = account
	}
	a.recordCalls = append(a.recordCalls, account)
	return nil
}

type fakePageIngest struct {
	calls  []app.PluginSyncPageIngestInput
	result app.PluginSyncPageIngestResult
	err    error
}

func (i *fakePageIngest) IngestPluginPage(_ context.Context, in app.PluginSyncPageIngestInput) (app.PluginSyncPageIngestResult, error) {
	if i.err != nil {
		return app.PluginSyncPageIngestResult{}, i.err
	}
	i.calls = append(i.calls, in)
	return i.result, nil
}
