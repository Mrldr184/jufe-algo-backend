package app_test

// Plugin-sync use-case tests (W3d slice B): fake ports only, no Postgres.

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"jufe-algo/internal/oji/app"
	"jufe-algo/internal/oji/internal/domain"
)

var (
	syncNow       = time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	syncUserID    = "00000000-0000-0000-0000-0000000000a1"
	syncAuthID    = "00000000-0000-0000-0000-0000000000a2"
	syncSessionID = "01a254d2-e24a-7ab7-8694-6ba00f83b95e"
	syncStaleID   = "00000000-0000-0000-0000-0000000000b1"
)

func syncStringPtr(value string) *string { return &value }

func syncTimePtr(value time.Time) *time.Time { return &value }

func syncAuthorization() app.PluginAuthorization {
	expires := syncNow.Add(time.Hour)
	return app.PluginAuthorization{
		ID: syncAuthID, UserID: syncUserID, Platform: "LUOGU", Status: "ACTIVE", ExpiresAt: &expires,
	}
}

func syncSession(token string, expected int) app.PluginSyncSession {
	hash := domain.HashSecret(token)
	return app.PluginSyncSession{
		ID: syncSessionID, AuthorizationID: syncAuthID, UserID: syncUserID, Platform: "LUOGU",
		TokenHash: &hash, Status: domain.PluginSyncSessionActive, ExpectedPage: expected,
		PerPage: 20, RemoteCount: 100, Checkpoint: "cp", ExpiresAt: syncNow.Add(20 * time.Minute),
		CreatedAt: syncNow.Add(-5 * time.Minute), LastProgressAt: syncTimePtr(syncNow.Add(-time.Minute)),
	}
}

func newPluginSyncService(store *fakeSyncStore, auth *fakeSyncAuth, ingest *fakePageIngest) *app.PluginSyncService {
	return app.NewPluginSyncService(store, auth, ingest, fakeTxRunner{},
		fakeClock{now: syncNow}, &fakeIDs{next: uuid.MustParse(syncSessionID)})
}

func syncRecords() []app.PluginSyncRecord {
	return []app.PluginSyncRecord{{
		ExternalSubmitID: "s1", ProblemKey: "P1001", ProblemName: "A+B", Verdict: "AC",
		Language: "go", ContestID: "", SubmittedAt: time.UnixMilli(1700000000123), Solved: true,
	}}
}

func syncDigest(records []app.PluginSyncRecord) string {
	digests := make([]domain.PluginSyncRecordDigest, 0, len(records))
	for _, record := range records {
		digests = append(digests, domain.PluginSyncRecordDigest{
			ExternalSubmitID: record.ExternalSubmitID, ProblemKey: record.ProblemKey,
			Verdict: record.Verdict, SubmittedAt: record.SubmittedAt,
		})
	}
	return domain.PluginSyncPageDigest(digests)
}

func TestPluginSyncCreateIsIdempotentAndUsesBindingGeneration(t *testing.T) {
	store := newFakeSyncStore()
	store.binding, store.bindingFound = 3, true
	auth := &fakeSyncAuth{row: syncAuthorization()}
	ingest := &fakePageIngest{}
	svc := newPluginSyncService(store, auth, ingest)
	in := app.CreatePluginSyncSessionInput{
		Token: "device-token", Platform: "LUOGU", RequestID: "request-0001", PerPage: 20, RemoteCount: 100,
	}

	first, err := svc.Create(context.Background(), in)
	if err != nil {
		t.Fatalf("first Create: %v", err)
	}
	if !first.Created || first.Session.ID != syncSessionID || len(first.Token) != 64 {
		t.Fatalf("first grant = %+v", first)
	}
	if first.Session.Generation != 3 {
		t.Fatalf("generation = %d, want binding version 3", first.Session.Generation)
	}
	if len(store.sessions) != 1 || len(store.runs) != 1 || !auth.touched {
		t.Fatalf("sessions=%d runs=%d touched=%v", len(store.sessions), len(store.runs), auth.touched)
	}

	second, err := svc.Create(context.Background(), in)
	if err != nil {
		t.Fatalf("second Create: %v", err)
	}
	if second.Created || second.Session.ID != first.Session.ID {
		t.Fatalf("replay grant = %+v, want same session and Created=false", second)
	}
	if second.Token == first.Token {
		t.Fatal("replay must rotate the session token")
	}
	if second.Session.Status != domain.PluginSyncSessionActive || !second.Session.ExpiresAt.Equal(syncNow.Add(domain.PluginSessionTTL)) {
		t.Fatalf("active replay grant = %+v, want ACTIVE session with extended TTL", second.Session)
	}
	if len(store.sessions) != 1 || len(store.runs) != 1 {
		t.Fatalf("replay duplicated rows: sessions=%d runs=%d", len(store.sessions), len(store.runs))
	}
}

