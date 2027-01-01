package app_test

// Plugin-sync use-case tests: fake ports only, no Postgres.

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

func submitInput(sessionID, token string, page int, records []app.PluginSyncRecord, digest string) app.SubmitPluginSyncPageInput {
	return app.SubmitPluginSyncPageInput{
		SessionID: sessionID, Token: token, Page: page, Records: records, Digest: digest, HasNext: true,
	}
}

func TestPluginSyncCreateIsIdempotentAndUsesBindingGeneration(t *testing.T) {
	store := newFakeSyncStore()
	store.binding, store.bindingFound = 3, true
	auth := &fakeSyncAuth{row: syncAuthorization()}
	svc := newPluginSyncService(store, auth, &fakePageIngest{})
	in := app.CreatePluginSyncSessionInput{
		Token: "device-token", Platform: "LUOGU", RequestID: "request-0001", PerPage: 20, RemoteCount: 100,
	}
	first, err := svc.Create(context.Background(), in)
	if err != nil {
		t.Fatalf("first Create: %v", err)
	}
	if !first.Created || first.Session.ID != syncSessionID || len(first.Token) != 64 || first.Session.Generation != 3 {
		t.Fatalf("first grant = %+v, want created with generation 3", first)
	}
	if len(store.sessions) != 1 || len(store.runs) != 1 || !auth.touched {
		t.Fatalf("sessions=%d runs=%d touched=%v, want 1/1/true", len(store.sessions), len(store.runs), auth.touched)
	}
	second, err := svc.Create(context.Background(), in)
	if err != nil {
		t.Fatalf("second Create: %v", err)
	}
	if second.Created || second.Session.ID != first.Session.ID || second.Token == first.Token {
		t.Fatalf("replay grant = %+v, want same session, Created=false, rotated token", second)
	}
	if second.Session.Status != domain.PluginSyncSessionActive || !second.Session.ExpiresAt.Equal(syncNow.Add(domain.PluginSessionTTL)) {
		t.Fatalf("replay session = %+v, want ACTIVE with extended TTL", second.Session)
	}
	if len(store.sessions) != 1 || len(store.runs) != 1 {
		t.Fatalf("replay duplicated rows: sessions=%d runs=%d", len(store.sessions), len(store.runs))
	}
}

// TestPluginSyncReplayTerminalReturnsStatusWithoutToken: DONE/TERMINATED 重放不轮换 token、
// 不续期、不新增 RUN，也不泄露可用 token。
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
			session.Status, session.RequestIDHash, session.ExpiresAt = tc.stored, domain.HashSecret("request-done-0001"), syncNow.Add(10*time.Minute)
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
			if grant.Created || grant.Session.ID != session.ID || grant.Session.Status != tc.wantStatus || grant.Token != "" {
				t.Fatalf("grant = %+v, want replay status %s without token", grant, tc.wantStatus)
			}
			if store.tokenUpdateCalls != 0 {
				t.Fatalf("token update calls = %d, want 0", store.tokenUpdateCalls)
			}
			stored := store.sessions[session.ID]
			if stored.Status != tc.stored || !stored.ExpiresAt.Equal(session.ExpiresAt) || *stored.TokenHash != beforeToken {
				t.Fatalf("stored session mutated on replay: %+v", stored)
			}
			if len(store.runs) != 1 || len(store.finishRunCalls) != 0 || len(store.finishSessionCalls) != 0 {
				t.Fatalf("terminal replay touched runs: runs=%d finishRun=%d finishSession=%d",
					len(store.runs), len(store.finishRunCalls), len(store.finishSessionCalls))
			}
			if grant.Limits != domain.LimitsFor("LUOGU") || grant.PageDelaySeconds != domain.PluginPageDelaySeconds {
				t.Fatalf("grant limits/delay = %+v/%d", grant.Limits, grant.PageDelaySeconds)
			}
		})
	}
}