// TestPluginSyncReplayTerminalReturnsStatusWithoutToken covers 终态重放自愈：DONE/TERMINATED
// 不再被当成可续传 ACTIVE——不轮换 token、不续期、不新增 RUN，也不泄露出可用 token。
func TestPluginSyncReplayTerminalReturnsStatusWithoutToken(t *testing.T) {
	cases := []struct {
		name       string
		stored     string
		wantStatus string
		runStatus  string
	}{
		{"done", domain.PluginSyncSessionDone, domain.PluginSyncSessionDone, domain.PluginSyncRunSucceeded},
		{"terminated", domain.PluginSyncSessionTerminated, domain.PluginSyncSessionTerminated, domain.PluginSyncRunTerminated},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			store := newFakeSyncStore()
			session := syncSession("old-token", 2)
			session.Status = tc.stored
			session.RequestIDHash = domain.HashSecret("request-done-0001")
			session.ExpiresAt = syncNow.Add(10 * time.Minute)
			store.sessions[session.ID] = session
			store.runs[session.ID] = app.PluginSyncRun{
				ID: session.ID, AuthorizationID: syncAuthID, UserID: syncUserID, Platform: "LUOGU",
				Status: tc.runStatus, RemoteCount: 100, FetchedCount: 50,
			}
			auth := &fakeSyncAuth{row: syncAuthorization()}
			svc := newPluginSyncService(store, auth, &fakePageIngest{})
			beforeToken := *session.TokenHash
			grant, err := svc.Create(context.Background(), app.CreatePluginSyncSessionInput{
				Token: "device-token", Platform: "LUOGU", RequestID: "request-done-0001", PerPage: 20, RemoteCount: 100,
			})
			if err != nil {
				t.Fatalf("Create: %v", err)
			}
			if grant.Created || grant.Session.ID != session.ID {
				t.Fatalf("grant = %+v, want replayed same session Created=false", grant)
			}
			if grant.Session.Status != tc.wantStatus {
				t.Fatalf("grant status = %q, want %q", grant.Session.Status, tc.wantStatus)
			}
			if grant.Token != "" {
				t.Fatalf("terminal replay leaked token %q, want empty", grant.Token)
			}
			if store.tokenUpdateCalls != 0 {
				t.Fatalf("token update calls = %d, want 0 (terminal replay must not rotate)", store.tokenUpdateCalls)
			}
			stored := store.sessions[session.ID]
			if stored.Status != tc.stored || !stored.ExpiresAt.Equal(session.ExpiresAt) || *stored.TokenHash != beforeToken {
				t.Fatalf("stored session mutated on replay: %+v, want original status/expiry/token hash", stored)
			}
			if len(store.runs) != 1 || len(store.finishRunCalls) != 0 || len(store.finishSessionCalls) != 0 {
				t.Fatalf("terminal replay touched runs: runs=%d finishRun=%v finishSession=%v",
					len(store.runs), store.finishRunCalls, store.finishSessionCalls)
			}
			if grant.Limits != domain.LimitsFor("LUOGU") || grant.PageDelaySeconds != domain.PluginPageDelaySeconds {
				t.Fatalf("grant limits/delay = %+v/%d", grant.Limits, grant.PageDelaySeconds)
			}
		})
	}
}

// TestPluginSyncReplayExpiredActiveProjectsTerminated covers 过期但尚未被清理的 ACTIVE 会话：
// 同 request_id 重放不得续期/轮换/插 RUN，对外按 TERMINATED 返回且 token 为空；行保持原样等清理。
func TestPluginSyncReplayExpiredActiveProjectsTerminated(t *testing.T) {
	store := newFakeSyncStore()
	session := syncSession("old-token", 2)
	session.ExpiresAt = syncNow.Add(-time.Second)
	session.RequestIDHash = domain.HashSecret("request-expired-0001")
	store.sessions[session.ID] = session
	auth := &fakeSyncAuth{row: syncAuthorization()}
	svc := newPluginSyncService(store, auth, &fakePageIngest{})
	grant, err := svc.Create(context.Background(), app.CreatePluginSyncSessionInput{
		Token: "device-token", Platform: "LUOGU", RequestID: "request-expired-0001", PerPage: 20, RemoteCount: 100,
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if grant.Created || grant.Session.ID != session.ID {
		t.Fatalf("grant = %+v, want replayed same session Created=false", grant)
	}
	if grant.Session.Status != domain.PluginSyncSessionTerminated {
		t.Fatalf("expired ACTIVE exposed as %q, want TERMINATED", grant.Session.Status)
	}
	if grant.Token != "" {
		t.Fatalf("expired replay leaked token %q, want empty", grant.Token)
	}
	if store.tokenUpdateCalls != 0 {
		t.Fatalf("token update calls = %d, want 0 (expired replay must not renew)", store.tokenUpdateCalls)
	}
	if len(store.runs) != 0 {
		t.Fatalf("runs = %d, want 0 (expired replay must not insert RUN)", len(store.runs))
	}
	stored := store.sessions[session.ID]
	if stored.Status != domain.PluginSyncSessionActive || !stored.ExpiresAt.Equal(session.ExpiresAt) {
		t.Fatalf("stored expired session mutated: %+v, want original ACTIVE row for sweep", stored)
	}
}

func TestPluginSyncCreateRejectsBusySession(t *testing.T) {
	store := newFakeSyncStore()
	store.sessions[syncSessionID] = syncSession("old-token", 1)
	store.activeID = syncSessionID
	auth := &fakeSyncAuth{row: syncAuthorization()}
	svc := newPluginSyncService(store, auth, &fakePageIngest{})

	_, err := svc.Create(context.Background(), app.CreatePluginSyncSessionInput{
		Token: "device-token", Platform: "LUOGU", RequestID: "request-0002", PerPage: 20, RemoteCount: 100,
	})
	if !errors.Is(err, app.ErrPluginSyncSessionBusy) {
		t.Fatalf("err = %v, want ErrPluginSyncSessionBusy", err)
	}
	if len(store.finishSessionCalls) != 0 || len(store.sessions) != 1 {
		t.Fatalf("busy create changed state: sessions=%d finish=%v", len(store.sessions), store.finishSessionCalls)
	}
}

func TestPluginSyncCreateReplacesAbandonedSession(t *testing.T) {
	store := newFakeSyncStore()
	stale := syncSession("old-token", 3)
	stale.ID = syncStaleID
	stale.LastProgressAt = syncTimePtr(syncNow.Add(-3 * time.Minute))
	store.sessions[syncStaleID] = stale
	store.activeID = syncStaleID
	store.runs[syncStaleID] = app.PluginSyncRun{
		ID: syncStaleID, AuthorizationID: syncAuthID, UserID: syncUserID, Platform: "LUOGU",
		Status: domain.PluginSyncRunRunning, RemoteCount: 50, FetchedCount: 10,
	}
	auth := &fakeSyncAuth{row: syncAuthorization()}
	svc := newPluginSyncService(store, auth, &fakePageIngest{})

	grant, err := svc.Create(context.Background(), app.CreatePluginSyncSessionInput{
		Token: "device-token", Platform: "LUOGU", RequestID: "request-0003", PerPage: 20, RemoteCount: 100,
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if !grant.Created {
		t.Fatal("expected a new session after abandoning the stale one")
	}
	if store.sessions[syncStaleID].Status != domain.PluginSyncSessionTerminated {
		t.Fatalf("stale status = %s, want TERMINATED", store.sessions[syncStaleID].Status)
	}
	if len(store.finishRunCalls) != 1 || store.finishRunCalls[0].Status != domain.PluginSyncRunTerminated {
		t.Fatalf("finish runs = %+v, want one TERMINATED", store.finishRunCalls)
	}
	if store.finishRunCalls[0].CompletionReason == nil || *store.finishRunCalls[0].CompletionReason != "abandoned" {
		t.Fatalf("abandoned reason = %v", store.finishRunCalls[0].CompletionReason)
	}
}

func TestPluginSyncSubmitDuplicateDoesNotIngestOrAdvance(t *testing.T) {
	store := newFakeSyncStore()
	session := syncSession("session-token", 2)
	store.sessions[session.ID] = session
	store.runs[session.ID] = app.PluginSyncRun{ID: session.ID, Status: domain.PluginSyncRunRunning, RemoteCount: 100}
	records := syncRecords()
	digest := syncDigest(records)
	store.receipts[receiptKey(session.ID, 0, 1)] = app.PluginSyncPageReceipt{
		RunID: session.ID, Restart: 0, Page: 1, Digest: digest, RecordsCount: len(records),
	}
	ingest := &fakePageIngest{}
	svc := newPluginSyncService(store, &fakeSyncAuth{row: syncAuthorization()}, ingest)

	result, err := svc.SubmitPage(context.Background(), app.SubmitPluginSyncPageInput{
		SessionID: session.ID, Token: "session-token", Page: 1, Records: records,
		Digest: digest, HasNext: true,
	})
	if err != nil {
		t.Fatalf("SubmitPage: %v", err)
	}
	if !result.Duplicated || result.Accepted != 0 || result.NextExpectedPage != 2 {
		t.Fatalf("result = %+v, want duplicated=true accepted=0 next=2", result)
	}
	if len(ingest.calls) != 0 || len(store.progressCalls) != 0 || len(store.receiptInserts) != 0 {
		t.Fatalf("duplicate wrote state: ingest=%d progress=%d receipts=%d",
			len(ingest.calls), len(store.progressCalls), len(store.receiptInserts))
	}
}

// TestPluginSyncPageIngestCarriesLanguageBackfillDeadline proves the page-ingest
// decorator forwards the configured deadline while existing-row replays still report
// accepted=0 and write the normal receipt/progress state.
func TestPluginSyncPageIngestCarriesLanguageBackfillDeadline(t *testing.T) {
	store := newFakeSyncStore()
	session := syncSession("session-token", 1)
	store.sessions[session.ID] = session
	store.runs[session.ID] = app.PluginSyncRun{ID: session.ID, Status: domain.PluginSyncRunRunning, RemoteCount: 100}
	records := syncRecords()
	digest := syncDigest(records)
	until := time.Date(2026, 12, 20, 16, 0, 0, 0, time.UTC)
	ingest := &fakePageIngest{result: app.PluginSyncPageIngestResult{Accepted: 0}}
	svc := app.NewPluginSyncService(store, &fakeSyncAuth{row: syncAuthorization()},
		app.WithLanguageBackfillUntil(ingest, until), fakeTxRunner{},
		fakeClock{now: syncNow}, &fakeIDs{next: uuid.MustParse(syncSessionID)})

	result, err := svc.SubmitPage(context.Background(), app.SubmitPluginSyncPageInput{
		SessionID: session.ID, Token: "session-token", Page: 1, Records: records,
		Digest: digest, HasNext: true,
	})
	if err != nil {
		t.Fatalf("SubmitPage: %v", err)
	}
	if result.Accepted != 0 || result.Duplicated || result.NextExpectedPage != 2 {
		t.Fatalf("result = %+v, want accepted=0 duplicated=false next=2", result)
	}
	if len(ingest.calls) != 1 || !ingest.calls[0].LanguageBackfillUntil.Equal(until) {
		t.Fatalf("ingest input deadline = %+v, want %s", ingest.calls, until)
	}
	if len(store.receiptInserts) != 1 || len(store.progressCalls) != 1 || len(store.runProgressCalls) != 1 {
		t.Fatalf("receipts=%d progress=%d runProgress=%d, want 1/1/1",
			len(store.receiptInserts), len(store.progressCalls), len(store.runProgressCalls))
	}
	if store.sessions[session.ID].ExpectedPage != 2 {
		t.Fatalf("expected page = %d, want 2", store.sessions[session.ID].ExpectedPage)
	}
}

func TestPluginSyncSubmitRestartIngestsUnderNewRestart(t *testing.T) {
	store := newFakeSyncStore()
	session := syncSession("session-token", 2)
	store.sessions[session.ID] = session
	store.runs[session.ID] = app.PluginSyncRun{ID: session.ID, Status: domain.PluginSyncRunRunning, RemoteCount: 100}
	records := syncRecords()
	digest := syncDigest(records)
	store.receipts[receiptKey(session.ID, 0, 1)] = app.PluginSyncPageReceipt{
		RunID: session.ID, Restart: 0, Page: 1, Digest: "old-digest", RecordsCount: 1,
	}
	ingest := &fakePageIngest{result: app.PluginSyncPageIngestResult{Accepted: 1}}
	svc := newPluginSyncService(store, &fakeSyncAuth{row: syncAuthorization()}, ingest)

	result, err := svc.SubmitPage(context.Background(), app.SubmitPluginSyncPageInput{
		SessionID: session.ID, Token: "session-token", Page: 1, Records: records,
		Digest: digest, HasNext: true,
	})
	if err != nil {
		t.Fatalf("SubmitPage: %v", err)
	}
	if result.Duplicated || result.Accepted != 1 || result.NextExpectedPage != 1 {
		t.Fatalf("result = %+v, want restart next=1 accepted=1", result)
	}
	if len(ingest.calls) != 1 {
		t.Fatalf("ingest calls = %d, want 1", len(ingest.calls))
	}
	if _, ok := store.receipts[receiptKey(session.ID, 1, 1)]; !ok {
		t.Fatal("restart receipt (run=session, restart=1, page=1) was not written")
	}
	if store.sessions[session.ID].ExpectedPage != 1 {
		t.Fatalf("expected page = %d, want 1", store.sessions[session.ID].ExpectedPage)
	}
	if len(store.runProgressCalls) != 1 || store.runProgressCalls[0].FetchedCount != 2 {
		t.Fatalf("run progress = %+v, want fetched=2", store.runProgressCalls)
	}
}

func TestPluginSyncSubmitCompletesOnRemoteCount(t *testing.T) {
	store := newFakeSyncStore()
	session := syncSession("session-token", 1)
	session.RemoteCount = 1
	store.sessions[session.ID] = session
	store.runs[session.ID] = app.PluginSyncRun{ID: session.ID, Status: domain.PluginSyncRunRunning, RemoteCount: 1}
	records := syncRecords()
	digest := syncDigest(records)
	ingest := &fakePageIngest{result: app.PluginSyncPageIngestResult{Accepted: 1}}
	svc := newPluginSyncService(store, &fakeSyncAuth{row: syncAuthorization()}, ingest)

	result, err := svc.SubmitPage(context.Background(), app.SubmitPluginSyncPageInput{
		SessionID: session.ID, Token: "session-token", Page: 1, Records: records,
		Digest: digest, HasNext: true,
	})
	if err != nil {
		t.Fatalf("SubmitPage: %v", err)
	}
	if !result.Completed {
		t.Fatalf("result = %+v, want completed", result)
	}
	if store.sessions[session.ID].Status != domain.PluginSyncSessionDone {
		t.Fatalf("session status = %s, want DONE", store.sessions[session.ID].Status)
	}
	run := store.runs[session.ID]
	if run.Status != domain.PluginSyncRunSucceeded || run.CompletionReason == nil ||
		*run.CompletionReason != domain.PluginSyncCompletionRemoteCount {
		t.Fatalf("run = %+v, want SUCCEEDED remote_count", run)
	}
}

func TestPluginSyncStatusDerivesLastErrorAndCounts(t *testing.T) {
	store := newFakeSyncStore()
	session := syncSession("session-token", 2)
	session.Status = domain.PluginSyncSessionDone
	store.sessions[session.ID] = session
	reason := domain.PluginSyncTerminationPageLimit
	store.runs[session.ID] = app.PluginSyncRun{
		ID: session.ID, Status: domain.PluginSyncRunTerminated, CompletionReason: &reason,
	}
	store.receipts[receiptKey(session.ID, 0, 1)] = app.PluginSyncPageReceipt{
		RunID: session.ID, Restart: 0, Page: 1, Digest: "d1", RecordsCount: 3,
	}
	svc := newPluginSyncService(store, &fakeSyncAuth{row: syncAuthorization()}, &fakePageIngest{})

	status, err := svc.GetStatus(context.Background(), session.ID, "session-token")
	if err != nil {
		t.Fatalf("GetStatus: %v", err)
	}
	if !status.Completed || status.PagesReceived != 1 || status.RecordsReceived != 3 {
		t.Fatalf("status = %+v, want completed with 1 page / 3 records", status)
	}
	if status.LastError == nil || *status.LastError != domain.PluginSyncTerminationPageLimit {
		t.Fatalf("last_error = %v, want page_limit", status.LastError)
	}
}

func TestPluginSyncSubmitRejectsPageOrderAndIdMismatch(t *testing.T) {
	store := newFakeSyncStore()
	session := syncSession("session-token", 2)
	store.sessions[session.ID] = session
	store.runs[session.ID] = app.PluginSyncRun{ID: session.ID, Status: domain.PluginSyncRunRunning, RemoteCount: 100}
	svc := newPluginSyncService(store, &fakeSyncAuth{row: syncAuthorization()}, &fakePageIngest{})
	records := syncRecords()

	_, err := svc.SubmitPage(context.Background(), app.SubmitPluginSyncPageInput{
		SessionID: session.ID, Token: "session-token", Page: 5, Records: records,
		Digest: syncDigest(records), HasNext: true,
	})
	if !errors.Is(err, app.ErrPluginSyncPageOrder) {
		t.Fatalf("page-order err = %v, want ErrPluginSyncPageOrder", err)
	}

	_, err = svc.SubmitPage(context.Background(), app.SubmitPluginSyncPageInput{
		SessionID: "00000000-0000-0000-0000-0000000000ff", Token: "session-token", Page: 1,
		Records: records, Digest: syncDigest(records), HasNext: true,
	})
	if !errors.Is(err, app.ErrPluginSyncSessionNotFound) {
		t.Fatalf("id-mismatch err = %v, want ErrPluginSyncSessionNotFound", err)
	}
}