// TestPluginSyncReplayExpiredActiveProjectsTerminated: 过期 ACTIVE 会话同 request_id 重放
// 按 TERMINATED 返回且无 token；行保持原样等清理。
func TestPluginSyncReplayExpiredActiveProjectsTerminated(t *testing.T) {
	store := newFakeSyncStore()
	session := syncSession("old-token", 2)
	session.ExpiresAt = syncNow.Add(-time.Second)
	session.RequestIDHash = domain.HashSecret("request-expired-0001")
	store.sessions[session.ID] = session
	svc := newPluginSyncService(store, &fakeSyncAuth{row: syncAuthorization()}, &fakePageIngest{})
	grant, err := svc.Create(context.Background(), app.CreatePluginSyncSessionInput{
		Token: "device-token", Platform: "LUOGU", RequestID: "request-expired-0001", PerPage: 20, RemoteCount: 100,
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if grant.Created || grant.Session.ID != session.ID || grant.Session.Status != domain.PluginSyncSessionTerminated || grant.Token != "" {
		t.Fatalf("grant = %+v, want TERMINATED replay without token", grant)
	}
	if store.tokenUpdateCalls != 0 || len(store.runs) != 0 {
		t.Fatalf("token updates=%d runs=%d, want 0/0", store.tokenUpdateCalls, len(store.runs))
	}
	if stored := store.sessions[session.ID]; stored.Status != domain.PluginSyncSessionActive || !stored.ExpiresAt.Equal(session.ExpiresAt) {
		t.Fatalf("stored expired session mutated: %+v", stored)
	}
}

func TestPluginSyncCreateRejectsBusySession(t *testing.T) {
	store := newFakeSyncStore()
	store.sessions[syncSessionID] = syncSession("old-token", 1)
	store.activeID = syncSessionID
	svc := newPluginSyncService(store, &fakeSyncAuth{row: syncAuthorization()}, &fakePageIngest{})
	_, err := svc.Create(context.Background(), app.CreatePluginSyncSessionInput{
		Token: "device-token", Platform: "LUOGU", RequestID: "request-0002", PerPage: 20, RemoteCount: 100,
	})
	if !errors.Is(err, app.ErrPluginSyncSessionBusy) || len(store.finishSessionCalls) != 0 || len(store.sessions) != 1 {
		t.Fatalf("err=%v finish=%v sessions=%d, want busy with no state change", err, store.finishSessionCalls, len(store.sessions))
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
	svc := newPluginSyncService(store, &fakeSyncAuth{row: syncAuthorization()}, &fakePageIngest{})
	grant, err := svc.Create(context.Background(), app.CreatePluginSyncSessionInput{
		Token: "device-token", Platform: "LUOGU", RequestID: "request-0003", PerPage: 20, RemoteCount: 100,
	})
	if err != nil || !grant.Created {
		t.Fatalf("Create err=%v grant=%+v, want new created session", err, grant)
	}
	if store.sessions[syncStaleID].Status != domain.PluginSyncSessionTerminated {
		t.Fatalf("stale status = %s, want TERMINATED", store.sessions[syncStaleID].Status)
	}
	if len(store.finishRunCalls) != 1 || store.finishRunCalls[0].Status != domain.PluginSyncRunTerminated ||
		store.finishRunCalls[0].CompletionReason == nil || *store.finishRunCalls[0].CompletionReason != "abandoned" {
		t.Fatalf("finish runs = %+v, want one TERMINATED/abandoned", store.finishRunCalls)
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
	result, err := svc.SubmitPage(context.Background(), submitInput(session.ID, "session-token", 1, records, digest))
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
	result, err := svc.SubmitPage(context.Background(), submitInput(session.ID, "session-token", 1, records, digest))
	if err != nil {
		t.Fatalf("SubmitPage: %v", err)
	}
	if result.Duplicated || result.Accepted != 1 || result.NextExpectedPage != 1 {
		t.Fatalf("result = %+v, want restart next=1 accepted=1", result)
	}
	if _, ok := store.receipts[receiptKey(session.ID, 1, 1)]; !ok || len(ingest.calls) != 1 {
		t.Fatalf("restart receipt/ingest missing: ingest=%d receipts=%v", len(ingest.calls), store.receipts)
	}
	if store.sessions[session.ID].ExpectedPage != 1 || len(store.runProgressCalls) != 1 ||
		store.runProgressCalls[0].FetchedCount != 2 {
		t.Fatalf("progress = session %d / run %+v, want expected 1 and fetched 2",
			store.sessions[session.ID].ExpectedPage, store.runProgressCalls)
	}
}

func TestPluginSyncSubmitCompletesOnRemoteCount(t *testing.T) {
	store := newFakeSyncStore()
	session := syncSession("session-token", 1)
	session.RemoteCount = 1
	store.sessions[session.ID] = session
	store.runs[session.ID] = app.PluginSyncRun{ID: session.ID, Status: domain.PluginSyncRunRunning, RemoteCount: 1}
	records := syncRecords()
	ingest := &fakePageIngest{result: app.PluginSyncPageIngestResult{Accepted: 1}}
	svc := newPluginSyncService(store, &fakeSyncAuth{row: syncAuthorization()}, ingest)
	result, err := svc.SubmitPage(context.Background(), submitInput(session.ID, "session-token", 1, records, syncDigest(records)))
	if err != nil {
		t.Fatalf("SubmitPage: %v", err)
	}
	run := store.runs[session.ID]
	if !result.Completed || store.sessions[session.ID].Status != domain.PluginSyncSessionDone ||
		run.Status != domain.PluginSyncRunSucceeded ||
		run.CompletionReason == nil || *run.CompletionReason != domain.PluginSyncCompletionRemoteCount {
		t.Fatalf("result=%+v session=%s run=%+v, want completed/DONE/SUCCEEDED remote_count",
			result, store.sessions[session.ID].Status, run)
	}
}

func TestPluginSyncStatusDerivesLastErrorAndCounts(t *testing.T) {
	store := newFakeSyncStore()
	session := syncSession("session-token", 2)
	session.Status = domain.PluginSyncSessionDone
	store.sessions[session.ID] = session
	reason := domain.PluginSyncTerminationPageLimit
	store.runs[session.ID] = app.PluginSyncRun{ID: session.ID, Status: domain.PluginSyncRunTerminated, CompletionReason: &reason}
	store.receipts[receiptKey(session.ID, 0, 1)] = app.PluginSyncPageReceipt{
		RunID: session.ID, Restart: 0, Page: 1, Digest: "d1", RecordsCount: 3,
	}
	svc := newPluginSyncService(store, &fakeSyncAuth{row: syncAuthorization()}, &fakePageIngest{})
	status, err := svc.GetStatus(context.Background(), session.ID, "session-token")
	if err != nil {
		t.Fatalf("GetStatus: %v", err)
	}
	if !status.Completed || status.PagesReceived != 1 || status.RecordsReceived != 3 ||
		status.LastError == nil || *status.LastError != domain.PluginSyncTerminationPageLimit {
		t.Fatalf("status = %+v, want completed 1 page / 3 records / page_limit", status)
	}
}

func TestPluginSyncSubmitRejectsPageOrderAndIdMismatch(t *testing.T) {
	store := newFakeSyncStore()
	session := syncSession("session-token", 2)
	store.sessions[session.ID] = session
	store.runs[session.ID] = app.PluginSyncRun{ID: session.ID, Status: domain.PluginSyncRunRunning, RemoteCount: 100}
	svc := newPluginSyncService(store, &fakeSyncAuth{row: syncAuthorization()}, &fakePageIngest{})
	records := syncRecords()
	if _, err := svc.SubmitPage(context.Background(), submitInput(session.ID, "session-token", 5, records, syncDigest(records))); !errors.Is(err, app.ErrPluginSyncPageOrder) {
		t.Fatalf("page-order err = %v, want ErrPluginSyncPageOrder", err)
	}
	if _, err := svc.SubmitPage(context.Background(), submitInput("00000000-0000-0000-0000-0000000000ff", "session-token", 1, records, syncDigest(records))); !errors.Is(err, app.ErrPluginSyncSessionNotFound) {
		t.Fatalf("id-mismatch err = %v, want ErrPluginSyncSessionNotFound", err)
	}
}
